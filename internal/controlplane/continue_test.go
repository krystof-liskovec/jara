package controlplane

import (
	"context"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
)

func continuingNow(s *Server, workspace string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.continuing[workspace]
	return ok
}

// While no worker can take the work, the attempts go on until the owner
// stops the workspace, or it is started or deleted.
func TestWaitingWorkIsLeftOnceSomeoneActs(t *testing.T) {
	defer func(d time.Duration) { continueRetry = d }(continueRetry)
	continueRetry = 10 * time.Millisecond
	ctx := context.Background()
	for name, act := range map[string]func(*Server, *link, cpstore.Workspace) error{
		"stopped": func(s *Server, _ *link, w cpstore.Workspace) error { return s.stop(ctx, w.ID) },
		"stopped after its machine let go": func(s *Server, one *link, w cpstore.Workspace) error {
			lease, err := s.store.Lease(ctx, w.ID)
			if err == nil {
				err = s.store.SetLeaseState(ctx, w.ID, one.machine.ID, lease.Epoch, cpstore.LeaseReleased, sessionEnded)
			}
			if err == nil {
				time.Sleep(50 * time.Millisecond) // it still waits then
				err = s.stop(ctx, w.ID)
			}
			return err
		},
		"started": func(s *Server, one *link, w cpstore.Workspace) error {
			_, err := s.store.Grant(ctx, w.ID, one.machine.ID, true, "owner")
			return err
		},
		"deleted": func(s *Server, one *link, w cpstore.Workspace) error {
			lease, _ := s.store.Lease(ctx, w.ID)
			_ = s.store.SetLeaseState(ctx, w.ID, one.machine.ID, lease.Epoch, cpstore.LeaseReleased, sessionEnded)
			return s.store.DeleteWorkspace(ctx, w.ID, "owner")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, one, _, w := checkpointServer(t)
			s.beat = 10 * time.Millisecond
			s.continueWork(ctx, w, movedNote, "fail over")
			time.Sleep(60 * time.Millisecond)
			if !continuingNow(s, w.ID) {
				t.Fatal("it gave up after a failure")
			}
			if err := act(s, one, w); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the attempts end", func() bool { return !continuingNow(s, w.ID) })
		})
	}
}
