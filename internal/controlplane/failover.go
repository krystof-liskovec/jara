package controlplane

import (
	"context"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// movedNote starts the turn that continues one a machine was running when
// it went away.
const movedNote = "[Jara: the machine running this session went away while you were working on the latest request, " +
	"so the session moved to another machine. The working tree holds the changes up to a few seconds before that. " +
	"Check where the work stands, then continue the unfinished task.]"

// failoverLater fails over the machine's busy workspaces once it has been
// silent for OfflineAfter, unless it links again first.
func (s *Server) failoverLater(ctx context.Context, l *link) {
	wait := time.Until(time.Unix(0, l.lastBeat.Load()).Add(s.offline))
	if wait > 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
	if s.linkOf(l.machine.ID) != nil {
		return
	}
	s.failover(ctx, l.machine, movedNote)
}

// failover moves the workspaces whose turn the machine was running to
// workers, continuing the turn with note. Idle workspaces stay until
// someone opens them; a client's are never given to anyone else unasked.
func (s *Server) failover(ctx context.Context, m cpstore.Machine, note string) {
	leases, err := s.store.ActiveLeases(ctx, m.ID)
	if err != nil {
		s.log.Printf("%s: fail over: %v", m.Name, err)
		return
	}
	for _, lease := range leases {
		if !s.busyAt(lease) {
			continue
		}
		w, err := s.store.Workspace(ctx, lease.Workspace)
		if err != nil {
			continue
		}
		s.log.Printf("%s: %s was busy; moving it to a worker", m.Name, w.Name)
		s.continueWork(ctx, w, note, "fail over")
	}
}

// busyAt says whether the session under lease was last reported in a turn,
// or with waiting work: queued or scheduled prompts, a /crunch task.
func (s *Server) busyAt(lease cpstore.Lease) bool {
	s.mu.Lock()
	st, ok := s.sessions[lease.Workspace]
	s.mu.Unlock()
	return ok && st.Epoch == lease.Epoch && hasWork(st)
}

func hasWork(st wire.SessionState) bool {
	return st.State == wire.StateBusy || st.State == wire.StateWaiting || st.Pending > 0
}

// reported takes in what machine said of a session. Whether it has work is
// stored too, when that changed, for failoverLost.
func (s *Server) reported(ctx context.Context, machine string, st wire.SessionState) {
	mark := busyMark{st.Epoch, hasWork(st)}
	s.mu.Lock()
	s.sessions[st.Workspace] = st
	same := s.marked[st.Workspace] == mark
	s.mu.Unlock()
	if same || st.State == wire.StateEnded { // its lease is released next
		return
	}
	if err := s.store.SetLeaseBusy(ctx, st.Workspace, machine, st.Epoch, mark.busy); err != nil {
		s.log.Printf("record whether %s is busy: %v", st.Workspace, err)
		return
	}
	s.mu.Lock()
	if s.marked == nil {
		s.marked = map[string]busyMark{}
	}
	s.marked[st.Workspace] = mark
	s.mu.Unlock()
}

// busyMark is what the store has of a session: whether it has work, at epoch.
type busyMark struct {
	epoch int64
	busy  bool
}

// restartGrace is how long after its start the control plane waits for the
// machines to link again. They try every 38 seconds at worst.
func (s *Server) restartGrace() time.Duration { return s.offline + s.offline/2 }

// recallBusy takes up which sessions had work when the control plane
// stopped, until their machines report again.
func (s *Server) recallBusy(ctx context.Context) {
	leases, err := s.store.BusyLeases(ctx)
	if err != nil {
		s.log.Printf("read the busy sessions: %v", err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, lease := range leases {
		s.sessions[lease.Workspace] = wire.SessionState{Workspace: lease.Workspace, Epoch: lease.Epoch, State: wire.StateBusy, Busy: true}
	}
}

// failoverLost fails over the machines that went away while the control
// plane was down, or so shortly before that it had not done so: those that
// did not link since it started.
func (s *Server) failoverLost(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(s.restartGrace()):
	}
	leases, err := s.store.BusyLeases(ctx)
	if err != nil {
		s.log.Printf("fail over what was lost: %v", err)
		return
	}
	done := map[string]bool{}
	for _, lease := range leases {
		m, err := s.store.Machine(ctx, lease.Machine)
		s.mu.Lock()
		linked := s.linked[lease.Machine]
		s.mu.Unlock()
		if err != nil || done[m.ID] || linked {
			continue // one that linked and went away again has its own failover
		}
		done[m.ID] = true
		s.failover(ctx, m, movedNote)
	}
}
