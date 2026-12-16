// Package checkpoint records a Git working tree as a commit without touching
// the repository's index or branches, and restores one into a checkout that
// Jara owns.
//
// A checkpoint commit's tree is the working tree as `git add -A` would stage
// it: tracked changes, deletions and untracked files that are not ignored.
// Its parent is HEAD, so pushing it also carries unpublished commits. When
// the index differs from HEAD, a second parent records it: a commit of the
// index's tree on HEAD, so a restore stages what was staged.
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
	// Index is the index's tree when it differs from HEAD's; the commit's
	// second parent carries it.
	Index string `json:"index,omitempty"`
}

// identity keeps commit-tree from needing the user's Git configuration.
var identity = []string{
	"GIT_AUTHOR_NAME=Jara", "GIT_AUTHOR_EMAIL=jara@localhost",
	"GIT_COMMITTER_NAME=Jara", "GIT_COMMITTER_EMAIL=jara@localhost",
}

// Repo is a working tree at Root, with its Git directory in Root unless
// GitDir is set: a folder that Jara keeps in Git without changing it.
type Repo struct {
	Root   string
	GitDir string
}

// git runs a Git command in r and returns its trimmed output.
func (r Repo) git(env []string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", r.Root}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	if r.GitDir != "" {
		cmd.Env = append(cmd.Env, "GIT_DIR="+r.GitDir, "GIT_WORK_TREE="+r.Root)
	}
	cmd.Env = append(cmd.Env, env...)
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

// Git runs a Git command in r, for callers that move checkpoints.
func (r Repo) Git(args ...string) (string, error) { return r.git(nil, args...) }

// Git runs a Git command in the checkout at root.
func Git(root string, args ...string) (string, error) { return Repo{Root: root}.Git(args...) }

// Take records root's working tree; see Repo.Take.
func Take(root, message string) (Snapshot, error) { return Repo{Root: root}.Take(message) }

// Changed is Repo.Changed for the checkout at root.
func Changed(root string, last Snapshot) (bool, error) { return Repo{Root: root}.Changed(last) }

// Stale is Repo.Stale for the checkout at root.
func Stale(root string, s Snapshot) (bool, error) { return Repo{Root: root}.Stale(s) }

// Restore is Repo.Restore for the checkout at root.
func Restore(root string, s Snapshot) error { return Repo{Root: root}.Restore(s) }

// head returns HEAD's commit and branch; both are empty in an empty repository.
func (r Repo) head() (commit, branch string, err error) {
	commit, err = r.git(nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		if _, statErr := r.git(nil, "rev-parse", "--git-dir"); statErr != nil {
			return "", "", statErr
		}
		commit = "" // unborn
	}
	branch, _ = r.git(nil, "symbolic-ref", "--quiet", "--short", "HEAD")
	return commit, branch, nil
}

// tree writes the working tree and the index as tree objects, through a
// copy of the index so the repository's own index is never changed. The
// index's tree is empty when it equals HEAD's, or has unmerged entries.
func (r Repo) tree() (worktree, index string, err error) {
	gitDir, err := r.git(nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", "", err
	}
	scratch, err := os.MkdirTemp(gitDir, "jara-index-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(scratch)
	indexFile := filepath.Join(scratch, "index")
	if data, readErr := os.ReadFile(filepath.Join(gitDir, "index")); readErr == nil {
		// A copy keeps the stat cache, so unchanged files are not rehashed.
		if err = os.WriteFile(indexFile, data, 0600); err != nil {
			return "", "", err
		}
	}
	env := []string{"GIT_INDEX_FILE=" + indexFile}
	if staged, writeErr := r.git(env, "write-tree"); writeErr == nil {
		if head, _ := r.git(nil, "rev-parse", "--verify", "--quiet", "HEAD^{tree}"); staged != head && staged != emptyTree {
			index = staged
		}
	}
	if _, err = r.git(env, "add", "--all", "--", ":/"); err != nil {
		return "", "", err
	}
	worktree, err = r.git(env, "write-tree")
	return worktree, index, err
}

// emptyTree is Git's tree with nothing in it.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// Take records the working tree.
func (r Repo) Take(message string) (Snapshot, error) {
	commit, branch, err := r.head()
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{Head: commit, Branch: branch}
	if s.Tree, s.Index, err = r.tree(); err != nil {
		return Snapshot{}, err
	}
	args := []string{"commit-tree", s.Tree, "-m", message}
	if commit != "" {
		args = append(args, "-p", commit)
	}
	if s.Index != "" {
		indexArgs := []string{"commit-tree", s.Index, "-m", "index"}
		if commit != "" {
			indexArgs = append(indexArgs, "-p", commit)
		}
		indexCommit, err := r.git(identity, indexArgs...)
		if err != nil {
			return Snapshot{}, err
		}
		args = append(args, "-p", indexCommit) // the only parent in an empty repository
	}
	if s.Commit, err = r.git(identity, args...); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

// Changed says whether the working tree or HEAD differs from last.
func (r Repo) Changed(last Snapshot) (bool, error) {
	commit, branch, err := r.head()
	if err != nil {
		return false, err
	}
	if commit != last.Head || branch != last.Branch {
		return true, nil
	}
	t, index, err := r.tree()
	return t != last.Tree || index != last.Index, err
}

// Matches says whether the checkout is s already: its branch at s.Head
// and its working tree as s recorded it.
func (r Repo) Matches(s Snapshot) (bool, error) {
	commit, branch, err := r.head()
	if err != nil || commit != s.Head || branch != s.Branch {
		return false, err
	}
	t, index, err := r.tree()
	return t == s.Tree && index == r.IndexOf(s), err
}

// IndexOf is the index tree s recorded: s.Index, or for a snapshot known
// only by its commit, the tree of the commit's index parent.
func (r Repo) IndexOf(s Snapshot) string {
	if s.Index != "" || s.Commit == "" {
		return s.Index
	}
	parents, err := r.git(nil, "rev-list", "--parents", "-n", "1", s.Commit)
	fields := strings.Fields(parents) // the commit, then its parents
	at := 2                           // after HEAD
	if s.Head == "" {
		at = 1
	}
	if err != nil || len(fields) <= at {
		return ""
	}
	tree, _ := r.git(nil, "rev-parse", fields[at]+"^{tree}")
	return tree
}

// Stale says whether the checkout holds work that s would lose: changes in
// the working tree, or commits that s does not contain.
func (r Repo) Stale(s Snapshot) (bool, error) {
	commit, _, err := r.head()
	if err != nil {
		return false, err
	}
	if commit != "" && commit != s.Head {
		if _, err = r.git(nil, "merge-base", "--is-ancestor", commit, s.Commit); err != nil {
			return true, nil // not contained (or unknown to s)
		}
	}
	status, err := r.git(nil, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return false, err
	}
	if status == "" {
		return false, nil
	}
	t, _, err := r.tree()
	return t != s.Tree, err
}

// Restore makes root's checkout match s: its branch at s.Head, the working
// tree as s recorded it, and the index as it was: staged changes staged,
// the rest unstaged. root must be a checkout Jara owns, with s.Commit
// fetched; set aside stale work first.
func (r Repo) Restore(s Snapshot) error {
	if s.Head == "" {
		return errors.New("restoring a checkpoint of an empty repository is not supported")
	}
	if s.Branch != "" {
		if strings.HasPrefix(s.Branch, "-") {
			return fmt.Errorf("invalid branch %q", s.Branch)
		}
		if _, err := r.git(nil, "checkout", "--force", "-B", s.Branch, s.Head); err != nil {
			return err
		}
	} else if _, err := r.git(nil, "checkout", "--force", "--detach", s.Head); err != nil {
		return err
	}
	if _, err := r.git(nil, "clean", "-fdq"); err != nil {
		return err
	}
	if s.Tree == "" {
		return nil
	}
	// The working tree first, leaving the index at HEAD; then the index.
	if _, err := r.git(nil, "restore", "--source="+s.Commit, "--worktree", "--", ":/"); err != nil &&
		!strings.Contains(err.Error(), "did not match any file") { // an empty tree
		return err
	}
	if index := r.IndexOf(s); index != "" {
		if _, err := r.git(nil, "read-tree", index); err != nil {
			return err
		}
	}
	return nil
}
