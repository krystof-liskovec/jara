package jara

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// Working-tree changes: content, mode, and entries appearing or leaving.
	inotifyTreeMask = unix.IN_MODIFY | unix.IN_ATTRIB | unix.IN_CLOSE_WRITE | unix.IN_CREATE |
		unix.IN_DELETE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_ONLYDIR
	// Git directories: only entries replaced or appearing, as Git writes
	// refs and HEAD through a lock file renamed into place.
	inotifyGitMask = unix.IN_CREATE | unix.IN_DELETE | unix.IN_MOVED_TO | unix.IN_CLOSE_WRITE | unix.IN_ONLYDIR
)

// inotifyWatcher reports changes below a checkout through inotify, one
// watch per directory. Directories created later are watched as they appear.
type inotifyWatcher struct {
	file   *os.File
	root   string
	skip   func(rel string) bool
	git    gitWatchDirs
	events chan string

	mu      sync.Mutex
	watches map[int]watchedDir
}

type watchedDir struct {
	rel  string // checkout-relative, or which Git directory (gitWatchHead, gitWatchRefs)
	path string
	git  bool
}

func newCheckoutWatcher(root string, git gitWatchDirs, skip func(rel string) bool) (checkoutWatcher, error) {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, err
	}
	// Non-blocking, so Close interrupts a pending Read through Go's poller.
	w := &inotifyWatcher{file: os.NewFile(uintptr(fd), "inotify"), root: root, skip: skip, git: git,
		events: make(chan string, 256), watches: map[int]watchedDir{}}
	if err = w.addTree(root, ""); err == nil {
		err = w.addGit()
	}
	if err != nil {
		w.file.Close()
		return nil, err
	}
	go w.read()
	return w, nil
}

func (w *inotifyWatcher) Events() <-chan string { return w.events }

func (w *inotifyWatcher) Close() error { return w.file.Close() }

// addTree watches dir (rel within the checkout) and the directories below
// it that are neither Git's nor skipped.
func (w *inotifyWatcher) addTree(dir, rel string) error {
	return filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // removed while walking
			}
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		name := rel
		if path != dir {
			sub, relErr := filepath.Rel(dir, path)
			if relErr != nil {
				return relErr
			}
			name = filepath.ToSlash(filepath.Join(rel, sub))
		}
		if entry.Name() == ".git" || name != "" && w.skip(name) {
			return filepath.SkipDir
		}
		return w.add(path, watchedDir{rel: name}, inotifyTreeMask)
	})
}

// addGit watches what a manual commit or branch switch changes: HEAD in the
// worktree's Git directory, and packed-refs and refs/heads in the common one.
func (w *inotifyWatcher) addGit() error {
	if w.git.dir == "" {
		return nil
	}
	if err := w.add(w.git.dir, watchedDir{rel: gitWatchHead, git: true}, inotifyGitMask); err != nil {
		return err
	}
	if w.git.common != w.git.dir {
		if err := w.add(w.git.common, watchedDir{rel: gitWatchHead, git: true}, inotifyGitMask); err != nil {
			return err
		}
	}
	heads := filepath.Join(w.git.common, "refs", "heads")
	return filepath.WalkDir(heads, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		return w.add(path, watchedDir{rel: gitWatchRefs, git: true}, inotifyGitMask)
	})
}

func (w *inotifyWatcher) add(path string, dir watchedDir, mask uint32) error {
	dir.path = path
	wd, err := unix.InotifyAddWatch(int(w.file.Fd()), path, mask)
	if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) {
		return nil // removed or replaced while being added
	}
	if err != nil {
		return err // ENOSPC: the user's inotify watch limit
	}
	w.mu.Lock()
	w.watches[wd] = dir
	w.mu.Unlock()
	return nil
}

func (w *inotifyWatcher) read() {
	defer close(w.events)
	buf := make([]byte, 64<<10)
	for {
		n, err := w.file.Read(buf)
		if err != nil {
			return // closed
		}
		for offset := 0; offset+unix.SizeofInotifyEvent <= n; {
			event := (*unix.InotifyEvent)(unsafe.Pointer(&buf[offset]))
			nameEnd := offset + unix.SizeofInotifyEvent + int(event.Len)
			if nameEnd > n {
				break
			}
			name := string(bytes.TrimRight(buf[offset+unix.SizeofInotifyEvent:nameEnd], "\x00"))
			offset = nameEnd
			w.handle(event, name)
		}
	}
}

func (w *inotifyWatcher) handle(event *unix.InotifyEvent, name string) {
	if event.Mask&unix.IN_Q_OVERFLOW != 0 {
		w.send(gitWatchUnknown) // changes were dropped: sync to be sure
		return
	}
	w.mu.Lock()
	dir, ok := w.watches[int(event.Wd)]
	if event.Mask&unix.IN_IGNORED != 0 {
		delete(w.watches, int(event.Wd))
	}
	w.mu.Unlock()
	if !ok || name == "" {
		return
	}
	if dir.git {
		w.handleGit(event, dir, name)
		return
	}
	rel := name
	if dir.rel != "" {
		rel = dir.rel + "/" + name
	}
	if name == ".git" && dir.rel == "" {
		return
	}
	if event.Mask&unix.IN_ISDIR != 0 && event.Mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0 {
		if w.skip(rel) {
			return
		}
		// Files may have been written before the watch existed; the new
		// directory itself is reported, so the next sync finds them.
		_ = w.addTree(filepath.Join(w.root, filepath.FromSlash(rel)), rel)
	}
	w.send(rel)
}

// handleGit reports changes to HEAD, packed-refs and branch refs, ignoring
// the index and other files Git (and syncing itself) rewrite constantly.
func (w *inotifyWatcher) handleGit(event *unix.InotifyEvent, dir watchedDir, name string) {
	if strings.HasSuffix(name, ".lock") {
		return
	}
	switch dir.rel {
	case gitWatchHead:
		if name == "HEAD" || name == "packed-refs" {
			w.send(gitWatchHead)
		}
	case gitWatchRefs:
		if event.Mask&unix.IN_ISDIR != 0 && event.Mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0 {
			// A branch such as feature/x creates refs/heads/feature.
			_ = w.add(filepath.Join(dir.path, name), watchedDir{rel: gitWatchRefs, git: true}, inotifyGitMask)
		}
		w.send(gitWatchRefs)
	}
}

func (w *inotifyWatcher) send(rel string) {
	select {
	case w.events <- rel:
	default:
		// The consumer is behind: the events it has yet to read already
		// lead to a sync, which finds this change too.
	}
}
