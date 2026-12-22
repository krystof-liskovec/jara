package machine

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

// While an ended session's final checkpoint is under way the link goes on
// reporting, so its heartbeats do too, and the end is only told after it.
func TestASlowFinalCheckpointDoesNotHoldUpTheLink(t *testing.T) {
	host := &fakeHost{running: map[string]bool{}}
	logger := log.New(io.Discard, "", 0)
	s := newSessions(t.TempDir(), host, logger)
	for _, w := range []string{"ends", "stays"} {
		if err := call(t, s, wire.MethodWorkspacePrepare, wire.PrepareParams{Workspace: w, Epoch: 1}); err != nil {
			t.Fatal(err)
		}
		if err := call(t, s, wire.MethodSessionStart, wire.StartParams{Workspace: w, Epoch: 1}); err != nil {
			t.Fatal(err)
		}
	}
	s.cp = newCheckpointer(s.dir, &atomic.Pointer[wire.Session]{}, logger)
	sp := &space{Root: t.TempDir(), Epoch: 1, lastAt: time.Now()}
	s.cp.spaces["ends"] = sp

	told := make(chan wire.SessionState, 10)
	ours, theirs := net.Pipe()
	cp := wire.NewConn(theirs, func(_ context.Context, method string, params json.RawMessage, _ bool) (any, error) {
		var st wire.SessionState
		if method == wire.MethodSessionState && json.Unmarshal(params, &st) == nil && st.State == wire.StateEnded {
			told <- st
		}
		return nil, nil
	})
	control := wire.NewConn(ours, nil)
	defer cp.Close()
	defer control.Close()

	sp.mu.Lock() // the final checkpoint waits here, as for a slow upload
	host.mu.Lock()
	delete(host.running, "ends")
	host.mu.Unlock()
	reported := make(chan error, 1)
	go func() { reported <- s.report(context.Background(), control) }()
	select {
	case err := <-reported:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the report waits for the final checkpoint")
	}
	select {
	case st := <-told:
		t.Fatalf("the end was told before the checkpoint: %+v", st)
	case <-time.After(100 * time.Millisecond):
	}
	if held := s.heldNow(); len(held) != 2 {
		t.Fatalf("held during the checkpoint: %v", held)
	}
	sp.mu.Unlock()
	select {
	case st := <-told:
		if st.Workspace != "ends" || st.Epoch != 1 {
			t.Fatalf("told %+v", st)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the end was never told")
	}
	waitFor(t, "the ended session's lease is dropped", func() bool { held := s.heldNow(); return len(held) == 1 && held["stays"] == 1 })
}

// A lease taken again while its old session's end is told stays.
func TestAnOldEndLeavesANewLease(t *testing.T) {
	s := newSessions(t.TempDir(), &fakeHost{running: map[string]bool{}}, log.New(io.Discard, "", 0))
	if err := s.admit("w", 2); err != nil {
		t.Fatal(err)
	}
	s.dropAt("w", 1)
	if s.heldNow()["w"] != 2 {
		t.Fatal("the new lease was dropped")
	}
}
