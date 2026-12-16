// Package checkpoint records a Git working tree as a commit without touching
// the repository's index or branches, and restores one into a checkout that
// Jara owns.
//
// A checkpoint commit's tree is the working tree as `git add -A` would stage
// it: tracked changes, deletions and untracked files that are not ignored.
// Its parent is HEAD, so pushing it also carries unpublished commits.
package checkpoint

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Snapshot is a recorded working tree.
type Snapshot struct {
	Commit string `json:"commit"`
	Tree   string `json:"tree"`
	Head   string `json:"head,omitempty"`   // HEAD's commit; empty in an empty repository
	Branch string `json:"branch,omitempty"` // empty when HEAD is detached
}

// identity keeps commit-tree from needing the user's Git configuration.
var identity = []string{
	"GIT_AUTHOR_NAME=Jara", "GIT_AUTHOR_EMAIL=jara@localhost",
	"GIT_COMMITTER_NAME=Jara", "GIT_COMMITTER_EMAIL=jara@localhost",
}

// git runs a Git command in root and returns its trimmed output.
func git(root string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], message)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// Git runs a Git command in root, for callers that move checkpoints.
func Git(root string, args ...string) (string, error) { return git(root, nil, args...) }

// head returns HEAD's commit and branch; both are empty in an empty repository.
func head(root string) (commit, branch string, err error) {
	commit, err = git(root, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		if _, statErr := git(root, nil, "rev-parse", "--git-dir"); statErr != nil {
			return "", "", statErr
		}
		commit = "" // unborn
	}
	branch, _ = git(root, nil, "symbolic-ref", "--quiet", "--short", "HEAD")
	return commit, branch, nil
}

// tree writes the working tree as a tree object, through a copy of the index
// so the repository's own index is never changed.
func tree(root string) (string, error) {
	gitDir, err := git(root, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	scratch, err := os.MkdirTemp(gitDir, "jara-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch)
	index := filepath.Join(scratch, "index")
	if data, readErr := os.ReadFile(filepath.Join(gitDir, "index")); readErr == nil {
		// A copy keeps the stat cache, so unchanged files are not rehashed.
		if err = os.WriteFile(index, data, 0600); err != nil {
			return "", err
		}
	}
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, err = git(root, env, "add", "--all", "--", ":/"); err != nil {
		return "", err
	}
	return git(root, env, "write-tree")
}

// Take records root's working tree.
func Take(root, message string) (Snapshot, error) {
	commit, branch, err := head(root)
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{Head: commit, Branch: branch}
	if s.Tree, err = tree(root); err != nil {
		return Snapshot{}, err
	}
	args := []string{"commit-tree", s.Tree, "-m", message}
	if commit != "" {
		args = append(args, "-p", commit)
	}
	if s.Commit, err = git(root, identity, args...); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

// Changed says whether root's working tree or HEAD differs from last.
func Changed(root string, last Snapshot) (bool, error) {
	commit, branch, err := head(root)
	if err != nil {
		return false, err
	}
	if commit != last.Head || branch != last.Branch {
		return true, nil
	}
	t, err := tree(root)
	return t != last.Tree, err
}

// Stale says whether root holds work that s would lose: changes in the
// working tree, or commits that s does not contain.
func Stale(root string, s Snapshot) (bool, error) {
	commit, _, err := head(root)
	if err != nil {
		return false, err
	}
	if commit != "" && commit != s.Head {
		if _, err = git(root, nil, "merge-base", "--is-ancestor", commit, s.Commit); err != nil {
			return true, nil // not contained (or unknown to s)
		}
	}
	status, err := git(root, nil, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return false, err
	}
	if status == "" {
		return false, nil
	}
	t, err := tree(root)
	return t != s.Tree, err
}

// Restore makes root's checkout match s: its branch at s.Head, and the
// working tree as s recorded it, with changes left unstaged. root must be a
// checkout Jara owns, with s.Commit fetched; set aside stale work first.
func Restore(root string, s Snapshot) error {
	if s.Head == "" {
		return errors.New("restoring a checkpoint of an empty repository is not supported")
	}
	if s.Branch != "" {
		if strings.HasPrefix(s.Branch, "-") {
			return fmt.Errorf("invalid branch %q", s.Branch)
		}
		if _, err := git(root, nil, "checkout", "--force", "-B", s.Branch, s.Head); err != nil {
			return err
		}
	} else if _, err := git(root, nil, "checkout", "--force", "--detach", s.Head); err != nil {
		return err
	}
	if _, err := git(root, nil, "clean", "-fdq"); err != nil {
		return err
	}
	if s.Tree == "" {
		return nil
	}
	// Files the checkpoint adds come back untracked; the index stays at HEAD.
	if _, err := git(root, nil, "restore", "--source="+s.Commit, "--worktree", "--", ":/"); err != nil {
		if strings.Contains(err.Error(), "did not match any file") {
			return nil // an empty tree
		}
		return err
	}
	return nil
}
