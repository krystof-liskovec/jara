//go:build unix

package jara

import (
	"os"
	"path/filepath"
	"syscall"

	"krystof.liskovec/jara/internal/fsutil"
)

// lockLocalRunnerStart serializes claiming a workspace and starting its
// session on this device, between windows and the daemon taking a
// conversation back. The kernel drops the lock when its holder exits.
func lockLocalRunnerStart(id string) func() {
	path := filepath.Join(fsutil.DataRoot(), "runner-local", id+".lock")
	if os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return func() {}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return func() {}
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX) != nil {
		f.Close()
		return func() {}
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }
}
