package jara

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"krystof.liskovec/jara/internal/fsutil"
)

// A host can browse any number of GitLab and Gitea instances. Each saved
// instance has a provider, its host (GitLab hostname or Gitea HTTPS URL) and
// the token used for the repository API.
type repositoryInstance struct {
	Provider string `json:"provider"`
	Host     string `json:"host"`
	Token    string `json:"token"`
}

func repositoryInstancesPath() string {
	return filepath.Join(fsutil.DataRoot(), "auth", "repository-instances.json")
}

// legacyProviderCredentialPath held the single instance per provider that
// earlier versions saved; it is read once and folded into the instance list.
func legacyProviderCredentialPath(provider string) string {
	return filepath.Join(fsutil.DataRoot(), "auth", provider+"-repository-browser.json")
}

func readRepositoryInstances() ([]repositoryInstance, error) {
	var instances []repositoryInstance
	data, err := os.ReadFile(repositoryInstancesPath())
	if err == nil {
		if err = json.Unmarshal(data, &instances); err != nil {
			return nil, fmt.Errorf("read saved GitLab and Gitea instances: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	} else {
		for _, provider := range []string{"gitlab", "gitea"} {
			var legacy providerCredential
			if data, e := os.ReadFile(legacyProviderCredentialPath(provider)); e == nil && json.Unmarshal(data, &legacy) == nil {
				instances = append(instances, repositoryInstance{Provider: provider, Host: legacy.Host, Token: legacy.Token})
			}
		}
	}
	valid := instances[:0]
	for _, instance := range instances {
		if instance.Token != "" && validateProvider(instance.Provider, instance.Host) == nil {
			valid = append(valid, instance)
		}
	}
	return valid, nil
}

func saveRepositoryInstance(provider, host, token string) error {
	instances, err := readRepositoryInstances()
	if err != nil {
		return err
	}
	replaced := false
	for i := range instances {
		if instances[i].Provider == provider && instances[i].Host == host {
			instances[i].Token, replaced = token, true
		}
	}
	if !replaced {
		instances = append(instances, repositoryInstance{Provider: provider, Host: host, Token: token})
	}
	return fsutil.WriteJSON(repositoryInstancesPath(), instances)
}

// findRepositoryInstance selects a saved instance. Clients from before
// multiple instances send no host; they get the provider's first instance.
func findRepositoryInstance(provider, host string) (repositoryInstance, error) {
	if provider != "gitlab" && provider != "gitea" {
		return repositoryInstance{}, fmt.Errorf("unsupported repository provider %q", provider)
	}
	instances, err := readRepositoryInstances()
	if err != nil {
		return repositoryInstance{}, err
	}
	for _, instance := range instances {
		if instance.Provider == provider && (host == "" || instance.Host == host) {
			return instance, nil
		}
	}
	if host == "" {
		return repositoryInstance{}, fmt.Errorf("configure %s access first with `jara auth %s`", provider, provider)
	}
	return repositoryInstance{}, fmt.Errorf("no saved %s instance for %s; add it again", provider, host)
}

func remoteRepositoryProviders() []RepositoryProvider {
	instances, _ := readRepositoryInstances()
	providers := make([]RepositoryProvider, 0, len(instances))
	for _, instance := range instances {
		providers = append(providers, RepositoryProvider{Name: instance.Provider, Host: instance.Host})
	}
	return providers
}

func remoteRepositories(provider, host string) ([]RemoteRepository, error) {
	instance, err := findRepositoryInstance(provider, host)
	if err != nil {
		return nil, err
	}
	credential := providerCredential{Host: instance.Host, Token: instance.Token}
	if provider == "gitlab" {
		return gitLabRepositories(credential)
	}
	return giteaRepositories(credential)
}

// configureRepositoryInstance signs the provider CLI in for Git access and
// saves the instance for browsing. Repeating it with the same token is a no-op.
func configureRepositoryInstance(provider, destination string, secret []byte) error {
	if provider != "gitlab" && provider != "gitea" {
		return fmt.Errorf("unsupported repository provider %q", provider)
	}
	if err := validateProvider(provider, destination); err != nil {
		return err
	}
	fingerprint := sha256.Sum256(append([]byte(provider+"\n"+destination+"\n"), secret...))
	digest := hex.EncodeToString(fingerprint[:])
	instanceID := sha256.Sum256([]byte(provider + "\n" + destination))
	suffix := hex.EncodeToString(instanceID[:6])
	authDir := filepath.Join(fsutil.DataRoot(), "auth")
	marker := filepath.Join(authDir, provider+"-"+suffix+".sha256")
	for _, existing := range []string{marker, filepath.Join(authDir, provider+".sha256")} {
		if old, e := os.ReadFile(existing); e == nil && string(old) == digest {
			if err := saveRepositoryInstance(provider, destination, string(secret)); err != nil {
				return err
			}
			fmt.Fprintln(os.Stderr, provider+" credentials already configured for "+destination)
			return nil
		}
	}
	var cmd *exec.Cmd
	if provider == "gitlab" {
		cmd = exec.Command("glab", "auth", "login", "--hostname", destination, "--stdin", "--git-protocol", "https", "--setup-git-credential-helper")
		cmd.Stdin = bytes.NewReader(secret)
	} else {
		// Each Gitea instance gets its own Tea login, so adding one keeps the others.
		login := "jara-" + suffix
		if _, err := os.Stat(marker); err == nil {
			// A rotated token: tea refuses to add a login that exists, so
			// drop the one Jara added for this instance first.
			_ = exec.Command("tea", "login", "delete", login).Run()
		}
		cmd = exec.Command("tea", "login", "add", "--name", login, "--url", destination, "--git-credentials")
		cmd.Env = append(os.Environ(), "GITEA_SERVER_TOKEN="+string(secret))
	}
	// Provider output is suppressed here so credentials cannot enter startup logs.
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s authentication failed; verify installed CLI, host and token permissions", provider)
	}
	if err := saveRepositoryInstance(provider, destination, string(secret)); err != nil {
		return err
	}
	if err := os.MkdirAll(authDir, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(marker, []byte(digest), 0600); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, provider+" credentials configured for "+destination)
	return nil
}
