//go:build !unix

package fsutil

import (
	"errors"
	"os"
	"time"
)

// ErrLockTimeout reports that another process held a lock past the wait.
var ErrLockTimeout = errors.New("lock is held by another process")

// LockFile takes an exclusive lock by creating path exclusively. Unlike the
// Unix version, a holder that crashes leaves the file behind.
func LockFile(path string, timeout time.Duration) (unlock func(), err error) {
	deadline := time.Now().Add(timeout)
	for {
		f, err := os.OpenFile(path+".held", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			_ = f.Close()
			return func() { _ = os.Remove(path + ".held") }, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, ErrLockTimeout
		}
		time.Sleep(20 * time.Millisecond)
	}
}
