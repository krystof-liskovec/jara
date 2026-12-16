package controlplane

import (
	"context"
	"errors"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// homeRetry is how long a failed return home waits to be tried again.
var homeRetry = time.Minute

// homeLoop returns workspaces to their home client, checking at every
// heartbeat interval until ctx ends.
func (s *Server) homeLoop(ctx context.Context) {
	ticker := time.NewTicker(s.beat)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.returnHome(ctx)
		}
	}
}

// returnHome starts moving every workspace that is away from its home
// client while that client is linked.
func (s *Server) returnHome(ctx context.Context) {
	away, err := s.store.Away(ctx)
	if err != nil {
		s.log.Printf("list the workspaces away from home: %v", err)
		return
	}
	for _, w := range away {
		home := s.linkOf(w.HomeClient)
		if home == nil || home.draining.Load() {
			continue
		}
		s.mu.Lock()
		busy := time.Now().Before(s.homing[w.ID])
		if !busy {
			s.homing[w.ID] = time.Now().Add(24 * time.Hour) // moving now
		}
		s.mu.Unlock()
		if busy {
			continue
		}
		go func() {
			retry := time.Time{}
			if !s.bringHome(ctx, w, home) {
				retry = time.Now().Add(homeRetry)
			}
			s.mu.Lock()
			s.homing[w.ID] = retry
			s.mu.Unlock()
		}()
	}
}

// bringHome moves w to its home client at a turn boundary: once the
// session where it runs is idle, it stops there with a final checkpoint,
// and starts in the client's folder from that checkpoint. It reports false
// when it failed and should be tried again later; a busy workspace is
// simply tried at the next check.
func (s *Server) bringHome(ctx context.Context, w cpstore.Workspace, home *link) bool {
	lease, err := s.store.Lease(ctx, w.ID)
	if err == nil && lease.Active() {
		if lease.Machine == home.machine.ID {
			return s.store.SetAway(ctx, w.ID, "") == nil
		}
		if holder := s.linkOf(lease.Machine); holder != nil {
			s.mu.Lock()
			st, ok := s.sessions[w.ID]
			s.mu.Unlock()
			if !ok || st.Epoch != lease.Epoch || st.State != wire.StateIdle {
				return true // at the next turn boundary
			}
			callCtx, cancel := context.WithTimeout(ctx, startTimeout)
			err = holder.control.Load().Call(callCtx, wire.MethodSessionStop,
				wire.StopParams{Workspace: w.ID, Epoch: lease.Epoch, Mode: wire.StopRelease}, nil)
			cancel()
			if err != nil && wire.ReasonOf(err) != wire.ReasonStaleEpoch {
				s.log.Printf("%s: stop it on %s to return home: %v", w.Name, holder.machine.Name, err)
				return false
			}
			err = s.store.SetLeaseState(ctx, w.ID, lease.Machine, lease.Epoch, cpstore.LeaseReleased, "returning home")
			if err != nil && !errors.Is(err, cpstore.ErrStaleEpoch) {
				s.log.Printf("%s: release it to return home: %v", w.Name, err)
			}
		}
	}
	s.log.Printf("%s: returning home to %s", w.Name, home.machine.Name)
	if _, err = s.open(ctx, w.ID, openOptions{Client: home}); err != nil {
		s.log.Printf("%s: return home to %s: %v", w.Name, home.machine.Name, err)
		return false
	}
	return true
}

// clientNamed is the link of the linked client named or identified by
// name, or nil.
func (s *Server) clientNamed(ctx context.Context, name string) *link {
	if name == "" {
		return nil
	}
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return nil
	}
	for _, m := range machines {
		if (m.Name == name || m.ID == name) && m.Role == cpstore.RoleClient && m.RevokedAt == 0 {
			return s.linkOf(m.ID)
		}
	}
	return nil
}
