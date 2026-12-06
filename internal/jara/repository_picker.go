package jara

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

// repositorySource reaches saved GitLab and Gitea instances, either on a
// remote over SSH (jara menu) or directly on the host (Projects).
type repositorySource interface {
	instances() ([]RepositoryProvider, error)
	repositories(RepositoryProvider) ([]RemoteRepository, error)
	addInstance(provider, destination string, token []byte) error
}

const addRepositoryInstanceKind = "add-repository-instance"

func repositoryProviderLabel(provider string) string {
	if provider == "gitea" {
		return "Gitea"
	}
	return "GitLab"
}

// chooseRepository lists the saved instances, offers to add one, and returns
// the clone URL of the selected repository.
func chooseRepository(source repositorySource) (string, error) {
	selected := 0
	for {
		instances, err := source.instances()
		if err != nil {
			return "", err
		}
		items := make([]menuItem, 0, len(instances)+1)
		for _, instance := range instances {
			items = append(items, menuItem{Title: repositoryProviderLabel(instance.Name) + " · " + instance.Host, Detail: "Browse repositories", Kind: "remote"})
		}
		items = append(items, menuItem{Title: "Add a GitLab or Gitea instance", Detail: "Sign in with an access token", Kind: "new", Action: addRepositoryInstanceKind})
		n, err := selectMenuAt("Repositories", items, min(selected, len(items)-1))
		if err != nil {
			return "", err
		}
		selected = n
		if items[n].Action == addRepositoryInstanceKind {
			if err = addRepositoryInstance(source); err != nil && !errors.Is(err, io.EOF) {
				return "", err
			}
			continue
		}
		origin, err := chooseInstanceRepository(source, instances[n])
		if errors.Is(err, io.EOF) {
			continue
		}
		return origin, err
	}
}

func chooseInstanceRepository(source repositorySource, instance RepositoryProvider) (string, error) {
	repositories, err := source.repositories(instance)
	if err != nil {
		return "", err
	}
	if len(repositories) == 0 {
		return "", fmt.Errorf("no repositories are available through %s on %s", repositoryProviderLabel(instance.Name), instance.Host)
	}
	items := make([]menuItem, 0, len(repositories))
	for _, repository := range repositories {
		detail := repository.Description
		if repository.Private {
			if detail != "" {
				detail += " · "
			}
			detail += "private"
		}
		if detail == "" {
			detail = instance.Host
		}
		items = append(items, menuItem{Title: repository.Name, Detail: detail, Kind: "project", Action: repository.CloneURL})
	}
	n, err := selectMenu("Repositories on "+instance.Host, items)
	if err != nil {
		return "", err
	}
	origin, err := validateRepositoryCloneURL(items[n].Action)
	if err != nil {
		return "", fmt.Errorf("provider returned an invalid clone URL: %w", err)
	}
	return origin, nil
}

// addRepositoryInstance asks for the provider, its address and a token.
func addRepositoryInstance(source repositorySource) error {
	kinds := []menuItem{
		{Title: "GitLab", Detail: "gitlab.com or a self-hosted GitLab", Kind: "remote", Action: "gitlab"},
		{Title: "Gitea", Detail: "A Gitea or Forgejo server", Kind: "remote", Action: "gitea"},
	}
	n, err := selectMenu("Add an instance", kinds)
	if err != nil {
		return err
	}
	provider := kinds[n].Action
	reader := bufio.NewReader(os.Stdin)
	var destination string
	for {
		if provider == "gitlab" {
			destination, err = askSetup(reader, "GitLab hostname", "gitlab.com")
		} else {
			destination, err = askSetup(reader, "Gitea URL", "")
		}
		if err != nil {
			return err
		}
		destination = normalizeInstanceAddress(provider, destination)
		if err = validateProvider(provider, destination); err == nil {
			break
		}
		fmt.Fprintln(os.Stderr, err)
	}
	fmt.Fprintln(os.Stderr, repositoryTokenHint(provider, destination))
	token, err := readSecretLine(false, "Access token (input hidden): ")
	if err != nil {
		return err
	}
	if token == "" {
		return fmt.Errorf("no token entered; the instance was not added")
	}
	if err = source.addInstance(provider, destination, []byte(token)); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Added %s · %s.\n", repositoryProviderLabel(provider), destination)
	return nil
}

// normalizeInstanceAddress accepts a pasted URL for GitLab and a bare host for Gitea.
func normalizeInstanceAddress(provider, value string) string {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	if provider == "gitlab" {
		if u, err := url.Parse(value); err == nil && u.Scheme == "https" && (u.Path == "" || u.Path == "/") {
			return u.Host
		}
		return value
	}
	if value != "" && !strings.Contains(value, "://") {
		return "https://" + value
	}
	return value
}

func repositoryTokenHint(provider, destination string) string {
	if provider == "gitlab" {
		return "Create a personal access token at https://" + destination + "/-/user_settings/personal_access_tokens\nwith the api, read_repository and write_repository scopes. Agents on the host can use it to push."
	}
	return "Create an access token at " + destination + "/user/settings/applications\nwith read:user and write:repository permissions. Agents on the host can use it to push."
}

// remoteRepositorySource reaches a remote's instances over SSH.
type remoteRepositorySource struct{ remote Remote }

func (s remoteRepositorySource) instances() ([]RepositoryProvider, error) {
	var providers []RepositoryProvider
	err := rpc(s.remote, Request{Op: "repository-providers"}, nil, &providers)
	return providers, err
}

func (s remoteRepositorySource) repositories(instance RepositoryProvider) ([]RemoteRepository, error) {
	var repositories []RemoteRepository
	err := rpc(s.remote, Request{Op: "repositories", Provider: instance.Name, URL: instance.Host}, nil, &repositories)
	return repositories, err
}

func (s remoteRepositorySource) addInstance(provider, destination string, token []byte) error {
	cmd := sshCommand(s.remote, false, remoteJara(s.remote, "_auth", provider, destination))
	cmd.Stdin = bytes.NewReader(token)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Run(); err != nil {
		if detail := firstLine(output.String()); detail != "" {
			return fmt.Errorf("%s", detail)
		}
		return err
	}
	return nil
}

// hostRepositorySource reads the instances saved on this host.
type hostRepositorySource struct{}

func (hostRepositorySource) instances() ([]RepositoryProvider, error) {
	return remoteRepositoryProviders(), nil
}

func (hostRepositorySource) repositories(instance RepositoryProvider) ([]RemoteRepository, error) {
	return remoteRepositories(instance.Name, instance.Host)
}

func (hostRepositorySource) addInstance(provider, destination string, token []byte) error {
	return configureRepositoryInstance(provider, destination, token)
}

// browseRepositoriesEntry opens the repository picker from the host's Projects.
var browseRepositoriesEntry = menuItem{Title: "Browse repositories", Detail: "Clone from GitLab or Gitea, or add an instance", Kind: "browse-repositories"}

// browseHostRepositories clones the chosen repository on this host and
// returns it as a new conversation in that workspace.
func browseHostRepositories() (menuItem, error) {
	origin, err := chooseRepository(hostRepositorySource{})
	if err != nil {
		return menuItem{}, err
	}
	name := repositoryName(origin)
	w, err := cloneRepositoryWorkspace(workspaceID("url-clone", origin), name, origin)
	if err != nil {
		return menuItem{}, err
	}
	return menuItem{Title: name, Workspace: w.ID, Kind: "new"}, nil
}
