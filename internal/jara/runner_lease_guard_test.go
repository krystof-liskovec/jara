package jara

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A device that lost its lease while offline must not overwrite what the host
// did after continuing its conversation, even with a forced checkpoint push.
func TestStaleRunnerCannotOverwriteHostWork(t *testing.T) {
	f := newCommitSyncFixture(t)
	paths, err := runnerPathSet("w-sync")
	if err != nil {
		t.Fatal(err)
	}
	// The host replaced the offline laptop: the lease moved on to epoch 2.
	if err = saveRunnerLease(paths, runnerLease{Workspace: "w-sync", Owner: runnerHub, Epoch: 2}); err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, f.remote, "b.txt", "host edit\n")
	remoteHead := gitHead(f.remote)

	writeSyncFile(t, f.local, "a.txt", "laptop commit\n")
	f.commit(t, f.local, "laptop work")
	writeSyncFile(t, f.local, "b.txt", "laptop stale\n")
	stale := f.binding
	stale.Runner, stale.Epoch = "laptop", 1
	err = syncWorkspace(f.remoteHost, stale, f.local, "push", true, false, true)
	if err == nil || !strings.Contains(err.Error(), runnerLostMessage) {
		t.Fatalf("stale push = %v, want a lost lease", err)
	}
	if got := readSyncFile(t, f.remote, "b.txt"); got != "host edit\n" || gitHead(f.remote) != remoteHead {
		t.Fatalf("host work changed: b.txt %q, head moved %v", got, gitHead(f.remote) != remoteHead)
	}

	// The lease holder's writes go through.
	if err = saveRunnerLease(paths, runnerLease{Workspace: "w-sync", Owner: "laptop", Epoch: 3}); err != nil {
		t.Fatal(err)
	}
	current := f.binding
	current.Runner, current.Epoch = "laptop", 3
	if err = syncWorkspace(f.remoteHost, current, f.local, "push", true, false, true); err != nil {
		t.Fatal(err)
	}
	if got := readSyncFile(t, f.remote, "b.txt"); got != "laptop stale\n" || gitHead(f.remote) != gitHead(f.local) {
		t.Fatalf("lease holder's push: b.txt %q", got)
	}
}

func TestWritesWithoutALeaseAreNotChecked(t *testing.T) {
	runnerTestHomes(t)
	if err := checkWriterLease(Request{Op: "apply", ID: "ws-none"}); err != nil {
		t.Fatalf("manual sync refused: %v", err)
	}
	if err := checkWriterLease(Request{Op: "apply", ID: "ws-none", Runner: "laptop", Epoch: 1}); err == nil {
		t.Fatal("a runner write without any lease was accepted")
	}
}

// A checkpoint that fails partway must leave the lease as it was, so the
// caller cannot record conversations as sent that were never stored.
func TestFailedCheckpointLeavesLeaseUnchanged(t *testing.T) {
	runnerTestHomes(t)
	paths, err := runnerPathSet("ws-partial")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(paths.thread(".schedules"), 0700); err != nil { // makes the schedules write fail
		t.Fatal(err)
	}
	lease := runnerLease{Workspace: "ws-partial", Seq: 4, Threads: map[string]int64{"old": 4}, Conversation: "old"}
	before := lease
	checkpoint := runnerCheckpoint{Current: "new", Threads: []runnerBundle{{ThreadID: "new", Thread: json.RawMessage(`{}`)}}}
	if err = storeRunnerCheckpoint(paths, &lease, checkpoint, runnerHub); err == nil {
		t.Fatal("store succeeded despite the failing schedules write")
	}
	if lease.Seq != before.Seq || lease.Conversation != "old" || lease.HubSeq != 0 || len(lease.Threads) != 1 || lease.Threads["new"] != 0 {
		t.Fatalf("lease changed by a failed store: %+v", lease)
	}
}

// The lease lock is a kernel lock: a directory left by an older Jara's lock
// does not block it, and it serializes holders without any takeover.
func TestRunnerLeaseLockIgnoresOldLockDirectories(t *testing.T) {
	runnerTestHomes(t)
	paths, err := runnerPathSet("ws-lock")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(paths.dir, "ws-lock.lock"), 0700); err != nil { // the old lock, left behind
		t.Fatal(err)
	}
	if _, err = updateRunnerLease(paths, "ws-lock", func(lease *runnerLease) error { lease.Owner = "laptop"; return nil }); err != nil {
		t.Fatal(err)
	}
	if lease, _, _ := loadRunnerLease(paths, "ws-lock"); lease.Owner != "laptop" {
		t.Fatalf("lease = %+v", lease)
	}
}

// A device's checkpoint after the host took over stops at the first write:
// the device learns it lost the lease and records that, so it sets its own
// work aside later, and the host's files stay as they are.
func TestDeviceCheckpointStopsWhenTheHostTookOver(t *testing.T) {
	f := newCommitSyncFixture(t)
	paths, err := runnerPathSet("w-sync")
	if err != nil {
		t.Fatal(err)
	}
	if err = saveRunnerLease(paths, runnerLease{Workspace: "w-sync", Owner: runnerHub, Epoch: 2}); err != nil {
		t.Fatal(err)
	}
	writeSyncFile(t, f.remote, "b.txt", "host edit\n")
	writeSyncFile(t, f.local, "b.txt", "laptop stale\n")
	lr := &localRunner{remote: f.remoteHost, binding: f.binding, lost: make(chan struct{}),
		request: Request{ID: "w-sync", Root: f.local, Runner: "laptop", Epoch: 1, RemoteName: "fake"}}
	if err = lr.checkpoint(chatDaemonState{}); !errors.Is(err, errRunnerLost) {
		t.Fatalf("checkpoint = %v, want a lost lease", err)
	}
	if !lr.isLost() || !loadLocalRunnerMarker("w-sync").Lost {
		t.Fatal("the device did not record that it lost the lease")
	}
	if got := readSyncFile(t, f.remote, "b.txt"); got != "host edit\n" {
		t.Fatalf("host edit overwritten: %q", got)
	}
}
