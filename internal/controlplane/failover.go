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
		status, err := s.open(ctx, w.ID, openOptions{Note: note})
		if err != nil {
			s.log.Printf("%s: fail over %s: %v", m.Name, w.Name, err)
			continue
		}
		s.log.Printf("%s continues on %s at epoch %d", w.Name, status.Machine, status.Lease.Epoch)
	}
}

// busyAt says whether the session under lease was last reported in a turn,
// or with waiting work: queued or scheduled prompts, a /crunch task.
func (s *Server) busyAt(lease cpstore.Lease) bool {
	s.mu.Lock()
	st, ok := s.sessions[lease.Workspace]
	s.mu.Unlock()
	return ok && st.Epoch == lease.Epoch && (st.State == wire.StateBusy || st.State == wire.StateWaiting || st.Pending > 0)
}
