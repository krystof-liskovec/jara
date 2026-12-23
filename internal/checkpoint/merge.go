package checkpoint

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Merged is what Merge changed in a checkout.
type Merged struct {
	Stat DiffStat `json:"stat"`
	// Conflicts are the files both sides changed at the same place: they
	// have conflict markers, or for binary files the checkout's version.
	Conflicts []string `json:"conflicts,omitempty"`
}

// Merge merges patch, made from commit base elsewhere, into the files of
// the checkout at root, three-way: what the checkout changed since base,
// committed or not, stays. Only the files change, not HEAD or the index.
// When it fails, nothing changed.
func Merge(root, base string, patch []byte) (Merged, error) {
	var result Merged
	top, err := Git(root, "rev-parse", "--show-toplevel")
	if err != nil {
		return result, fmt.Errorf("this workspace is not a Git checkout: %w", err)
	}
	r := Repo{Root: top}
	if _, err = r.git(nil, "cat-file", "-e", base+"^{commit}"); err != nil {
		return result, errors.New("this checkout lacks the commit both share; git fetch may bring it")
	}
	if len(bytes.TrimSpace(patch)) == 0 {
		return result, nil
	}
	ours, _, err := WorkingTree(top)
	if err != nil {
		return result, err
	}
	theirs, err := r.patchedTree(base, patch)
	if err != nil {
		return result, err
	}
	merged, conflicts, err := r.mergeTrees(base, ours, theirs)
	if err != nil {
		return result, err
	}
	change, err := r.gitRaw(nil, nil, "diff-tree", "-r", "-p", "--binary", ours, merged)
	if err != nil {
		return result, err
	}
	if len(change) == 0 {
		return Merged{Conflicts: conflicts}, nil // none, or only in binary files
	}
	if result.Stat, err = TreeDiffStat(top, ours, merged); err != nil {
		return result, err
	}
	if _, err = r.gitRaw(nil, bytes.NewReader(change), "apply", "--whitespace=nowarn", "-"); err != nil {
		return Merged{}, err
	}
	result.Conflicts = conflicts
	return result, nil
}

// patchedTree is base's tree with patch applied, made in an index of its own.
func (r Repo) patchedTree(base string, patch []byte) (string, error) {
	scratch, err := os.MkdirTemp("", "jara-merge-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(scratch, "index")}
	if _, err = r.git(env, "read-tree", base); err != nil {
		return "", err
	}
	if _, err = r.gitRaw(env, bytes.NewReader(patch), "apply", "--cached", "--whitespace=nowarn", "-"); err != nil {
		return "", err
	}
	return r.git(env, "write-tree")
}

// mergeTrees merges two trees that both come from base, and names the
// files with conflicts.
func (r Repo) mergeTrees(base, ours, theirs string) (tree string, conflicts []string, err error) {
	// Commits on base tell git merge-tree the merge base: Git before 2.40
	// has no option for it.
	sides := []string{ours, theirs}
	for i, side := range sides {
		if sides[i], err = r.git(identity, "commit-tree", side, "-p", base, "-m", "Jara: merge"); err != nil {
			return "", nil, err
		}
	}
	cmd := exec.Command("git", "-C", r.Root, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", sides[0], sides[1])
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) { // 1: conflicts
		return "", nil, fmt.Errorf("git merge-tree (Git 2.38 or later): %s", strings.TrimSpace(stderr.String()))
	}
	fields := strings.FieldsFunc(string(out), func(c rune) bool { return c == 0 })
	if len(fields) == 0 {
		return "", nil, errors.New("git merge-tree made no tree")
	}
	if err != nil {
		conflicts = slices.Compact(fields[1:])
	}
	return fields[0], conflicts, nil
}
