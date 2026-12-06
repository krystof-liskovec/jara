//go:build unix

package jara

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A start lock that cannot be taken must stop the claim: going ahead
// unlocked lets a window and the daemon replace each other's session.
func TestLocalRunnerStartLockReportsFailure(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(data, nil, 0600); err != nil { // not a directory
		t.Fatal(err)
	}
	t.Setenv("JARA_DATA", data)
	if unlock, err := lockLocalRunnerStart("local-abc"); err == nil {
		unlock()
		t.Fatal("start lock succeeded without its directory")
	}
}

func TestLocalRunnerStartLockExcludesSecondHolder(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	unlock, err := lockLocalRunnerStart("local-abc")
	if err != nil {
		t.Fatal(err)
	}
	second := make(chan struct{})
	go func() {
		if again, err := lockLocalRunnerStart("local-abc"); err == nil {
			again()
		}
		close(second)
	}()
	select {
	case <-second:
		t.Fatal("second holder took the start lock while it was held")
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	<-second
}
