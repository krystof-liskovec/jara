package machine

import (
	"context"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/nativestate"
	"krystof.liskovec/jara/internal/wire"
)

// had lists the leases this machine had last, with their proofs, for a
// control plane whose store was restored from a backup. One still being
// prepared is left out.
func (s *sessions) had() []wire.HadLease {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []wire.HadLease
	for workspace, proof := range s.proofs {
		if s.held[workspace] && !s.started[workspace] {
			continue
		}
		out = append(out, wire.HadLease{Workspace: workspace, Epoch: s.epochs[workspace], Proof: proof, Running: s.held[workspace]})
	}
	return out
}

// rewind goes back in the journals to what the control plane has stored,
// so the events it lost are sent again.
func (s *sessions) rewind(stored map[string]map[string]int64) {
	root := journal.Root()
	for workspace, seqs := range stored {
		for _, conversation := range journal.Conversations(root, workspace) {
			seq := seqs[conversation]
			if moved, err := journal.Restored(root, workspace, conversation, seq); err != nil {
				s.logger.Printf("resync %s: %v", conversation, err)
			} else if moved {
				s.logger.Printf("conversation %s: the control plane has it only up to event %d; sending the rest again", conversation, seq)
			}
		}
	}
}

// resend records the workspaces whose leases the control plane had lost
// anew: their files and native sessions. The lease of one that does not run
// ends then.
func (s *sessions) resend(ctx context.Context, control *wire.Conn, leases []wire.Lease) {
	for _, l := range leases {
		s.logger.Printf("workspace %s: the control plane was restored from a backup; sending it what is here", l.Workspace)
		s.cp.forgetSent(l.Workspace, l.Epoch)
		s.cp.final(ctx, l.Workspace, l.Epoch)
		if s.heldNow()[l.Workspace] == l.Epoch {
			continue
		}
		if err := control.Call(ctx, wire.MethodLeaseRelease, wire.ReleaseParams{Workspace: l.Workspace, Epoch: l.Epoch}, nil); err != nil {
			s.logger.Printf("workspace %s: release: %v", l.Workspace, err)
		}
	}
}

// forgetSent makes the next checkpoint of workspace send everything.
func (c *checkpointer) forgetSent(workspace string, epoch int64) {
	if c == nil {
		return
	}
	sp := c.space(workspace, epoch)
	if sp == nil {
		return
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	c.mu.Lock()
	sp.Last, sp.Seq = checkpoint.Snapshot{}, 0
	c.save()
	c.mu.Unlock()
	path := c.nativePath(workspace)
	state := nativestate.Load(path)
	state.Forget()
	if err := state.Save(path); err != nil {
		c.logger.Printf("workspace %s: send its conversations again: %v", workspace, err)
	}
}
