package machine

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"sync"
	"testing"

	"krystof.liskovec/jara/internal/wire"
)

// fakeHost records what the machine asks of its sessions.
type fakeHost struct {
	mu      sync.Mutex
	calls   []string
	running map[string]bool
}

func (h *fakeHost) record(call string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, call)
}

func (h *fakeHost) Prepare(_ context.Context, p wire.PrepareParams) (wire.PrepareResult, error) {
	h.record("prepare " + p.Workspace)
	return wire.PrepareResult{Path: "/w/" + p.Workspace}, nil
}

func (h *fakeHost) Start(_ context.Context, p wire.StartParams) error {
	h.record("start " + p.Workspace)
	h.mu.Lock()
	h.running[p.Workspace] = true
	h.mu.Unlock()
	return nil
}

func (h *fakeHost) Stop(_ context.Context, workspace, mode string) error {
	h.record("stop " + workspace + " " + mode)
	h.mu.Lock()
	delete(h.running, workspace)
	h.mu.Unlock()
	return nil
}

func (h *fakeHost) State(workspace string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running[workspace] {
		return wire.StateIdle
	}
	return wire.StateEnded
}

func (h *fakeHost) Attach(context.Context, string, io.ReadWriteCloser) error { return nil }

func call(t *testing.T, s *sessions, method string, params any) error {
	t.Helper()
	data := mustJSON(t, params)
	_, err := s.handle(context.Background(), method, data)
	return err
}

func TestSessionsRefuseStaleEpochs(t *testing.T) {
	dir := t.TempDir()
	host := &fakeHost{running: map[string]bool{}}
	s := newSessions(dir, host, log.New(io.Discard, "", 0))
	if err := call(t, s, wire.MethodWorkspacePrepare, wire.PrepareParams{Workspace: "w1", Epoch: 2, Kind: "git"}); err != nil {
		t.Fatal(err)
	}
	// Prepared but not started: no state is reported, so the lease is not
	// released while the workspace clones.
	if all, _ := s.states(); len(all) != 0 {
		t.Fatalf("states while preparing: %+v", all)
	}
	if err := call(t, s, wire.MethodSessionStart, wire.StartParams{Workspace: "w1", Epoch: 2}); err != nil {
		t.Fatal(err)
	}
	if _, changed := s.states(); len(changed) != 1 || changed[0].State != wire.StateIdle || changed[0].Epoch != 2 {
		t.Fatalf("changed = %+v", changed)
	}
	if _, changed := s.states(); len(changed) != 0 {
		t.Fatalf("reported twice: %+v", changed)
	}
	for _, tc := range []struct {
		method string
		params any
	}{
		{wire.MethodWorkspacePrepare, wire.PrepareParams{Workspace: "w1", Epoch: 1}},
		{wire.MethodSessionStart, wire.StartParams{Workspace: "w1", Epoch: 1}},
		{wire.MethodSessionStop, wire.StopParams{Workspace: "w1", Epoch: 1, Mode: wire.StopNow}},
	} {
		if err := call(t, s, tc.method, tc.params); wire.ReasonOf(err) != wire.ReasonStaleEpoch {
			t.Fatalf("%s at an old epoch: %v", tc.method, err)
		}
	}
	if err := call(t, s, wire.MethodSessionStart, wire.StartParams{Workspace: "w1", Epoch: 3}); wire.ReasonOf(err) != wire.ReasonNotPermitted {
		t.Fatalf("start at an epoch never prepared: %v", err)
	}

	// The fence survives a restart.
	again := newSessions(dir, host, log.New(io.Discard, "", 0))
	if err := call(t, again, wire.MethodWorkspacePrepare, wire.PrepareParams{Workspace: "w1", Epoch: 1}); wire.ReasonOf(err) != wire.ReasonStaleEpoch {
		t.Fatalf("old epoch after a restart: %v", err)
	}
	if err := call(t, again, wire.MethodSessionStop, wire.StopParams{Workspace: "w1", Epoch: 2, Mode: wire.StopNow}); err != nil {
		t.Fatal(err)
	}
	if held := again.heldNow(); len(held) != 0 {
		t.Fatalf("held after stop: %v", held)
	}
}

// A heartbeat that sees a session end first must leave the change to
// states: only a reported state releases the lease.
func TestHeartbeatLeavesEndedToStates(t *testing.T) {
	host := &fakeHost{running: map[string]bool{}}
	s := newSessions(t.TempDir(), host, log.New(io.Discard, "", 0))
	if err := call(t, s, wire.MethodWorkspacePrepare, wire.PrepareParams{Workspace: "w1", Epoch: 1}); err != nil {
		t.Fatal(err)
	}
	if err := call(t, s, wire.MethodSessionStart, wire.StartParams{Workspace: "w1", Epoch: 1}); err != nil {
		t.Fatal(err)
	}
	s.states()
	host.mu.Lock()
	delete(host.running, "w1")
	host.mu.Unlock()
	if all := s.heartbeat(); len(all) != 1 || all[0].State != wire.StateEnded {
		t.Fatalf("heartbeat = %+v", all)
	}
	if _, changed := s.states(); len(changed) != 1 || changed[0].State != wire.StateEnded {
		t.Fatalf("changed after a heartbeat = %+v", changed)
	}
}

func TestReconcileStopsLeasesThatMoved(t *testing.T) {
	host := &fakeHost{running: map[string]bool{}}
	s := newSessions(t.TempDir(), host, log.New(io.Discard, "", 0))
	for _, w := range []string{"kept", "moved"} {
		if err := call(t, s, wire.MethodWorkspacePrepare, wire.PrepareParams{Workspace: w, Epoch: 1}); err != nil {
			t.Fatal(err)
		}
		if err := call(t, s, wire.MethodSessionStart, wire.StartParams{Workspace: w, Epoch: 1}); err != nil {
			t.Fatal(err)
		}
	}
	s.reconcile(context.Background(), []wire.Lease{{Workspace: "kept", Epoch: 1}, {Workspace: "moved", Epoch: 2}}, nil)
	if held := s.heldNow(); len(held) != 1 || held["kept"] != 1 {
		t.Fatalf("held = %v", held)
	}
	if host.running["moved"] || !host.running["kept"] {
		t.Fatalf("running = %v", host.running)
	}
}

func TestNoHostRefusesSessions(t *testing.T) {
	s := newSessions(t.TempDir(), nil, log.New(io.Discard, "", 0))
	if err := call(t, s, wire.MethodWorkspacePrepare, wire.PrepareParams{Workspace: "w", Epoch: 1}); wire.ReasonOf(err) != wire.ReasonNotPermitted {
		t.Fatalf("prepare without a host: %v", err)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
