package controlplane

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// Publishing a release removes those older than the two newest, with their
// files.
func TestTheControlPlaneKeepsTheTwoNewestReleases(t *testing.T) {
	home := t.TempDir()
	store, err := cpstore.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	s := &Server{home: home, store: store, log: log.New(io.Discard, "", 0), links: map[string]*link{}, sessions: map[string]wire.SessionState{}}
	binary := filepath.Join(t.TempDir(), "jara")
	if err = os.WriteFile(binary, []byte("jara"), 0700); err != nil {
		t.Fatal(err)
	}
	arch := "arm64" // not this machine's, so the binary is not run
	if runtime.GOARCH == "arm64" {
		arch = "amd64"
	}
	ctx := context.Background()
	for _, version := range []string{"1.0.0", "1.0.1", "1.0.2", "1.0.3"} {
		err = s.releaseAdmin(ctx, AdminRequest{Command: "release-publish", Target: version, Value: binary, Key: arch}, &AdminAnswer{})
		if err != nil {
			t.Fatal(err)
		}
	}
	releases, _ := store.Releases(ctx)
	var versions []string
	for _, r := range releases {
		versions = append(versions, r.Version)
	}
	if !slices.Equal(versions, []string{"1.0.3", "1.0.2"}) {
		t.Fatalf("releases kept: %v", versions)
	}
	for version, want := range map[string]bool{"1.0.0": false, "1.0.1": false, "1.0.2": true, "1.0.3": true} {
		if _, err = os.Stat(store.ReleaseDir(version)); (err == nil) != want {
			t.Errorf("the files of %s are there: %v, want %v", version, err == nil, want)
		}
	}
}

// The supervisor keeps the versions current, previous and pending name and
// the five newest backups, and the one a rollback would use.
func TestTheSupervisorRemovesOldVersionsAndBackups(t *testing.T) {
	home := t.TempDir()
	for _, v := range []string{"1.0.0", "1.0.1", "1.0.2", "1.0.3", "1.0.4"} {
		_ = os.MkdirAll(filepath.Join(versionsDir(home), v), 0700)
		_ = os.WriteFile(filepath.Join(versionsDir(home), v, "jara"), nil, 0700)
	}
	_ = writeVersion(home, "current", "1.0.3")
	_ = writeVersion(home, "previous", "1.0.2")
	_ = writeVersion(home, "pending", "1.0.4")
	var backups []string
	for _, name := range []string{"20261201-000000-a", "20261202-000000-b", "20261203-000000-c", "20261204-000000-d",
		"20261205-000000-e", "20261206-000000-f", "20261207-000000-g", "20261208-000000-h"} {
		backups = append(backups, filepath.Join(home, "backups", name))
		_ = os.MkdirAll(backups[len(backups)-1], 0700)
	}
	_ = os.WriteFile(filepath.Join(versionsDir(home), "backup"), []byte(backups[0]+"\n"), 0600)

	pruneHome(home, log.New(io.Discard, "", 0))

	entries, _ := os.ReadDir(versionsDir(home))
	var versions []string
	for _, e := range entries {
		if e.IsDir() {
			versions = append(versions, e.Name())
		}
	}
	if !slices.Equal(versions, []string{"1.0.2", "1.0.3", "1.0.4"}) {
		t.Fatalf("versions kept: %v", versions)
	}
	for i, b := range backups {
		_, err := os.Stat(b)
		if want := i == 0 || i >= 3; (err == nil) != want {
			t.Errorf("backup %s is there: %v, want %v", filepath.Base(b), err == nil, want)
		}
	}
	if readVersion(home, "current") != "1.0.3" {
		t.Fatal("pruning changed the version to run")
	}
}

// The binaries beside the running one are published only when they are its
// build: after jara-cp upgrade the image's old ones are not.
func TestTheControlPlanePublishesOnlyItsOwnBuild(t *testing.T) {
	dir, other := t.TempDir(), "arm64"
	if runtime.GOARCH == "arm64" {
		other = "amd64"
	}
	write := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
	}
	native, foreign := filepath.Join(dir, "jara-linux-"+runtime.GOARCH), filepath.Join(dir, "jara-linux-"+other)
	write(native, "build 2")
	write(foreign, "build 2 for "+other)
	if got := selfArtifacts(native, dir, runtime.GOARCH); got[runtime.GOARCH] != native || got[other] != foreign {
		t.Fatalf("the image's own binary: %v", got)
	}
	upgraded := filepath.Join(t.TempDir(), "jara")
	write(upgraded, "build 3")
	if got := selfArtifacts(upgraded, dir, runtime.GOARCH); len(got) != 1 || got[runtime.GOARCH] != upgraded {
		t.Fatalf("an upgraded binary: %v", got)
	}
	if got := selfArtifacts(upgraded, t.TempDir(), runtime.GOARCH); len(got) != 1 || got[runtime.GOARCH] != upgraded {
		t.Fatalf("no binaries beside: %v", got)
	}
}
