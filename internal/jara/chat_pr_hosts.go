package jara

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// openChatPR opens the pull request for the branch already pushed, and
// returns its address.
func openChatPR(ctx context.Context, cwd string, remote chatRemote, info chatPRInfo, request chatPRRequest) (string, error) {
	switch remote.kind() {
	case "github":
		compare := remote.web() + "/" + remote.Owner + "/" + remote.Repo + "/compare/" + info.Default + "..." + info.Branch + "?expand=1"
		return runChatPRTool(ctx, cwd, "gh", "GitHub CLI (gh), signed in with gh auth login", compare,
			"pr", "create", "--title", request.Title, "--body", request.Body, "--base", info.Default, "--head", info.Branch)
	case "gitlab":
		compare := remote.web() + "/" + remote.Owner + "/" + remote.Repo + "/-/merge_requests/new?merge_request%5Bsource_branch%5D=" + url.QueryEscape(info.Branch)
		return runChatPRTool(ctx, cwd, "glab", "GitLab CLI (glab), signed in with glab auth login", compare,
			"mr", "create", "--title", request.Title, "--description", request.Body,
			"--target-branch", info.Default, "--source-branch", info.Branch, "--yes")
	}
	token := chatGiteaToken(ctx, cwd, remote)
	if token == "" {
		return "", fmt.Errorf("no token for %s: set GITEA_TOKEN, sign in with tea login add, or store an HTTPS credential for it in Git; or open %s",
			remote.Host, remote.web()+"/"+remote.Owner+"/"+remote.Repo+"/compare/"+info.Default+"..."+info.Branch)
	}
	return openChatGiteaPR(ctx, remote, token, chatGiteaPull{Title: request.Title, Body: request.Body, Head: info.Branch, Base: info.Default})
}

var chatURLPattern = regexp.MustCompile(`https?://\S+`)

// runChatPRTool runs a host's command-line tool and returns the last
// address it printed. Without the tool it points to the page that opens
// the pull request by hand.
func runChatPRTool(ctx context.Context, cwd, tool, needs, fallback string, args ...string) (string, error) {
	path, err := exec.LookPath(tool)
	if err != nil {
		return "", fmt.Errorf("the branch is pushed; to open the pull request from here install the %s, or open %s", needs, fallback)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "NO_PROMPT=1", "GIT_TERMINAL_PROMPT=0")
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	err = cmd.Run()
	text := strings.TrimSpace(output.String())
	urls := chatURLPattern.FindAllString(text, -1)
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return "", fmt.Errorf("%s: %s", tool, trimChatTail(text, 2000, true))
	}
	if len(urls) == 0 {
		return "", fmt.Errorf("%s printed no address: %s", tool, trimChatTail(text, 2000, true))
	}
	return urls[len(urls)-1], nil
}

type chatGiteaPull struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Head  string `json:"head"`
	Base  string `json:"base"`
}

// openChatGiteaPR opens a pull request with the Gitea (and Forgejo) API.
func openChatGiteaPR(ctx context.Context, remote chatRemote, token string, pull chatGiteaPull) (string, error) {
	body, err := json.Marshal(pull)
	if err != nil {
		return "", err
	}
	endpoint := remote.web() + "/api/v1/repos/" + url.PathEscape(remote.Owner) + "/" + url.PathEscape(remote.Repo) + "/pulls"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "token "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: time.Minute}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	var reply struct {
		HTMLURL string `json:"html_url"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &reply)
	if response.StatusCode/100 != 2 {
		message := reply.Message
		if message == "" {
			message = strings.TrimSpace(string(data))
		}
		return "", fmt.Errorf("%s answered %s: %s", remote.Host, response.Status, trimChatTail(message, 2000, false))
	}
	if reply.HTMLURL == "" {
		return "", fmt.Errorf("%s did not return the pull request's address", remote.Host)
	}
	return reply.HTMLURL, nil
}

// chatGiteaToken finds an API token for the host: GITEA_TOKEN (or
// FORGEJO_TOKEN), tea's login for it, or the password of Git's HTTPS
// credential for it, which on these hosts is usually a token.
func chatGiteaToken(ctx context.Context, cwd string, remote chatRemote) string {
	for _, name := range []string{"GITEA_TOKEN", "FORGEJO_TOKEN"} {
		if token := strings.TrimSpace(os.Getenv(name)); token != "" {
			return token
		}
	}
	if token := chatTeaToken(remote.Host); token != "" {
		return token
	}
	return chatCredentialPassword(ctx, cwd, remote)
}

// chatTeaToken reads the token of tea's login for host from its config
// (logins: a list of entries with url and token).
func chatTeaToken(host string) string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".config")
	}
	data, err := os.ReadFile(filepath.Join(dir, "tea", "config.yml"))
	if err != nil {
		return ""
	}
	var loginURL, token string
	match := func() string {
		if u, err := url.Parse(loginURL); err == nil && strings.EqualFold(u.Host, host) {
			return token
		}
		return ""
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "- ") {
			if found := match(); found != "" {
				return found
			}
			loginURL, token = "", ""
			line = strings.TrimSpace(strings.TrimPrefix(line, "- "))
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch strings.TrimSpace(key) {
		case "url":
			loginURL = value
		case "token":
			token = value
		}
	}
	return match()
}

// chatCredentialPassword asks Git's credential helpers for the host's
// HTTPS credential, without prompting.
func chatCredentialPassword(ctx context.Context, cwd string, remote chatRemote) string {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "credential", "fill")
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=true", "SSH_ASKPASS=true")
	cmd.Stdin = strings.NewReader("protocol=" + remote.Scheme + "\nhost=" + remote.Host + "\n\n")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if password, ok := strings.CutPrefix(line, "password="); ok {
			return strings.TrimSpace(password)
		}
	}
	return ""
}
