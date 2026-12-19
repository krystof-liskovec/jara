package checkpoint

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A checkpoint stages the working tree in an index of Jara's own, kept in
// the Git directory, so the repository's index is never changed:
//
//	<git dir>/jara/index   the working tree as last staged
//	<git dir>/jara/seed    the repository index it started from
//
// Kept between checkpoints, the index remembers the files it hashed, so
// only changed files are hashed again, untracked ones included. It starts
// over from a copy of the repository's index whenever that changes; until
// then it differs from a fresh copy only in the untracked files it added,
// and those that became ignored since are taken out again. A write-tree
// that fails (an object Git pruned) starts it over too.

// seed is what the private index was started from.
type seed struct {
	Key    string `json:"key"`    // the repository index it copied
	Staged string `json:"staged"` // that index's tree; empty with unmerged entries
	// Ignored are the paths the repository's index tracks although they are
	// ignored: they stay.
	Ignored []string `json:"ignored,omitempty"`
}

// repoLocks keeps one checkpoint at a time per private index in this process.
var repoLocks sync.Map

func lockGitDir(dir string) func() {
	mu, _ := repoLocks.LoadOrStore(dir, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	return mu.(*sync.Mutex).Unlock
}

// privateDir is where r's private index lives: <git dir>/jara, or
// <git dir>/<r.Private> for a process that keeps an index of its own.
func (r Repo) privateDir(gitDir string) string {
	if r.Private != "" {
		return filepath.Join(gitDir, r.Private)
	}
	return filepath.Join(gitDir, "jara")
}

// tree writes the working tree and the index as tree objects. The index's
// tree is empty when it equals HEAD's, or has unmerged entries.
func (r Repo) tree() (worktree, index string, err error) {
	gitDir, err := r.git(nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", "", err
	}
	defer lockGitDir(r.privateDir(gitDir))()
	sweepScratch(gitDir)
	worktree, index, err = r.stage(gitDir)
	if err != nil {
		// Perhaps Git pruned an object the private index names: start over.
		if removeErr := os.RemoveAll(r.privateDir(gitDir)); removeErr == nil {
			worktree, index, err = r.stage(gitDir)
		}
	}
	return worktree, index, err
}

// stage brings the private index up to the working tree and writes it.
func (r Repo) stage(gitDir string) (worktree, index string, err error) {
	dir := r.privateDir(gitDir)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", "", err
	}
	indexFile := filepath.Join(dir, "index")
	env := []string{"GIT_INDEX_FILE=" + indexFile}
	key, err := indexKey(filepath.Join(gitDir, "index"))
	if err != nil {
		return "", "", err
	}
	s := readSeed(dir)
	if _, statErr := os.Stat(indexFile); s.Key != key || statErr != nil {
		if s, err = r.reseed(gitDir, indexFile, key, env); err != nil {
			return "", "", err
		}
	}
	if s.Staged != "" {
		if head, _ := r.git(nil, "rev-parse", "--verify", "--quiet", "HEAD^{tree}"); s.Staged != head && s.Staged != emptyTree {
			// Only the private index wrote it, so Git's gc may have pruned it.
			if _, err := r.git(nil, "cat-file", "-e", s.Staged+"^{tree}"); err != nil {
				if s, err = r.reseed(gitDir, indexFile, key, env); err != nil {
					return "", "", err
				}
			}
			index = s.Staged
			if index == head || index == emptyTree {
				index = ""
			}
		}
	}
	if _, err = r.git(env, "-c", "core.untrackedCache=true", "add", "--all", "--", ":/"); err != nil {
		return "", "", err
	}
	if err = r.dropIgnored(gitDir, s, env); err != nil {
		return "", "", err
	}
	worktree, err = r.git(env, "write-tree")
	return worktree, index, err
}

// reseed starts the private index over from the repository's.
func (r Repo) reseed(gitDir, indexFile, key string, env []string) (seed, error) {
	s := seed{Key: key}
	data, err := os.ReadFile(filepath.Join(gitDir, "index"))
	switch {
	case err == nil:
		// A copy keeps the stat cache, so unchanged files are not rehashed.
		err = os.WriteFile(indexFile, data, 0600)
	case errors.Is(err, os.ErrNotExist):
		err = os.Remove(indexFile)
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	}
	if err != nil {
		return s, err
	}
	s.Staged, _ = r.git(env, "write-tree") // fails with unmerged entries
	if s.Ignored, err = r.trackedIgnored(env); err != nil {
		return s, err
	}
	encoded, err := json.Marshal(s)
	if err != nil {
		return s, err
	}
	return s, os.WriteFile(filepath.Join(r.privateDir(gitDir), "seed"), encoded, 0600)
}

func readSeed(dir string) seed {
	var s seed
	if data, err := os.ReadFile(filepath.Join(dir, "seed")); err == nil {
		_ = json.Unmarshal(data, &s)
	}
	return s
}

// trackedIgnored lists the paths the index in env tracks that are ignored.
func (r Repo) trackedIgnored(env []string) ([]string, error) {
	out, err := r.gitRaw(env, nil, "ls-files", "-z", "--cached", "--ignored", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	return splitZ(out), nil
}

// dropIgnored takes out of the private index the files it added untracked
// that are ignored now, as a fresh copy of the repository's index would
// never have added them.
func (r Repo) dropIgnored(gitDir string, s seed, env []string) error {
	ignored, err := r.trackedIgnored(env)
	if err != nil || len(ignored) == 0 {
		return err
	}
	kept := map[string]bool{}
	for _, path := range s.Ignored {
		kept[path] = true
	}
	var candidates []string
	for _, path := range ignored {
		if !kept[path] {
			candidates = append(candidates, path)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	// The repository's index may track them too: ignored only since the seed.
	out, err := r.gitRaw([]string{"GIT_INDEX_FILE=" + filepath.Join(gitDir, "index")}, nil, "ls-files", "-z", "--cached")
	if err != nil {
		return err
	}
	tracked := map[string]bool{}
	for _, path := range splitZ(out) {
		tracked[path] = true
	}
	var input bytes.Buffer
	for _, path := range candidates {
		if !tracked[path] {
			input.WriteString(path)
			input.WriteByte(0)
		}
	}
	if input.Len() == 0 {
		return nil
	}
	_, err = r.gitRaw(env, &input, "update-index", "-z", "--force-remove", "--stdin")
	return err
}

func splitZ(out []byte) []string {
	var paths []string
	for _, path := range bytes.Split(out, []byte{0}) {
		if len(path) > 0 {
			paths = append(paths, string(path))
		}
	}
	return paths
}

// gitRaw runs a Git command in r with input, returning its exact output.
func (r Repo) gitRaw(env []string, input io.Reader, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", r.Root}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	if r.GitDir != "" {
		cmd.Env = append(cmd.Env, "GIT_DIR="+r.GitDir, "GIT_WORK_TREE="+r.Root)
	}
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdin = input
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", args[0], message)
	}
	return stdout.Bytes(), nil
}

// indexKey identifies the content of the repository's index: its size and
// trailing checksum, or with index.skipHash (a zero checksum) a hash of
// all of it. A missing index is "none".
func indexKey(path string) (string, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return "none", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()
	trailer := make([]byte, min(size, 32))
	if _, err = f.ReadAt(trailer, size-int64(len(trailer))); err != nil {
		return "", err
	}
	if len(trailer) == 32 && !bytes.Equal(trailer[12:], make([]byte, 20)) {
		return strconv.FormatInt(size, 10) + ":" + hex.EncodeToString(trailer), nil
	}
	sum := sha256.New()
	if _, err = io.Copy(sum, io.NewSectionReader(f, 0, size)); err != nil {
		return "", err
	}
	return strconv.FormatInt(size, 10) + ":all:" + hex.EncodeToString(sum.Sum(nil)), nil
}

// scratchAge is how old a scratch index of an earlier Jara must be before
// it is removed: a process that made one is long done with it.
const scratchAge = time.Hour

// sweepScratch removes the scratch indexes earlier Jara versions made
// beside the repository's and left behind when they stopped mid-way.
func sweepScratch(gitDir string) {
	matches, _ := filepath.Glob(filepath.Join(gitDir, "jara-index-*"))
	for _, path := range matches {
		if info, err := os.Lstat(path); err == nil && info.IsDir() && time.Since(info.ModTime()) > scratchAge {
			_ = os.RemoveAll(path)
		}
	}
}
