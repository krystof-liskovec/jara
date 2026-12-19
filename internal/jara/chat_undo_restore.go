package jara

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"krystof.liskovec/jara/internal/checkpoint"
)

// restoreChatUndoPoint makes the working tree's files match the checkpoint
// commit, whose tree differs from nowTree (the working tree as recorded
// now): files it has are written back, files added since are deleted. Both
// trees leave out ignored files and .git, so those are never touched; nor
// are submodules, the index, HEAD or branches.
func restoreChatUndoPoint(repo checkpoint.Repo, commit, nowTree string) (chatUndoResult, error) {
	var result chatUndoResult
	top, err := repo.Git("rev-parse", "--show-toplevel")
	if err != nil {
		return result, err
	}
	out, err := repo.GitInput(nil, nil, "diff-tree", "-r", "-z", "--no-renames", commit+"^{tree}", nowTree)
	if err != nil {
		return result, err
	}
	changes, err := parseChatRawDiff(out)
	if err != nil {
		return result, err
	}
	var restore bytes.Buffer
	for _, change := range changes {
		if !safeChatUndoPath(change.path) || change.oldMode == "160000" || change.newMode == "160000" {
			continue
		}
		full := filepath.Join(top, filepath.FromSlash(change.path))
		switch change.status {
		case 'A': // added since
			if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
				return result, err
			}
			removeEmptyChatParents(top, filepath.Dir(full))
			result.Removed = append(result.Removed, change.path)
			continue
		case 'D':
			if _, statErr := os.Lstat(full); statErr == nil {
				continue // there, but left out now: ignored since; leave it be
			}
		}
		restore.WriteString(change.path)
		restore.WriteByte(0)
		result.Restored = append(result.Restored, change.path)
	}
	if restore.Len() > 0 {
		_, err = repo.GitInput([]string{"GIT_LITERAL_PATHSPECS=1"}, &restore,
			"restore", "--source="+commit, "--worktree", "--pathspec-from-file=-", "--pathspec-file-nul")
	}
	return result, err
}

type chatRawChange struct {
	oldMode, newMode string
	status           byte
	path             string
}

// parseChatRawDiff reads `git diff-tree -r -z` output.
func parseChatRawDiff(out []byte) ([]chatRawChange, error) {
	fields := bytes.Split(out, []byte{0})
	var changes []chatRawChange
	for i := 0; i+1 < len(fields); i += 2 {
		header := strings.Fields(strings.TrimPrefix(string(fields[i]), ":"))
		if len(header) != 5 || header[4] == "" {
			return nil, errors.New("unexpected git diff-tree output")
		}
		changes = append(changes, chatRawChange{oldMode: header[0], newMode: header[1], status: header[4][0], path: string(fields[i+1])})
	}
	return changes, nil
}

// safeChatUndoPath accepts a relative path inside the working tree that is
// not in a .git folder.
func safeChatUndoPath(path string) bool {
	if path == "" || strings.HasPrefix(path, "/") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

// removeEmptyChatParents removes dir and its parents up to top while they
// are empty.
func removeEmptyChatParents(top, dir string) {
	for dir != top && strings.HasPrefix(dir, top+string(filepath.Separator)) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}
