//go:build unix

package fsutil

import (
	"errors"
	"os"
	"syscall"
	"time"
)

// ErrLockTimeout reports that another process held a lock past the wait.
var ErrLockTimeout = errors.New("lock is held by another process")

// LockFile takes an exclusive lock on the file at path, creating it, and
// waits up to timeout for another holder. The kernel releases the lock when
// its holder exits, so a crash never leaves it stale. Locks are per open
// file: a second LockFile on the same path waits even in the same process.
func LockFile(path string, timeout time.Duration) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, err
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, ErrLockTimeout
		}
		time.Sleep(20 * time.Millisecond)
	}
}
