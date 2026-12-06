//go:build unix

package jara

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"krystof.liskovec/jara/internal/fsutil"
)

// lockLocalRunnerStart serializes claiming a workspace and starting its
// session on this device, between windows and the daemon taking a
// conversation back. The kernel drops the lock when its holder exits.
// Without the lock two claims could replace each other's session, so a lock
// that cannot be taken is an error.
func lockLocalRunnerStart(id string) (func(), error) {
	path := filepath.Join(fsutil.DataRoot(), "runner-local", id+".lock")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("lock this device's session start: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("lock this device's session start: %w", err)
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("lock this device's session start: %w", err)
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}
