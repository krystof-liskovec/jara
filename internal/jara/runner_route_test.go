package jara

import (
	"errors"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A checkpoint the host cannot install must keep the lease with the device:
// running the host's stale copy would lose the device's last turns once a
// device claims the conversation back.
func TestFailedCheckpointImportKeepsTheLease(t *testing.T) {
	runnerTestHomes(t)
	paths, err := runnerPathSet("ws-stale") // no workspace record: the import fails
	if err != nil {
		t.Fatal(err)
	}
	offline := runnerLease{Workspace: "ws-stale", Owner: "laptop", Epoch: 3, LastSeen: time.Now().Add(-time.Hour).Unix(),
		Busy: true, Conversation: "thread-1", LastRunner: "laptop", Seq: 5, HubSeq: 2}
	if err = saveRunnerLease(paths, offline); err != nil {
		t.Fatal(err)
	}
	unchanged := func(step string) {
		t.Helper()
		lease, _, _ := loadRunnerLease(paths, "ws-stale")
		if lease.Owner != "laptop" || lease.Epoch != 3 || lease.LastRunner != "laptop" || lease.HubSeq != 2 {
			t.Fatalf("%s moved the lease: %+v", step, lease)
		}
	}
	q := Request{ID: "ws-stale"}
	if conn, err := hubRunnerRoute(&q); conn != nil || err == nil {
		t.Fatalf("opening on the host without the checkpoint = %v %v", conn, err)
	}
	unchanged("opening on the host")
	if err = continueOnHub("ws-stale", "went offline", func(runnerLease) bool { return true }); err == nil {
		t.Fatal("continuing on the host without the checkpoint succeeded")
	}
	unchanged("continuing on the host")
}

// The host keeps trying to continue a device's work until its session runs
// or a device takes the conversation back: nothing else would restart it.
func TestContinueOnHubRetriesUntilTheSessionRunsOrTheLeaseMoves(t *testing.T) {
	runnerTestHomes(t)
	makeRunnerWorkspace(t, "ws-retry")
	paths, err := runnerPathSet("ws-retry")
	if err != nil {
		t.Fatal(err)
	}
	busy := runnerLease{Workspace: "ws-retry", Owner: "laptop", Epoch: 1, LastSeen: time.Now().Add(-time.Hour).Unix(),
		Busy: true, Conversation: "thread-1"}
	hubStartRetry = time.Millisecond
	t.Cleanup(func() { startHubSession, hubStartRetry = ensureChatDaemon, 2*time.Second })

	attempts := 0
	startHubSession = func(Request) (net.Conn, bool, error) {
		if attempts++; attempts < 5 {
			return nil, false, errors.New("the workspace is locked")
		}
		conn, _ := net.Pipe()
		return conn, false, nil
	}
	if err = saveRunnerLease(paths, busy); err != nil {
		t.Fatal(err)
	}
	if err = continueOnHub("ws-retry", "went offline", func(runnerLease) bool { return true }); err != nil || attempts != 5 {
		t.Fatalf("continue after failed starts = %v after %d attempts", err, attempts)
	}

	attempts = 0
	startHubSession = func(Request) (net.Conn, bool, error) {
		if attempts++; attempts == 2 { // a device claims the conversation meanwhile
			if _, err := updateRunnerLease(paths, "ws-retry", func(lease *runnerLease) error {
				lease.Owner, lease.Epoch = "desktop", lease.Epoch+1
				return nil
			}); err != nil {
				t.Error(err)
			}
		}
		return nil, false, errors.New("the workspace is locked")
	}
	if err = saveRunnerLease(paths, busy); err != nil {
		t.Fatal(err)
	}
	if err = continueOnHub("ws-retry", "went offline", func(runnerLease) bool { return true }); err != nil || attempts != 2 {
		t.Fatalf("continue after a device took over = %v after %d attempts", err, attempts)
	}
}

// The watcher outlives errors: it stops only once no device holds the lease.
func TestRunnerWatchKeepsWatchingAfterAnError(t *testing.T) {
	runnerTestHomes(t)
	paths, err := runnerPathSet("ws-watch") // no workspace record: continuing fails
	if err != nil {
		t.Fatal(err)
	}
	runnerWatchPoll = 10 * time.Millisecond
	t.Cleanup(func() { runnerWatchPoll = time.Second })
	if err = saveRunnerLease(paths, runnerLease{Workspace: "ws-watch", Owner: "laptop", Epoch: 1,
		LastSeen: time.Now().Add(-time.Hour).Unix(), Busy: true, Conversation: "thread-1", Seq: 2}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- runRunnerWatch(Request{ID: "ws-watch"}) }()
	select {
	case err = <-done:
		t.Fatalf("watch ended while the device held the lease: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if err = saveRunnerLease(paths, runnerLease{Workspace: "ws-watch", Epoch: 2}); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		if err != nil {
			t.Fatalf("watch ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not end once no device held the lease")
	}
}

// A device that claimed the workspace while the host's session was starting
// saw no session to stop; that session must then not run alongside it.
func TestHostSessionDoesNotStartForAClaimedWorkspace(t *testing.T) {
	runnerTestHomes(t)
	paths, err := runnerPathSet("ws-claimed")
	if err != nil {
		t.Fatal(err)
	}
	if err = saveRunnerLease(paths, runnerLease{Workspace: "ws-claimed", Owner: "laptop", Epoch: 2, LastSeen: time.Now().Unix()}); err != nil {
		t.Fatal(err)
	}
	if _, err = hubRunnerDaemon(Request{ID: "ws-claimed"}, &exec.Cmd{}, nil); err == nil || !strings.Contains(err.Error(), "laptop") {
		t.Fatalf("host session for a claimed workspace = %v", err)
	}
	if err = saveRunnerLease(paths, runnerLease{Workspace: "ws-claimed", Epoch: 3, LastRunner: runnerHub}); err != nil {
		t.Fatal(err)
	}
	if _, err = hubRunnerDaemon(Request{ID: "ws-claimed"}, &exec.Cmd{}, nil); err != nil {
		t.Fatalf("host session for its own workspace = %v", err)
	}
}
