package jara

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
)

// A worker keeps each workspace it runs in DataRoot/workspaces/ID, with a
// record of where it came from next to it (ID.json). The machine prepares
// one workspace at a time, so these need no lock of their own.
type workerWorkspace struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	URL     string `json:"url,omitempty"`
	Branch  string `json:"branch,omitempty"`
	Created string `json:"created"`
}

func workerWorkspacePath(id string) (string, error) {
	if !nameRE.MatchString(id) {
		return "", fmt.Errorf("invalid workspace ID")
	}
	dir := filepath.Join(fsutil.DataRoot(), "workspaces")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return filepath.Join(dir, id), nil
}

// loadWorkerWorkspace reads the record of a workspace already here.
func loadWorkerWorkspace(id string) (workerWorkspace, bool) {
	path, err := workerWorkspacePath(id)
	if err != nil {
		return workerWorkspace{}, false
	}
	var w workerWorkspace
	data, err := os.ReadFile(path + ".json")
	if err != nil || json.Unmarshal(data, &w) != nil || w.ID != id || filepath.Clean(w.Path) != path {
		return workerWorkspace{}, false
	}
	if info, statErr := os.Lstat(path); statErr != nil || !info.IsDir() {
		return workerWorkspace{}, false
	}
	return w, true
}

// createWorkerWorkspace makes the workspace's folder with make, and records
// it; a failure leaves nothing behind.
func createWorkerWorkspace(id, name, origin string, make func(destination string) error) (workerWorkspace, error) {
	destination, err := workerWorkspacePath(id)
	if err != nil {
		return workerWorkspace{}, err
	}
	if _, err = os.Lstat(destination); err == nil {
		return workerWorkspace{}, fmt.Errorf("a folder that does not match this workspace is in the way: %s", destination)
	} else if !os.IsNotExist(err) {
		return workerWorkspace{}, err
	}
	if err = make(destination); err != nil {
		_ = os.RemoveAll(destination)
		return workerWorkspace{}, err
	}
	branch, _ := gitOutput(destination, "symbolic-ref", "--short", "-q", "HEAD")
	w := workerWorkspace{ID: id, Name: name, Path: destination, URL: origin, Branch: branch, Created: time.Now().UTC().Format(time.RFC3339)}
	if err = fsutil.WriteJSON(destination+".json", w); err != nil {
		_ = os.RemoveAll(destination)
		return workerWorkspace{}, err
	}
	return w, nil
}

// cloneOriginWorkspace clones origin into the workspace, or returns it when
// that repository is already cloned there.
func cloneOriginWorkspace(id, name, origin string) (workerWorkspace, error) {
	if existing, ok := loadWorkerWorkspace(id); ok {
		if existing.URL == origin {
			return existing, nil
		}
		return workerWorkspace{}, fmt.Errorf("workspace %s is here with another origin, %s", name, existing.URL)
	}
	return createWorkerWorkspace(id, name, origin, func(destination string) error {
		cmd := exec.Command("git", "clone", "--", origin, destination)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("clone %s failed (%w); give the control plane a token for its host with jara cp auth git HOST", origin, err)
		}
		return nil
	})
}

// initMirrorWorkspace makes an empty repository for a workspace whose
// content comes from its mirror, with origin as its remote when it has one.
func initMirrorWorkspace(id, name, origin string) (workerWorkspace, error) {
	return createWorkerWorkspace(id, name, origin, func(destination string) error {
		if err := runGit("", "init", "-q", destination); err != nil {
			return err
		}
		if origin != "" {
			return runGit(destination, "remote", "add", "origin", origin)
		}
		return nil
	})
}

// validateRepositoryCloneURL accepts an HTTPS or standard SSH repository
// URL without embedded credentials.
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

func runGit(dir string, args ...string) error {
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	cmd := exec.Command("git", args...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	return cmd.Run()
}

func gitOutput(dir string, args ...string) (string, error) {
	b, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	return strings.TrimSpace(string(b)), err
}
