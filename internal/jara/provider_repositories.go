package jara

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
)

type providerCredential struct {
	Host  string `json:"host"`
	Token string `json:"token"`
}

type RepositoryProvider struct {
	Name string `json:"name"`
	Host string `json:"host"`
}

type RemoteRepository struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	CloneURL    string `json:"clone_url"`
	WebURL      string `json:"web_url,omitempty"`
	Private     bool   `json:"private,omitempty"`
}

func gitLabRepositories(credential providerCredential) ([]RemoteRepository, error) {
	base := "https://" + credential.Host + "/api/v4/projects"
	var repositories []RemoteRepository
	for page := 1; page <= 20; page++ {
		endpoint, _ := url.Parse(base)
		query := endpoint.Query()
		query.Set("membership", "true")
		query.Set("simple", "true")
		query.Set("per_page", "100")
		query.Set("order_by", "last_activity_at")
		query.Set("page", strconv.Itoa(page))
		endpoint.RawQuery = query.Encode()
		var projects []struct {
			PathWithNamespace string `json:"path_with_namespace"`
			HTTPURLToRepo     string `json:"http_url_to_repo"`
			WebURL            string `json:"web_url"`
			Description       string `json:"description"`
			Visibility        string `json:"visibility"`
		}
		next, err := providerGet("gitlab", credential, endpoint.String(), &projects)
		if err != nil {
			return nil, err
		}
		for _, project := range projects {
			if project.PathWithNamespace != "" && project.HTTPURLToRepo != "" {
				repositories = append(repositories, RemoteRepository{Name: project.PathWithNamespace, Description: project.Description, CloneURL: project.HTTPURLToRepo, WebURL: project.WebURL, Private: project.Visibility == "private"})
			}
		}
		if next == "" {
			return repositories, nil
		}
	}
	return repositories, fmt.Errorf("GitLab returned more than 2,000 repositories; narrow your access token's project scope")
}

func giteaRepositories(credential providerCredential) ([]RemoteRepository, error) {
	base, err := url.Parse(credential.Host)
	if err != nil {
		return nil, fmt.Errorf("saved Gitea URL is invalid")
	}
	base.Path = strings.TrimRight(base.Path, "/") + "/api/v1/user/repos"
	var repositories []RemoteRepository
	for page := 1; page <= 20; page++ {
		endpoint := *base
		query := endpoint.Query()
		query.Set("limit", "50")
		query.Set("page", strconv.Itoa(page))
		endpoint.RawQuery = query.Encode()
		var repos []struct {
			FullName    string `json:"full_name"`
			CloneURL    string `json:"clone_url"`
			HTMLURL     string `json:"html_url"`
			Description string `json:"description"`
			Private     bool   `json:"private"`
		}
		_, err = providerGet("gitea", credential, endpoint.String(), &repos)
		if err != nil {
			return nil, err
		}
		for _, repo := range repos {
			if repo.FullName != "" && repo.CloneURL != "" {
				repositories = append(repositories, RemoteRepository{Name: repo.FullName, Description: repo.Description, CloneURL: repo.CloneURL, WebURL: repo.HTMLURL, Private: repo.Private})
			}
		}
		if len(repos) < 50 {
			return repositories, nil
		}
	}
	return repositories, fmt.Errorf("Gitea returned more than 1,000 repositories; narrow your access token's repository scope")
}

func providerGet(provider string, credential providerCredential, endpoint string, result any) (string, error) {
	ctxClient := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(request *http.Request, via []*http.Request) error {
		if len(via) > 0 && (!strings.EqualFold(request.URL.Host, via[0].URL.Host) || request.URL.Scheme != via[0].URL.Scheme) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	request, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("build %s repository request: %w", provider, err)
	}
	request.Header.Set("Accept", "application/json")
	if provider == "gitlab" {
		request.Header.Set("PRIVATE-TOKEN", credential.Token)
	} else {
		request.Header.Set("Authorization", "token "+credential.Token)
	}
	response, err := ctxClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("contact %s: %w", provider, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return "", fmt.Errorf("%s repository request failed with HTTP %d; verify the token and host with `jara auth %s`", provider, response.StatusCode, provider)
	}
	if err = json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(result); err != nil {
		return "", fmt.Errorf("decode %s repository response: %w", provider, err)
	}
	return response.Header.Get("X-Next-Page"), nil
}

func validateRepositoryCloneURL(origin string) (string, error) {
	origin = strings.TrimSpace(origin)
	if origin == "" || strings.HasPrefix(origin, "-") || strings.ContainsAny(origin, "\x00\r\n") {
		return "", fmt.Errorf("provide a valid HTTPS or SSH repository URL")
	}
	if isSSHGitOrigin(origin) {
		target, err := parseGitCredentialTarget(origin)
		if err != nil {
			return "", err
		}
		return target.URL, nil
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Path == "" || u.Path == "/" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("repository URL must use HTTPS or standard SSH and must not embed credentials, query or fragment")
	}
	return u.String(), nil
}

func remoteCloneRepository(q Request) error {
	workspace, err := cloneRepositoryWorkspace(q.ID, q.Name, q.URL)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(workspace)
}

// cloneRepositoryWorkspace clones origin into workspace id, or returns the
// workspace when that repository is already cloned there.
func cloneRepositoryWorkspace(id, name, url string) (Workspace, error) {
	if !nameRE.MatchString(id) {
		return Workspace{}, fmt.Errorf("invalid workspace ID")
	}
	origin, err := validateRepositoryCloneURL(url)
	if err != nil {
		return Workspace{}, err
	}
	return cloneOriginWorkspace(id, name, origin)
}

// cloneOriginWorkspace is cloneRepositoryWorkspace for an origin already
// checked.
func cloneOriginWorkspace(id, name, origin string) (Workspace, error) {
	if !nameRE.MatchString(id) {
		return Workspace{}, fmt.Errorf("invalid workspace ID")
	}
	unlock, err := lockWorkspace(id)
	if err != nil {
		return Workspace{}, err
	}
	defer unlock()
	destination, err := workspacePath(id)
	if err != nil {
		return Workspace{}, err
	}
	if _, err = os.Lstat(destination); err == nil {
		if existing, infoErr := workspaceInfo(id); infoErr == nil && existing.Ready && existing.URL == origin {
			return existing, nil
		}
		return Workspace{}, fmt.Errorf("destination already exists and does not match this repository: %s", destination)
	} else if !os.IsNotExist(err) {
		return Workspace{}, err
	}
	cmd := exec.Command("git", "clone", "--", origin, destination)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if err = cmd.Run(); err != nil {
		_ = os.RemoveAll(destination)
		return Workspace{}, fmt.Errorf("clone failed (%w); verify the URL and configure Git access on the remote with `jara auth gitlab`, `jara auth gitea`, or `jara auth git`", err)
	}
	branch, _ := gitOutput(destination, "symbolic-ref", "--short", "-q", "HEAD")
	workspace := Workspace{ID: id, Name: name, Path: destination, URL: origin, Branch: branch, Created: time.Now().UTC().Format(time.RFC3339), Ready: true}
	if err = fsutil.WriteJSON(destination+".json", workspace); err != nil {
		_ = os.RemoveAll(destination)
		return Workspace{}, err
	}
	return workspace, nil
}
