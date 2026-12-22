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
	ctx, done, ok := s.beginContinuing(ctx, w.ID)
	if !ok {
		return
	}
	c := cpstore.Continuation{Workspace: w.ID, Note: note, Since: time.Now().Unix()}
	last, _ := s.store.Lease(ctx, w.ID)
	s.keepContinuation(ctx, &c, last)
	last, err := s.continueOnce(ctx, w, note)
	if err == nil {
		done()
		return
	}
	s.keepContinuation(ctx, &c, last)
	s.log.Printf("%s of %s: %v; trying again until it runs", why, w.Name, err)
	go func() {
		defer done()
		s.retryWork(ctx, w, c, last, err.Error(), continueRetry)
	}()
}

// resumeContinuing goes on with the work that waited for a worker when the
// control plane stopped. The machines have the time to link again first: one
// of them may still run the session.
func (s *Server) resumeContinuing(ctx context.Context) {
	waiting, err := s.store.Continuations(ctx)
	if err != nil {
		s.log.Printf("read the work waiting for a worker: %v", err)
		return
	}
	for _, c := range waiting {
		w, err := s.store.Workspace(ctx, c.Workspace)
		lease, leaseErr := s.store.Lease(ctx, c.Workspace)
		if err == nil && leaseErr == nil && lease.State == cpstore.LeasePreparing {
			// An attempt the stop cut short.
			_ = s.store.SetLeaseState(ctx, w.ID, lease.Machine, lease.Epoch, cpstore.LeaseReleased, "the control plane restarted")
			lease.State, c.Epoch = cpstore.LeaseReleased, lease.Epoch
		}
		if err != nil || leaseErr != nil || lease.Epoch != c.Epoch {
			_ = s.store.DeleteContinuation(ctx, c.Workspace) // it was deleted, or runs
			continue
		}
		ctx, done, ok := s.beginContinuing(ctx, w.ID)
		if !ok {
			continue
		}
		s.keepContinuation(ctx, &c, lease)
		s.log.Printf("%s still waits for a worker", w.Name)
		go func() {
			defer done()
			s.retryWork(ctx, w, c, lease, "", max(s.restartGrace(), continueRetry))
		}()
	}
}

// beginContinuing marks workspace as one whose work waits for a worker;
// done ends that. It is not ok when it is one already.
func (s *Server) beginContinuing(parent context.Context, workspace string) (ctx context.Context, done func(), ok bool) {
	ctx, cancel := context.WithCancel(parent)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.continuing == nil {
		s.continuing = map[string]context.CancelFunc{}
	}
	if _, already := s.continuing[workspace]; already {
		cancel()
		return nil, nil, false
	}
	s.continuing[workspace] = cancel
	return ctx, func() {
		if s.base == nil || s.base.Err() == nil { // else the next start goes on with it
			if err := s.store.DeleteContinuation(context.WithoutCancel(ctx), workspace); err != nil {
				s.log.Printf("forget the work that waited for a worker: %v", err)
			}
		}
		s.mu.Lock()
		delete(s.continuing, workspace)
		s.mu.Unlock()
		cancel()
	}, true
}

// keepContinuation stores c, whose workspace has the lease last, for a
// restart of the control plane.
func (s *Server) keepContinuation(ctx context.Context, c *cpstore.Continuation, last cpstore.Lease) {
	c.Epoch = last.Epoch
	if err := s.store.PutContinuation(ctx, *c); err != nil && ctx.Err() == nil {
		s.log.Printf("keep the work waiting for a worker: %v", err)
	}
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

// retryWork tries until w runs or there is a reason to stop, which it logs.
func (s *Server) retryWork(ctx context.Context, w cpstore.Workspace, c cpstore.Continuation, last cpstore.Lease, failure string, wait time.Duration) {
	if why := s.retryUntil(ctx, w, c, last, failure, wait); why != "" {
		s.log.Printf("%s: no longer looking for a worker: %s", w.Name, why)
	}
}

// retryUntil returns "" once w runs, or why it stopped trying. last is w's
// lease after the latest attempt, by which it notices that someone else
// started or stopped w since; the next one is after wait.
func (s *Server) retryUntil(ctx context.Context, w cpstore.Workspace, c cpstore.Continuation, last cpstore.Lease, failure string, wait time.Duration) string {
	started := time.Unix(c.Since, 0)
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
		last, err = s.continueOnce(ctx, w, c.Note)
		if err == nil {
			return ""
		}
		s.keepContinuation(ctx, &c, last)
		if err.Error() != failure {
			failure = err.Error()
			s.log.Printf("%s: %s; still trying", w.Name, failure)
		}
		wait = min(max(wait, continueRetry)*2, continueRetryMax)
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
