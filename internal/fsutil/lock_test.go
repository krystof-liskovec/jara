package fsutil

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestLockFileExcludesOtherHoldersUntilUnlocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.lock")
	unlock, err := LockFile(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = LockFile(path, 50*time.Millisecond); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("second holder got %v, want a timeout", err)
	}
	unlock()
	again, err := LockFile(path, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	again()
}
