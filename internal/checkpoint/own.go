package checkpoint

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Init creates r's own Git directory, outside the working tree; the folder
// itself is not changed.
func (r Repo) Init() error {
	if r.GitDir == "" {
		return errors.New("a folder kept by Jara needs a Git directory of its own")
	}
	if _, err := os.Stat(filepath.Join(r.GitDir, "HEAD")); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(r.GitDir), 0700); err != nil {
		return err
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", r.GitDir).CombinedOutput(); err != nil {
		return errors.New("git init: " + strings.TrimSpace(string(out)))
	}
	_, err := r.git(nil, "config", "core.bare", "false")
	return err
}

// Base gives a working tree without history a first commit on branch, so
// its checkpoints have a HEAD to continue from. A tree with history is left
// as it is.
func (r Repo) Base(branch string) error {
	commit, _, err := r.head()
	if err != nil || commit != "" {
		return err
	}
	s, err := r.Take("Jara: " + filepath.Base(r.Root))
	if err != nil {
		return err
	}
	if _, err = r.git(nil, "update-ref", "refs/heads/"+branch, s.Commit); err != nil {
		return err
	}
	_, err = r.git(nil, "symbolic-ref", "HEAD", "refs/heads/"+branch)
	return err
}
