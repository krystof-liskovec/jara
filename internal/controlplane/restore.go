package controlplane

import (
	"context"
	"errors"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// maxEpochJump bounds how far a machine's refusal raises an epoch.
const maxEpochJump = 1 << 20

// takeBack compares the leases a linking machine had with the store. After
// the store was restored from a backup it lacks the latest ones: those it
// takes over from the machine, which proves them. A session that still runs
// goes on; for the others the lease is the machine's until it has sent what
// it has (resend) and released it. stored is what the store has of the
// workspaces' conversations, so the machine sends the events since.
func (s *Server) takeBack(ctx context.Context, l *link, had []wire.HadLease) (resend []wire.Lease, stored map[string]map[string]int64) {
	stored = map[string]map[string]int64{}
	for _, h := range had {
		if h.Epoch < 1 || !s.store.ProvesLease(h.Proof, h.Workspace, l.machine.ID, h.Epoch) {
			continue
		}
		w, err := s.store.Workspace(ctx, h.Workspace)
		if err != nil {
			if errors.Is(err, cpstore.ErrNotFound) && h.Running {
				s.log.Printf("%s: runs workspace %s, which is not in the store: deleted, or added after the backup it was restored from", l.machine.Name, h.Workspace)
			}
			continue
		}
		lease, err := s.store.Lease(ctx, w.ID)
		if err != nil && !errors.Is(err, cpstore.ErrNotFound) {
			continue
		}
		if s.tookBack(ctx, l, w, lease, h) {
			resend = append(resend, wire.Lease{Workspace: w.ID, Epoch: h.Epoch})
		}
		if seqs, _, err := s.lastSeqs(ctx, w.ID); err == nil {
			stored[w.ID] = seqs
		}
	}
	return resend, stored
}

// tookBack makes the lease the machine had the workspace's again, when the
// store is behind it.
func (s *Server) tookBack(ctx context.Context, l *link, w cpstore.Workspace, lease cpstore.Lease, h wire.HadLease) bool {
	ours := lease.Machine == l.machine.ID
	switch {
	case h.Epoch < lease.Epoch:
		return false
	case h.Epoch == lease.Epoch && (h.Running || !ours || !lease.Active()):
		return false // the store has it as it is
	}
	state := cpstore.LeasePreparing
	if h.Running {
		state = cpstore.LeaseRunning
	}
	elsewhere := lease.Active() && !ours
	if elsewhere && s.grantedSince(lease) {
		// Opened on another machine after the restore: that one goes on, and
		// what this one wrote becomes a fork.
		state = ""
	}
	if err := s.store.RestoreLease(ctx, w.ID, l.machine.ID, h.Epoch, state); err != nil {
		s.log.Printf("%s: take over its lease on %s: %v", l.machine.Name, w.Name, err)
		return false
	}
	s.log.Printf("%s: had %s at epoch %d, the store only knew epoch %d: it was restored from a backup", l.machine.Name, w.Name, h.Epoch, lease.Epoch)
	if state == "" {
		return false
	}
	if elsewhere {
		if other := s.linkOf(lease.Machine); other != nil {
			other.end("a lease moved on") // it links again and stops that session
		}
	}
	return true
}

// grantedSince says whether lease was granted by this control plane as it
// is now, not before the backup: since it started, or its session runs.
func (s *Server) grantedSince(lease cpstore.Lease) bool {
	if lease.Reason == cpstore.ReasonRestored {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.sessions[lease.Workspace]
	return lease.GrantedAt >= s.started.Unix() ||
		ok && st.Epoch == lease.Epoch && st.State != wire.StateEnded && s.links[lease.Machine] != nil
}

// behind says whether err is a machine refusing a lease because it had a
// newer one, and makes the next lease newer than that.
func (s *Server) behind(ctx context.Context, lease cpstore.Lease, err error) bool {
	var refused *wire.Error
	if !errors.As(err, &refused) || refused.Reason() != wire.ReasonStaleEpoch {
		return false
	}
	have := refused.Data.Expected - 1
	if have < lease.Epoch || have-lease.Epoch > maxEpochJump {
		return false
	}
	return s.store.RaiseEpoch(ctx, lease.Workspace, have) == nil
}
