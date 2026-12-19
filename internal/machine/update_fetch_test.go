package machine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"krystof.liskovec/jara/internal/wire"
)

// A release installed before is not fetched again: this worker has no link.
func TestAnInstalledReleaseIsNotFetchedAgain(t *testing.T) {
	dir := t.TempDir()
	s := newSessions(dir, SessionHost, log.New(io.Discard, "", 0))
	s.cp = newCheckpointer(dir, &atomic.Pointer[wire.Session]{}, s.logger)
	binary := []byte("#!/bin/sh\necho 9.9.9\n")
	sum := sha256.Sum256(binary)
	p := wire.UpdateParams{Version: "9.9.9", Name: "jara-linux-amd64", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(binary))}
	path := filepath.Join(versionsDir(dir), p.Version, "jara")
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	if err := os.WriteFile(path, binary, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.installRelease(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if got := readVersion(dir, "current"); got != p.Version {
		t.Fatalf("current is %q", got)
	}
	p.SHA256 = hex.EncodeToString(make([]byte, 32)) // another binary: fetched, and there is no link
	if err := s.installRelease(context.Background(), p); err == nil {
		t.Fatal("installed a binary that does not match")
	}
}
