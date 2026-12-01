package jara

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Between turns, edits made by hand (an editor, git commit, a branch switch)
// reach the remote host shortly after they happen, so a device that loses
// power while idle leaves the host its latest files, not those of its last
// turn. A watcher reports changed paths; a burst of them becomes one sync.
const (
	// idleSyncQuiet is how long changes must pause before syncing.
	idleSyncQuiet = 2 * time.Second
	// idleSyncMaxDelay bounds the wait while something keeps writing.
	idleSyncMaxDelay = 10 * time.Second
	// idleSyncPoll is how often a checkout without a watcher (macOS, or the
	// inotify watch limit reached) is checked for changes.
	idleSyncPoll = 15 * time.Second
)

// Watcher events outside the working tree. They start with a NUL byte, which
// no workspace path contains.
const (
	gitWatchHead    = "\x00head" // HEAD or packed-refs: a switch or commit
	gitWatchRefs    = "\x00refs" // a branch ref: a commit
	gitWatchUnknown = "\x00?"    // the kernel dropped events
)

// checkoutWatcher reports changed checkout-relative paths, or the events
// above, until closed.
type checkoutWatcher interface {
	Events() <-chan string
	Close() error
}

// gitWatchDirs are a worktree's own Git directory (HEAD) and the repository's
// common one (refs, packed-refs); empty outside Git.
type gitWatchDirs struct{ dir, common string }

// idleSyncs pushes hand-made changes to the host while no turn runs. During a
// turn, the checkpoints at its end and in its course cover them.
func (lr *localRunner) idleSyncs(state func() chatDaemonState) {
	root := lr.request.Root
	var events <-chan string
	var poll <-chan time.Time
	watcher, err := watchCheckout(root)
	if err == nil {
		defer watcher.Close()
		events = watcher.Events()
	} else {
		fmt.Fprintf(os.Stderr, "Not watching the checkout (%v); checking it every %s instead.\n", err, idleSyncPoll)
		ticker := time.NewTicker(idleSyncPoll)
		defer ticker.Stop()
		poll = ticker.C
	}
	fingerprint := checkoutFingerprint(root)
	var changed map[string]bool
	var quiet, deadline <-chan time.Time
	for {
		select {
		case <-lr.stop:
			return
		case <-lr.lost:
			return
		case rel, ok := <-events:
			if !ok {
				return
			}
			if changed == nil {
				changed, deadline = map[string]bool{}, time.After(idleSyncMaxDelay)
			}
			changed[rel] = true
			quiet = time.After(idleSyncQuiet)
			continue
		case <-poll:
			if next := checkoutFingerprint(root); next != fingerprint {
				fingerprint = next
				changed = map[string]bool{gitWatchUnknown: true}
			}
		case <-quiet:
		case <-deadline:
		}
		batch := changed
		changed, quiet, deadline = nil, nil, nil
		if len(batch) == 0 {
			continue
		}
		if current := state(); !current.ActiveTurn && relevantChanges(root, batch) {
			lr.checkpointLater(current)
		}
	}
}

// watchCheckout watches root, leaving out directories that sync leaves out.
func watchCheckout(root string) (checkoutWatcher, error) {
	var git gitWatchDirs
	if out, err := gitOutput(root, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir"); err == nil {
		if dirs := strings.Fields(out); len(dirs) == 2 {
			git = gitWatchDirs{dir: dirs[0], common: dirs[1]}
		}
	}
	rules, err := readIgnore(root)
	if err != nil {
		return nil, err
	}
	ignoredDirs := map[string]bool{}
	if git.dir != "" {
		out, _ := exec.Command("git", "-C", root, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory").Output()
		for _, entry := range bytes.Split(out, []byte{0}) {
			if name, ok := strings.CutSuffix(string(entry), "/"); ok {
				ignoredDirs[name] = true
			}
		}
	}
	// Git listed the ignored directories present now; ones created later are
	// asked about one at a time.
	var started atomic.Bool
	skip := func(rel string) bool {
		if ignored(rel, rules) || ignoredDirs[rel] {
			return true
		}
		return started.Load() && git.dir != "" && gitIgnoredPaths(root, []string{rel})[rel]
	}
	watcher, err := newCheckoutWatcher(root, git, skip)
	started.Store(true)
	return watcher, err
}

// relevantChanges reports whether changed holds anything sync would send:
// Git ref changes, or paths neither .jaraignore nor Git ignores.
func relevantChanges(root string, changed map[string]bool) bool {
	rules, err := readIgnore(root)
	if err != nil {
		return true // the sync reports the broken .jaraignore
	}
	var candidates []string
	for rel := range changed {
		if strings.HasPrefix(rel, "\x00") {
			return true
		}
		if !ignored(rel, rules) {
			candidates = append(candidates, rel)
		}
	}
	gitIgnored := gitIgnoredPaths(root, candidates)
	for _, rel := range candidates {
		if !gitIgnored[rel] {
			return true
		}
	}
	return false
}

// gitIgnoredPaths returns which of paths Git ignores; tracked files never
// count. Outside Git, or when Git fails, it returns none.
func gitIgnoredPaths(root string, paths []string) map[string]bool {
	if len(paths) == 0 {
		return nil
	}
	cmd := exec.Command("git", "-C", root, "check-ignore", "--stdin", "-z")
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) { // 1: none ignored
		return nil
	}
	result := map[string]bool{}
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) > 0 {
			result[string(entry)] = true
		}
	}
	return result
}

// checkoutFingerprint summarizes the checkout cheaply, without reading file
// contents: Git's status, HEAD and branch, and the size and modification time
// of each changed path; or, outside Git, of every file.
func checkoutFingerprint(root string) string {
	sum := sha256.New()
	stat := func(rel string) {
		if info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			fmt.Fprintf(sum, "%s\x00%d\x00%d\x00%o\n", rel, info.Size(), info.ModTime().UnixNano(), info.Mode())
		} else {
			fmt.Fprintf(sum, "%s\x00-\n", rel)
		}
	}
	status, err := exec.Command("git", "-C", root, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=all").Output()
	if err == nil {
		head, _ := gitOutput(root, "rev-parse", "HEAD")
		branch, _ := gitOutput(root, "symbolic-ref", "--quiet", "HEAD")
		fmt.Fprintf(sum, "%s\x00%s\x00", head, branch)
		sum.Write(status)
		for _, entry := range bytes.Split(status, []byte{0}) {
			if len(entry) > 3 {
				stat(string(entry[3:]))
			}
		}
		return hex.EncodeToString(sum.Sum(nil))
	}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() && entry.Name() == ".git" {
			return filepath.SkipDir
		}
		if !entry.IsDir() {
			if rel, relErr := filepath.Rel(root, path); relErr == nil {
				stat(filepath.ToSlash(rel))
			}
		}
		return nil
	})
	return hex.EncodeToString(sum.Sum(nil))
}
