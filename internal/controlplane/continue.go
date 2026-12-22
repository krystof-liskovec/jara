package controlplane

import (
	"context"
	"errors"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
)

// Work whose machine went away continues on a worker. None may be free just
// then: the only one restarts, or is the one that went away. So the control
// plane tries again until the work runs, or someone took it in hand.
var (
	continueRetry    = 5 * time.Second // the wait after the first failure; it doubles
	continueRetryMax = time.Minute
	continueGiveUp   = 24 * time.Hour
)

// sessionEnded is the reason of a lease whose session ended by itself.
const sessionEnded = "the session ended"

// continueWork starts w on a worker with note as its first prompt. When
// that fails it returns and goes on trying in the background, until ctx
// ends. why names the occasion in the log.
func (s *Server) continueWork(ctx context.Context, w cpstore.Workspace, note, why string) {
	ctx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	if s.continuing == nil {
		s.continuing = map[string]context.CancelFunc{}
	}
	_, already := s.continuing[w.ID]
	if !already {
		s.continuing[w.ID] = cancel
	}
	s.mu.Unlock()
	if already {
		cancel()
		return
	}
	done := func() {
		s.mu.Lock()
		delete(s.continuing, w.ID)
		s.mu.Unlock()
		cancel()
	}
	last, err := s.continueOnce(ctx, w, note)
	if err == nil {
		done()
		return
	}
	s.log.Printf("%s of %s: %v; trying again until it runs", why, w.Name, err)
	go func() {
		defer done()
		if why := s.retryWork(ctx, w, note, last, err.Error()); why != "" {
			s.log.Printf("%s: no longer looking for a worker: %s", w.Name, why)
		}
	}()
}

// continueOnce tries to start w, and returns its lease as that left it.
func (s *Server) continueOnce(ctx context.Context, w cpstore.Workspace, note string) (cpstore.Lease, error) {
	status, err := s.open(ctx, w.ID, openOptions{Note: note})
	if err == nil {
		s.log.Printf("%s continues on %s at epoch %d", w.Name, status.Machine, status.Lease.Epoch)
		return *status.Lease, nil
	}
	lease, _ := s.store.Lease(ctx, w.ID)
	return lease, err
}

// retryWork tries until w runs (it returns "") or there is a reason to
// stop. last is w's lease after the latest attempt, by which it notices
// that someone else started or stopped w since.
func (s *Server) retryWork(ctx context.Context, w cpstore.Workspace, note string, last cpstore.Lease, failure string) string {
	started, wait := time.Now(), continueRetry
	var back time.Time // since when the lease's machine is linked again
	for {
		pause := wait
		if !back.IsZero() {
			pause = min(pause, s.beat)
		}
		select {
		case <-ctx.Done():
			return "stopped"
		case <-time.After(pause):
		}
		if time.Since(started) > continueGiveUp {
			return "none took it for " + continueGiveUp.String()
		}
		if _, err := s.store.Workspace(ctx, w.ID); errors.Is(err, cpstore.ErrNotFound) {
			return "it was deleted"
		} else if err != nil {
			continue
		}
		lease, err := s.store.Lease(ctx, w.ID)
		if err != nil {
			continue
		}
		switch {
		case lease.Epoch != last.Epoch:
			return "it was started again"
		case lease.Active() && s.linkOf(lease.Machine) != nil:
			// Its machine is back before any worker took it. Either the
			// session lived on, or the machine soon reports its end.
			if back.IsZero() {
				back = time.Now()
			}
			if time.Since(back) > 3*s.beat {
				return "its machine is back with the session"
			}
			continue
		case !lease.Active() && last.Active() && lease.Reason != sessionEnded:
			return lease.Reason
		}
		back = time.Time{}
		last, err = s.continueOnce(ctx, w, note)
		if err == nil {
			return ""
		}
		if err.Error() != failure {
			failure = err.Error()
			s.log.Printf("%s: %s; still trying", w.Name, failure)
		}
		wait = min(wait*2, continueRetryMax)
	}
}

// stopContinuing ends the attempts to continue workspace, if any.
func (s *Server) stopContinuing(workspace string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cancel, ok := s.continuing[workspace]
	if ok {
		cancel()
	}
	return ok
}
