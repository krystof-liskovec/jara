package jara

import (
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
