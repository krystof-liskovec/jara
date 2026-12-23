package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	Pending int            `json:"pending,omitempty"` // waiting prompts and tasks
}

// linkOf returns machine's current link, or nil.
func (s *Server) linkOf(machine string) *link {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.links[machine]
}

// stop ends workspace's session and releases its lease.
func (s *Server) stop(ctx context.Context, name string) error {
	w, err := s.store.Workspace(ctx, name)
	if err != nil {
		return notFound(err, "workspace", name)
	}
	lease, err := s.store.Lease(ctx, w.ID)
	waited := s.stopContinuing(w.ID)
	if err != nil || !lease.Active() {
		if waited {
			return nil // it only waited for a worker
		}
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
		status.Session, status.Pending = st.State, st.Pending
	}
	s.mu.Unlock()
	return status, nil
}

// machineRequest answers what a machine sends on its control stream besides
// hello and heartbeat.
func (s *Server) machineRequest(ctx context.Context, l *link, method string, params json.RawMessage, note bool) (any, error) {
	switch {
	case method == wire.MethodMachineLeave && !note:
		var p wire.LeaveParams
		_ = json.Unmarshal(params, &p) // none from an older jara leave
		result := s.leaveWorkspaces(ctx, l, p)
		if err := s.store.Revoke(ctx, l.machine.ID, "machine"); err != nil {
			return nil, err
		}
		s.log.Printf("%s: left the control plane", l.machine.Name)
		go s.drop(l.machine.ID, "the machine left")
		return result, nil
	case method == wire.MethodSessionState && note:
		var st wire.SessionState
		if json.Unmarshal(params, &st) != nil {
			return nil, nil
		}
		s.sessionState(ctx, l, st)
		return nil, nil
	case method == wire.MethodMachineServes && note:
		var p wire.ServesParams
		if l.machine.Role != cpstore.RoleClient || json.Unmarshal(params, &p) != nil {
			return nil, nil
		}
		l.serves.Store(p.Serves)
		_ = s.store.Record(ctx, l.machine.ID, "machine.serves", l.machine.ID, map[string]bool{"serves": p.Serves})
		s.log.Printf("%s: serves as a worker: %v", l.machine.Name, p.Serves)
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
	case method == wire.MethodEventsFork && !note:
		return s.forkEvents(ctx, l, params)
	case method == wire.MethodLeaseResume && !note:
		return s.resumeLease(ctx, l, params)
	case method == wire.MethodCredentialLease && !note:
		var p wire.CredentialParams
		if json.Unmarshal(params, &p) != nil {
			return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid parameters"}
		}
		return s.lendCredential(ctx, l, p)
	case method == wire.MethodUsageRead && !note:
		return s.usage(ctx), nil
	case method == wire.MethodAgentsUpdate && !note:
		var p wire.AgentsUpdateParams
		if len(params) > 0 && string(params) != "null" && json.Unmarshal(params, &p) != nil {
			return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid parameters"}
		}
		return s.agentsUpdateFor(ctx, l, p)
	case (method == wire.MethodSiblings || method == wire.MethodSiblingChanges) && !note:
		return s.machineSiblings(ctx, l, method, params)
	case method == wire.MethodUpdateStatus && !note:
		return s.updateStatus(), nil
	case method == wire.MethodUsageReport && !note:
		return s.reportUsage(params)
	case method == wire.MethodWorkPut && !note:
		return s.putWork(ctx, l, params)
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
				if w, err := s.store.Workspace(s.base, p.Workspace); err == nil {
					s.continueWork(s.base, w, movedNote, "fail over")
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
	s.reported(ctx, l.machine.ID, st)
	if st.State != wire.StateEnded {
		return
	}
	lease, _ := s.store.Lease(ctx, st.Workspace)
	held := lease.Active() && lease.Machine == l.machine.ID && lease.Epoch == st.Epoch
	err := s.store.SetLeaseState(ctx, st.Workspace, l.machine.ID, st.Epoch, cpstore.LeaseReleased, sessionEnded)
	if err == nil && held && st.Interrupted {
		s.log.Printf("%s: came back without the session of %s, which had work to do; continuing it", l.machine.Name, st.Workspace)
		go func() {
			if w, err := s.store.Workspace(s.base, st.Workspace); err == nil {
				s.continueWork(s.base, w, movedNote, "continuation")
			}
		}()
	}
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
