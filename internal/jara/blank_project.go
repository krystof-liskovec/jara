package jara

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"krystof.liskovec/jara/internal/fsutil"
)

const maxBlankProjectName = 64

// blankProjectEntry is the host Projects entry that creates an empty project.
var blankProjectEntry = menuItem{Title: "New blank project", Detail: "Create an empty Git repository", Kind: "new-blank-project"}

// validateBlankProjectName returns the trimmed display name of a new project.
func validateBlankProjectName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("enter a project name")
	}
	if utf8.RuneCountInString(name) > maxBlankProjectName {
		return "", fmt.Errorf("project names are limited to %d characters", maxBlankProjectName)
	}
	if !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("project names cannot contain control characters")
	}
	return name, nil
}

// createBlankWorkspace registers an empty Git repository as a ready workspace.
func createBlankWorkspace(name string) (Workspace, error) {
	name, err := validateBlankProjectName(name)
	if err != nil {
		return Workspace{}, err
	}
	random := make([]byte, 12)
	if _, err = rand.Read(random); err != nil {
		return Workspace{}, err
	}
	id := "w-" + hex.EncodeToString(random)
	unlock, err := lockWorkspace(id)
	if err != nil {
		return Workspace{}, err
	}
	defer unlock()
	p, err := workspacePath(id)
	if err != nil {
		return Workspace{}, err
	}
	if err = os.Mkdir(p, 0700); err != nil {
		return Workspace{}, err
	}
	if err = runGit(p, "init", "-q"); err != nil {
		_ = os.RemoveAll(p)
		return Workspace{}, fmt.Errorf("git init failed: %w", err)
	}
	branch, _ := gitOutput(p, "symbolic-ref", "--short", "-q", "HEAD")
	w := Workspace{ID: id, Name: name, Path: p, Branch: branch, Created: time.Now().UTC().Format(time.RFC3339), Ready: true}
	if err = fsutil.WriteJSON(p+".json", w); err != nil {
		_ = os.RemoveAll(p)
		return Workspace{}, err
	}
	return w, nil
}

func remoteCreateBlankWorkspace(q Request) error {
	w, err := createBlankWorkspace(q.Name)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(w)
}

// askBlankProjectName prompts on the terminal until the name is valid.
func askBlankProjectName() (string, error) {
	reader := bufio.NewReader(os.Stdin)
	for {
		value, err := askSetup(reader, "Project name", "")
		if err != nil {
			return "", err
		}
		name, err := validateBlankProjectName(value)
		if err == nil {
			return name, nil
		}
		fmt.Fprintln(os.Stderr, err)
	}
}

// newBlankProjectFromBrowser creates a project from the host's Projects list.
func newBlankProjectFromBrowser() (menuItem, error) {
	name, err := askBlankProjectName()
	if err != nil {
		return menuItem{}, err
	}
	w, err := createBlankWorkspace(name)
	if err != nil {
		return menuItem{}, err
	}
	fmt.Fprintf(os.Stderr, "Created %s.\n", w.Name)
	return menuItem{Title: w.Name, Workspace: w.ID, Kind: "new"}, nil
}

// newBlankRemoteProject creates a project on a remote host and opens it.
func newBlankRemoteProject(c Config) error {
	remoteName, err := chooseMenuRemote(c, "New blank project")
	if err != nil || remoteName == "" {
		return err
	}
	name, err := askBlankProjectName()
	if err != nil {
		return err
	}
	remote := c.Remotes[remoteName]
	var w Workspace
	if err = rpc(remote, Request{Op: "create-blank", Name: name}, nil, &w); err != nil {
		if strings.Contains(err.Error(), "unknown RPC operation") {
			return errors.New("this remote does not support blank projects yet; run `jara deployment upgrade --remote " + remoteName + "`")
		}
		return err
	}
	fmt.Fprintf(os.Stderr, "Opening %s on the Jara host.\n", w.Name)
	return openRemote(remote, Request{ID: w.ID})
}
