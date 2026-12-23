package checkpoint

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Moved is what Onto did to a checkout.
type Moved struct {
	// Conflicts are the files with conflict markers now, or for binary
	// files the checkout's version.
	Conflicts []string
	// Squashed: the checkout's own commits did not go onto the target one
	// by one, so their changes are uncommitted now.
	Squashed bool
	// Before is the ref that keeps the checkout as it was; "" when nothing
	// had to move.
	Before string
}

const (
	beforeRefs = "refs/jara/land/"
	beforeKeep = 20
)

// Onto moves the checkout at root onto commit target, which others went on
// to: its own commits are replayed there and its uncommitted changes stay
// uncommitted. When that conflicts, all of its changes are left uncommitted
// on target, merged three-way with conflict markers. The index becomes
// HEAD's. When it fails, nothing changed.
func Onto(root, target string) (Moved, error) {
	var moved Moved
	top, err := Git(root, "rev-parse", "--show-toplevel")
	if err != nil {
		return moved, fmt.Errorf("this workspace is not a Git checkout: %w", err)
	}
	r := Repo{Root: top}
	head, err := r.git(nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return moved, err
	}
	base, err := r.git(nil, "merge-base", head, target)
	if err != nil {
		return moved, errors.New("this checkout and the target branch share no commit")
	}
	if base == target {
		return moved, nil
	}
	files, _, err := WorkingTree(top)
	if err != nil {
		return moved, err
	}
	newHead, newFiles, ok, err := r.replayAll(base, head, target, files)
	if err != nil {
		return moved, err
	}
	if !ok {
		moved.Squashed, newHead = head != base, target
		if newFiles, moved.Conflicts, err = r.mergeTrees(base, files, target+"^{tree}"); err != nil {
			return moved, err
		}
	}
	if moved.Before, err = r.keepBefore(Snapshot{Head: head, Tree: files}); err != nil {
		return Moved{}, err
	}
	if err = r.changeFiles(files, newFiles); err != nil {
		return Moved{}, err
	}
	if _, err = r.git(nil, "update-ref", "-m", "jara: onto "+target, "HEAD", newHead, head); err != nil {
		return Moved{}, errors.Join(err, r.changeFiles(newFiles, files))
	}
	if _, err = r.git(nil, "read-tree", newHead); err != nil {
		return moved, err
	}
	_, _ = r.git(nil, "update-index", "-q", "--refresh") // fails when files differ, as they may
	return moved, nil
}

// replayAll replays base..head on target, and the uncommitted changes in
// files on that. ok is false when something conflicts.
func (r Repo) replayAll(base, head, target, files string) (newHead, newFiles string, ok bool, err error) {
	if merges, err := r.git(nil, "rev-list", "--merges", "--max-count=1", base+".."+head); err != nil || merges != "" {
		return "", "", false, err
	}
	list, err := r.git(nil, "rev-list", "--reverse", "--topo-order", target+".."+head)
	if err != nil {
		return "", "", false, err
	}
	newHead = target
	for _, commit := range strings.Fields(list) {
		tree, conflicts, err := r.mergeTrees(commit+"^", newHead+"^{tree}", commit+"^{tree}")
		if err != nil || len(conflicts) > 0 {
			return "", "", false, err
		}
		if newHead, err = r.copyCommit(commit, tree, newHead); err != nil {
			return "", "", false, err
		}
	}
	newFiles, conflicts, err := r.mergeTrees(head, newHead+"^{tree}", files)
	return newHead, newFiles, err == nil && len(conflicts) == 0, err
}

// copyCommit makes commit again with tree on parent, keeping its author and
// message; parent itself when tree adds nothing to it.
func (r Repo) copyCommit(commit, tree, parent string) (string, error) {
	if have, err := r.git(nil, "rev-parse", parent+"^{tree}"); err != nil || have == tree {
		return parent, err
	}
	author, err := r.git(nil, "log", "-1", "--no-show-signature", "--format=%an%x00%ae%x00%aI", commit)
	if err != nil {
		return "", err
	}
	message, err := r.gitRaw(nil, nil, "log", "-1", "--no-show-signature", "--format=%B", commit)
	if err != nil {
		return "", err
	}
	who := strings.SplitN(author, "\x00", 3)
	if len(who) != 3 {
		return "", fmt.Errorf("read the author of %s", commit)
	}
	args := []string{"commit-tree", tree, "-p", parent, "-F", "-"}
	if sign, _ := r.git(nil, "config", "--type=bool", "commit.gpgsign"); sign == "true" {
		args = append(args, "-S")
	}
	env := []string{"GIT_AUTHOR_NAME=" + who[0], "GIT_AUTHOR_EMAIL=" + who[1], "GIT_AUTHOR_DATE=" + who[2]}
	out, err := r.gitRaw(env, bytes.NewReader(append(bytes.TrimRight(message, "\n"), '\n')), args...)
	return strings.TrimSpace(string(out)), err
}

// changeFiles turns the checkout's files from tree from into tree to.
func (r Repo) changeFiles(from, to string) error {
	change, err := r.gitRaw(nil, nil, "diff-tree", "-r", "-p", "--binary", from, to)
	if err != nil || len(change) == 0 {
		return err
	}
	_, err = r.gitRaw(nil, bytes.NewReader(change), "apply", "--whitespace=nowarn", "-")
	return err
}

// keepBefore keeps s under a ref of its own, and the last beforeKeep.
func (r Repo) keepBefore(s Snapshot) (string, error) {
	s, err := r.Commit(s, "Jara: before moving onto the target branch")
	if err != nil {
		return "", err
	}
	ref := beforeRefs + time.Now().UTC().Format("20060102-150405.000000000")
	if _, err = r.git(nil, "update-ref", ref, s.Commit); err != nil {
		return "", err
	}
	if old, err := r.git(nil, "for-each-ref", "--sort=-refname", "--format=%(refname)", beforeRefs); err == nil {
		for i, name := range strings.Fields(old) {
			if i >= beforeKeep {
				_, _ = r.git(nil, "update-ref", "-d", name)
			}
		}
	}
	return ref, nil
}
