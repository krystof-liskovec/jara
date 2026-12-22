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
	"errors"
	"fmt"
	"io"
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
	// Private names the folder in the Git directory that keeps the private
	// index; empty is "jara". Processes that record the same checkout at
	// the same time each keep their own.
	Private string
}

// git runs a Git command in r and returns its trimmed output.
func (r Repo) git(env []string, args ...string) (string, error) {
	out, err := r.gitRaw(env, nil, args...)
	return strings.TrimSpace(string(out)), err
}

// Git runs a Git command in r, for callers that move checkpoints.
func (r Repo) Git(args ...string) (string, error) { return r.git(nil, args...) }

// GitInput runs a Git command in r with extra environment and input,
// returning its exact output.
func (r Repo) GitInput(env []string, input io.Reader, args ...string) ([]byte, error) {
	return r.gitRaw(env, input, args...)
}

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

// emptyTree is Git's tree with nothing in it.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// Look reads the checkout as a snapshot without recording it: HEAD, the
// branch and the trees, but no commit. Commit records what it read.
func (r Repo) Look() (Snapshot, error) {
	commit, branch, err := r.head()
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{Head: commit, Branch: branch}
	if s.Tree, s.Index, err = r.tree(); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

// Same says whether now, what Look read, is the checkout last recorded.
func (now Snapshot) Same(last Snapshot) bool {
	return now.Head == last.Head && now.Branch == last.Branch && now.Tree == last.Tree && now.Index == last.Index
}

// Take records the working tree.
func (r Repo) Take(message string) (Snapshot, error) {
	s, err := r.Look()
	if err != nil {
		return Snapshot{}, err
	}
	return r.Commit(s, message)
}

// Commit records s, as Look read it, as a commit.
func (r Repo) Commit(s Snapshot, message string) (Snapshot, error) {
	commit := s.Head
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
	var err error
	if s.Commit, err = r.git(identity, args...); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

// Changed says whether the working tree or HEAD differs from last.
func (r Repo) Changed(last Snapshot) (bool, error) {
	now, err := r.Look()
	return err == nil && !now.Same(last), err
}

// Matches says whether the checkout is s already: its branch at s.Head
// and its working tree as s recorded it.
func (r Repo) Matches(s Snapshot) (bool, error) {
	now, err := r.Look()
	if err != nil {
		return false, err
	}
	return r.MatchesNow(s, now), nil
}

// MatchesNow is Matches for the checkout as Look read it (now).
func (r Repo) MatchesNow(s, now Snapshot) bool {
	return now.Head == s.Head && now.Branch == s.Branch && now.Tree == s.Tree && now.Index == r.IndexOf(s)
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
	now, err := r.Look()
	if err != nil {
		return false, err
	}
	return r.StaleNow(s, now)
}

// StaleNow is Stale for the checkout as Look read it (now).
func (r Repo) StaleNow(s, now Snapshot) (bool, error) {
	if now.Head != "" && now.Head != s.Head {
		if _, err := r.git(nil, "merge-base", "--is-ancestor", now.Head, s.Commit); err != nil {
			return true, nil // not contained (or unknown to s)
		}
	}
	status, err := r.git(nil, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return false, err
	}
	return status != "" && now.Tree != s.Tree, nil
}

// Ahead says whether the checkout, as Look read it (now), has everything s
// has and only commits beyond it: nothing in either is uncommitted, and s's
// branch goes on from s.
func (r Repo) Ahead(s, now Snapshot) bool {
	if s.Head == "" || now.Head == s.Head || now.Branch != s.Branch || now.Index != "" || r.IndexOf(s) != "" {
		return false
	}
	for _, side := range []Snapshot{s, now} {
		if tree, err := r.git(nil, "rev-parse", side.Head+"^{tree}"); err != nil || tree != side.Tree {
			return false
		}
	}
	_, err := r.git(nil, "merge-base", "--is-ancestor", s.Head, now.Head)
	return err == nil
}

// LostBranch returns the tip of s's branch here when restoring s would
// leave commits on it that no other branch has: the user committed to it,
// then checked out another. now is the checkout as Look read it; a branch
// that is checked out is StaleNow's to judge. The snapshot is empty when
// nothing would be lost.
func (r Repo) LostBranch(s, now Snapshot) (Snapshot, error) {
	if s.Branch == "" || s.Branch == now.Branch {
		return Snapshot{}, nil
	}
	ref := "refs/heads/" + s.Branch
	tip, err := r.git(nil, "for-each-ref", "--format=%(objectname)", ref)
	if err != nil || tip == "" {
		return Snapshot{}, err
	}
	if _, err = r.git(nil, "merge-base", "--is-ancestor", tip, s.Commit); err == nil {
		return Snapshot{}, nil
	}
	holders, err := r.git(nil, "for-each-ref", "--contains", tip, "--format=%(refname)", "refs/heads", "refs/remotes")
	if err != nil {
		return Snapshot{}, err
	}
	for _, holder := range strings.Fields(holders) {
		if holder != ref {
			return Snapshot{}, nil
		}
	}
	tree, err := r.git(nil, "rev-parse", tip+"^{tree}")
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Head: tip, Branch: s.Branch, Tree: tree}, nil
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
