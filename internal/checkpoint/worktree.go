package checkpoint

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// WorkingTree writes the checkout at root as a tree object, as `git add -A`
// would stage it, through a throwaway copy of the repository's index: the
// repository's index and a checkpoint's private index stay as they are, so
// it can run beside a session's checkpoints. head is HEAD's tree, or the
// empty tree in an empty repository.
func WorkingTree(root string) (tree, head string, err error) {
	r := Repo{Root: root}
	gitDir, err := r.git(nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", "", err
	}
	head, err = r.git(nil, "rev-parse", "--verify", "--quiet", "HEAD^{tree}")
	if err != nil {
		head = emptyTree
	}
	scratch, err := os.MkdirTemp("", "jara-tree-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(scratch)
	index := filepath.Join(scratch, "index")
	if err = copyFile(filepath.Join(gitDir, "index"), index); err != nil && !os.IsNotExist(err) {
		return "", "", err
	}
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, err = r.git(env, "add", "--all", "--", ":/"); err != nil {
		return "", "", err
	}
	tree, err = r.git(env, "write-tree")
	return tree, head, err
}

// TreeDiff is the unified diff from tree from to tree to; binary adds
// what `git apply` needs to recreate binary files.
func TreeDiff(root, from, to string, binary bool) (string, error) {
	args := []string{"-c", "core.quotepath=off", "diff", "--no-color", "--no-ext-diff", "--src-prefix=a/", "--dst-prefix=b/"}
	if binary {
		args = append(args, "--binary")
	}
	out, err := Repo{Root: root}.gitRaw(nil, nil, append(args, from, to)...)
	return string(out), err
}

// DiffStat counts the files changed between two trees and their added and
// deleted lines; binary files count as changed without lines.
type DiffStat struct {
	Files   int `json:"files"`
	Added   int `json:"added"`
	Deleted int `json:"deleted"`
}

// TreeDiffStat is the DiffStat from tree from to tree to.
func TreeDiffStat(root, from, to string) (DiffStat, error) {
	out, err := Repo{Root: root}.gitRaw(nil, nil, "diff", "--no-ext-diff", "--numstat", "-z", from, to)
	if err != nil {
		return DiffStat{}, err
	}
	var stat DiffStat
	for _, record := range bytes.Split(out, []byte{0}) {
		fields := strings.SplitN(string(record), "\t", 3)
		if len(fields) < 3 {
			continue // a rename's paths follow in records of their own
		}
		added, addErr := strconv.Atoi(fields[0])
		deleted, deleteErr := strconv.Atoi(fields[1])
		if addErr != nil && fields[0] != "-" || deleteErr != nil && fields[1] != "-" {
			continue
		}
		stat.Files++
		stat.Added += added
		stat.Deleted += deleted
	}
	return stat, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
