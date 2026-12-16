package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// Timeouts for asking a machine to prepare (it may clone) and to start.
var (
	prepareTimeout = 10 * time.Minute
	startTimeout   = 2 * time.Minute
)

// WorkspaceStatus is a workspace with its lease and session state.
type WorkspaceStatus struct {
	cpstore.Workspace
	Lease   *cpstore.Lease `json:"lease,omitempty"`
	Machine string         `json:"machine,omitempty"` // the lease holder's name
	Linked  bool           `json:"linked,omitempty"`  // the holder is linked
	Session string         `json:"session,omitempty"` // its last reported state
}

// linkOf returns machine's current link, or nil.
func (s *Server) linkOf(machine string) *link {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.links[machine]
}

// place picks the worker to run w: a linked worker carrying all of w's
// labels, with the fewest active leases, preferring one that already has
// the workspace. on names a worker to use instead.
func (s *Server) place(ctx context.Context, w cpstore.Workspace, on string) (*link, error) {
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return nil, err
	}
	leases, err := s.store.ActiveLeases(ctx, "")
	if err != nil {
		return nil, err
	}
	paths, err := s.store.WorkspacePaths(ctx, w.ID)
	if err != nil {
		return nil, err
	}
	load := map[string]int{}
	for _, l := range leases {
		load[l.Machine]++
	}
	var best *link
	bestScore := 0
	for _, m := range machines {
		if on != "" && m.Name != on && m.ID != on {
			continue
		}
		l := s.linkOf(m.ID)
		switch {
		case on != "" && m.Role != cpstore.RoleWorker:
			return nil, fmt.Errorf("%s is a client: the control plane runs work only on workers", m.Name)
		case on != "" && (m.RevokedAt != 0 || l == nil):
			return nil, fmt.Errorf("worker %s is not linked now", m.Name)
		case on != "" && l.draining.Load():
			return nil, fmt.Errorf("worker %s is shutting down", m.Name)
		case m.Role != cpstore.RoleWorker || m.RevokedAt != 0 || l == nil || l.draining.Load():
			continue
		}
		if missing := missingLabels(w.Labels, m.Labels); len(missing) > 0 {
			if on != "" {
				return nil, fmt.Errorf("worker %s lacks the labels %v that %s needs", m.Name, missing, w.Name)
			}
			continue
		}
		score := load[m.ID] * 2
		if _, cached := paths[m.ID]; !cached {
			score++
		}
		if best == nil || score < bestScore {
			best, bestScore = l, score
		}
	}
	if best == nil {
		if on != "" {
			return nil, fmt.Errorf("no machine named %s", on)
		}
		return nil, fmt.Errorf("no linked worker can run %s (labels %v)", w.Name, w.Labels)
	}
	return best, nil
}

func missingLabels(want, have []string) []string {
	var out []string
	for _, label := range want {
		if !slices.Contains(have, label) {
			out = append(out, label)
		}
	}
	return out
}

// open makes workspace run: on its current holder when that is linked,
// or on a worker placement picks, under a new lease. A session started
// anew gets note as its first prompt, to continue an interrupted turn.
func (s *Server) open(ctx context.Context, name, on, note string) (WorkspaceStatus, error) {
	w, err := s.store.Workspace(ctx, name)
	if err != nil {
		return WorkspaceStatus{}, notFound(err, "workspace", name)
	}
	if current, err := s.store.Lease(ctx, w.ID); err == nil && current.Active() {
		if holder := s.linkOf(current.Machine); holder != nil && (on == "" || on == holder.machine.Name || on == holder.machine.ID) {
			if current, err = s.waitPrepared(ctx, current); err != nil {
				return WorkspaceStatus{}, err
			}
			if !current.Active() {
				return WorkspaceStatus{}, fmt.Errorf("%s did not start on %s: %s", w.Name, holder.machine.Name, current.Reason)
			}
			return s.workspaceStatus(ctx, w)
		} else if holder != nil {
			return WorkspaceStatus{}, wire.Errorf(wire.ReasonBusy, "%s runs on %s; stop it first", w.Name, holder.machine.Name)
		}
	}
	target, err := s.place(ctx, w, on)
	if err != nil {
		return WorkspaceStatus{}, err
	}
	// An active lease left on a machine that is not linked is taken over:
	// that machine stops the session when it links again (see reconcile).
	lease, err := s.store.Grant(ctx, w.ID, target.machine.ID, true, "owner")
	if err != nil {
		return WorkspaceStatus{}, err
	}
	fail := func(step string, err error) (WorkspaceStatus, error) {
		_ = s.store.SetLeaseState(context.WithoutCancel(ctx), w.ID, target.machine.ID, lease.Epoch, cpstore.LeaseReleased, step+": "+err.Error())
		return WorkspaceStatus{}, fmt.Errorf("%s on %s: %w", step, target.machine.Name, err)
	}
	paths, _ := s.store.WorkspacePaths(ctx, w.ID)
	from, err := s.latestCheckpoint(ctx, w.ID)
	if err != nil {
		return fail("read the latest checkpoint", err)
	}
	control := target.control.Load()
	var prepared wire.PrepareResult
	callCtx, cancel := context.WithTimeout(ctx, prepareTimeout)
	err = control.Call(callCtx, wire.MethodWorkspacePrepare, wire.PrepareParams{Workspace: w.ID, Epoch: lease.Epoch,
		Name: w.Name, Kind: w.Kind, Origin: w.Origin, Branch: w.Branch, CheckpointSeq: lease.CheckpointSeq,
		Path: paths[target.machine.ID], Checkpoint: from}, &prepared)
	cancel()
	if err != nil {
		return fail("prepare the workspace", err)
	}
	if err = s.store.SetWorkspacePath(ctx, w.ID, target.machine.ID, prepared.Path); err != nil {
		return fail("record the workspace path", err)
	}
	seqs, latest, err := s.lastSeqs(ctx, w.ID)
	if err != nil {
		return fail("read the conversations", err)
	}
	callCtx, cancel = context.WithTimeout(ctx, startTimeout)
	err = control.Call(callCtx, wire.MethodSessionStart, wire.StartParams{Workspace: w.ID, Epoch: lease.Epoch, Conversations: seqs, Conversation: latest, Note: note}, nil)
	cancel()
	if err != nil {
		return fail("start the session", err)
	}
	if err = s.store.SetLeaseState(ctx, w.ID, target.machine.ID, lease.Epoch, cpstore.LeaseRunning, ""); err != nil {
		return WorkspaceStatus{}, err
	}
	s.log.Printf("%s: runs on %s at epoch %d", w.Name, target.machine.Name, lease.Epoch)
	return s.workspaceStatus(ctx, w)
}

// stop ends workspace's session and releases its lease.
func (s *Server) stop(ctx context.Context, name string) error {
	w, err := s.store.Workspace(ctx, name)
	if err != nil {
		return notFound(err, "workspace", name)
	}
	lease, err := s.store.Lease(ctx, w.ID)
	if err != nil || !lease.Active() {
		return fmt.Errorf("%s is not running", w.Name)
	}
	reason := "stopped by the owner"
	if holder := s.linkOf(lease.Machine); holder != nil {
		callCtx, cancel := context.WithTimeout(ctx, startTimeout)
		err = holder.control.Load().Call(callCtx, wire.MethodSessionStop,
			wire.StopParams{Workspace: w.ID, Epoch: lease.Epoch, Mode: wire.StopNow}, nil)
		cancel()
		if err != nil && wire.ReasonOf(err) != wire.ReasonStaleEpoch {
			return fmt.Errorf("stop the session on %s: %w", holder.machine.Name, err)
		}
	} else {
		reason = "stopped by the owner while the machine was away"
	}
	return s.store.SetLeaseState(ctx, w.ID, lease.Machine, lease.Epoch, cpstore.LeaseReleased, reason)
}

func (s *Server) workspaceStatus(ctx context.Context, w cpstore.Workspace) (WorkspaceStatus, error) {
	status := WorkspaceStatus{Workspace: w}
	lease, err := s.store.Lease(ctx, w.ID)
	if errors.Is(err, cpstore.ErrNotFound) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	status.Lease = &lease
	if m, err := s.store.Machine(ctx, lease.Machine); err == nil {
		status.Machine = m.Name
	}
	status.Linked = s.linkOf(lease.Machine) != nil
	s.mu.Lock()
	if st, ok := s.sessions[w.ID]; ok && st.Epoch == lease.Epoch {
		status.Session = st.State
	}
	s.mu.Unlock()
	return status, nil
}

// machineRequest answers what a machine sends on its control stream besides
// hello and heartbeat.
func (s *Server) machineRequest(ctx context.Context, l *link, method string, params json.RawMessage, note bool) (any, error) {
	switch {
	case method == wire.MethodSessionState && note:
		var st wire.SessionState
		if json.Unmarshal(params, &st) != nil {
			return nil, nil
		}
		s.sessionState(ctx, l, st)
		return nil, nil
	case method == wire.MethodLeaseClaim && !note:
		if l.machine.Role != cpstore.RoleClient {
			return nil, wire.Errorf(wire.ReasonNotPermitted, "only a client claims workspaces; workers are given them")
		}
		var p wire.ClaimParams
		if json.Unmarshal(params, &p) != nil {
			return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid parameters"}
		}
		w, err := s.store.Workspace(ctx, p.Workspace)
		if err != nil {
			return nil, notFound(err, "workspace", p.Workspace)
		}
		lease, err := s.store.Grant(ctx, w.ID, l.machine.ID, false, l.machine.Name)
		var busy *cpstore.BusyError
		if errors.As(err, &busy) {
			return nil, wire.Errorf(wire.ReasonBusy, "%s", busy.Error())
		}
		if err != nil {
			return nil, err
		}
		if p.Path != "" {
			_ = s.store.SetWorkspacePath(ctx, w.ID, l.machine.ID, p.Path)
		}
		if err = s.store.SetLeaseState(ctx, w.ID, l.machine.ID, lease.Epoch, cpstore.LeaseRunning, ""); err != nil {
			return nil, err
		}
		return wire.ClaimResult{Epoch: lease.Epoch}, nil
	case method == wire.MethodEventsAppend && !note:
		return s.appendEvents(ctx, l, params)
	case method == wire.MethodCheckpointCommit && !note:
		return s.commitCheckpoint(ctx, l, params)
	case method == wire.MethodLeaseRelease && !note:
		var p wire.ReleaseParams
		if json.Unmarshal(params, &p) != nil {
			return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid parameters"}
		}
		if p.Drain {
			l.draining.Store(true)
		}
		reason := "released by " + l.machine.Name
		if p.Drain {
			reason = l.machine.Name + " shut down"
		}
		err := s.store.SetLeaseState(ctx, p.Workspace, l.machine.ID, p.Epoch, cpstore.LeaseReleased, reason)
		if errors.Is(err, cpstore.ErrStaleEpoch) {
			return nil, wire.Errorf(wire.ReasonStaleEpoch, "the lease moved on")
		}
		if err == nil && p.Busy {
			s.log.Printf("%s: shut down during a turn in %s; moving it to a worker", l.machine.Name, p.Workspace)
			go func() {
				if _, err := s.open(context.WithoutCancel(ctx), p.Workspace, "", movedNote); err != nil {
					s.log.Printf("%s: fail over %s: %v", l.machine.Name, p.Workspace, err)
				}
			}()
		}
		return struct{}{}, err
	}
	return nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + method}
}

// sessionState records a session's reported state; an ended session
// releases its lease.
func (s *Server) sessionState(ctx context.Context, l *link, st wire.SessionState) {
	s.mu.Lock()
	s.sessions[st.Workspace] = st
	s.mu.Unlock()
	if st.State != wire.StateEnded {
		return
	}
	err := s.store.SetLeaseState(ctx, st.Workspace, l.machine.ID, st.Epoch, cpstore.LeaseReleased, "the session ended")
	if err != nil && !errors.Is(err, cpstore.ErrStaleEpoch) {
		s.log.Printf("%s: release %s: %v", l.machine.Name, st.Workspace, err)
	}
}

// waitPrepared waits while another open prepares the lease, as long as its
// holder stays linked, and returns the lease as it then is.
func (s *Server) waitPrepared(ctx context.Context, lease cpstore.Lease) (cpstore.Lease, error) {
	holder := s.linkOf(lease.Machine)
	for lease.State == cpstore.LeasePreparing && holder != nil && s.linkOf(lease.Machine) == holder {
		select {
		case <-ctx.Done():
			return lease, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		var err error
		if lease, err = s.store.Lease(ctx, lease.Workspace); err != nil {
			return lease, err
		}
	}
	return lease, nil
}
