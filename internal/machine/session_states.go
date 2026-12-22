package machine

import (
	"context"
	"fmt"
	"slices"
	"time"

	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/wire"
)

// report tells the control plane which sessions changed state, and starts
// the checkpoints their states call for. It does not wait for an ended
// session's final checkpoint: a large one takes minutes on a slow uplink,
// and without heartbeats meanwhile the control plane would take the
// machine for gone and move its other sessions.
func (s *sessions) report(ctx context.Context, control *wire.Conn) error {
	all, changed := s.states()
	s.cp.tick(ctx, all, s.workRead())
	for _, st := range changed {
		if st.State == wire.StateEnded {
			go s.finish(ctx, control, st)
			continue
		}
		if err := control.Notify(wire.MethodSessionState, st); err != nil {
			return fmt.Errorf("report a session state: %w", err)
		}
	}
	return nil
}

// finish records an ended session's workspace, then reports the end, which
// releases its lease. When the link closes first the lease stays held, and
// the next link reports the end again.
func (s *sessions) finish(ctx context.Context, control *wire.Conn, ended wire.SessionState) {
	s.cp.final(ctx, ended.Workspace, ended.Epoch)
	if ended.Interrupted {
		waitShipped(ctx, ended.Workspace) // it continues from what the control plane has
	}
	if ctx.Err() != nil || control.Notify(wire.MethodSessionState, ended) != nil {
		return
	}
	s.dropAt(ended.Workspace, ended.Epoch)
}

// waitShipped waits, for a while at most, until the link has sent the
// workspace's journal.
func waitShipped(ctx context.Context, workspace string) {
	reader := journal.NewReader(journal.Root())
	for deadline := time.Now().Add(shipWait); time.Now().Before(deadline); {
		batches, err := reader.Pending(1)
		if err != nil || !slices.ContainsFunc(batches, func(b journal.Batch) bool { return b.Workspace == workspace }) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(shipInterval):
		}
	}
}

const shipWait = 15 * time.Second

// interrupted says whether workspace's ended session was cut off with work
// to do before this process started: the machine rebooted, say. One that
// crashes while the machine runs is not continued, as it could crash again
// and again.
func (s *sessions) interrupted(workspace string, pending int) bool {
	s.mu.Lock()
	inherited := s.inherited[workspace]
	s.mu.Unlock()
	host, ok := s.host.(Interrupter)
	if !inherited || !ok {
		return false
	}
	cutOff, inTurn := host.Interrupted(workspace)
	return cutOff && (inTurn || pending > 0)
}

// states reports the held sessions, and which changed since the last call.
// Only its caller reports the changes: an ended session must reach the
// control plane as a session state, which releases the lease.
func (s *sessions) states() (all, changed []wire.SessionState) { return s.collect(true) }

// heartbeat reports the held sessions, leaving their changes to states.
func (s *sessions) heartbeat() []wire.SessionState {
	all, _ := s.collect(false)
	return all
}

func (s *sessions) collect(mark bool) (all, changed []wire.SessionState) {
	work := map[string]wire.WorkFiles{}
	defer func() {
		s.mu.Lock()
		s.work = work
		s.mu.Unlock()
	}()
	for workspace, epoch := range s.startedNow() {
		state := wire.StateEnded
		if s.host != nil {
			state = s.host.State(workspace)
		}
		st := wire.SessionState{Workspace: workspace, Epoch: epoch, State: state, Busy: state == wire.StateBusy || state == wire.StateWaiting}
		if state != wire.StateEnded {
			work[workspace], st.Pending = readWork(workspace)
			s.mu.Lock()
			delete(s.inherited, workspace)
			s.mu.Unlock()
		} else {
			_, pending := readWork(workspace)
			st.Interrupted = s.interrupted(workspace, pending)
		}
		all = append(all, st)
		s.mu.Lock()
		if mark && s.last[workspace] != state {
			s.last[workspace] = state
			changed = append(changed, st)
		}
		s.mu.Unlock()
	}
	return all, changed
}

// workRead is the waiting work the last states call read, by workspace.
func (s *sessions) workRead() map[string]wire.WorkFiles {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.work
}
