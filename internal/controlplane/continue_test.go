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

// After a restart the stored work is tried again, unless its workspace was
// started or deleted meanwhile.
func TestWaitingWorkOutlivesARestart(t *testing.T) {
	defer func(d time.Duration) { continueRetry = d }(continueRetry)
	continueRetry = 10 * time.Millisecond
	ctx := context.Background()
	stored := func(s *Server) int { all, _ := s.store.Continuations(ctx); return len(all) }

	s, one, _, w := checkpointServer(t)
	base, stop := context.WithCancel(ctx)
	s.base, s.beat = base, 10*time.Millisecond
	s.continueWork(base, w, movedNote, "fail over")
	time.Sleep(50 * time.Millisecond)
	stop()
	eventually(t, "the attempts end", func() bool { return !continuingNow(s, w.ID) })
	if stored(s) != 1 {
		t.Fatal("the control plane's stop forgot the work")
	}

	next := &Server{base: ctx, store: s.store, home: s.home, log: s.log, beat: s.beat, links: map[string]*link{}, sessions: s.sessions}
	next.resumeContinuing(ctx)
	if !continuingNow(next, w.ID) {
		t.Fatal("the next control plane does not go on with it")
	}
	if err := next.stop(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the attempts end", func() bool { return !continuingNow(next, w.ID) })
	if stored(next) != 0 {
		t.Fatal("work the owner stopped is still stored")
	}

	// An attempt the stop cut short is made again; a session that runs since
	// is left alone.
	for state, want := range map[string]bool{cpstore.LeasePreparing: true, cpstore.LeaseRunning: false} {
		old, _ := s.store.Lease(ctx, w.ID)
		if err := s.store.PutContinuation(ctx, cpstore.Continuation{Workspace: w.ID, Note: "go on", Epoch: old.Epoch, Since: time.Now().Unix()}); err != nil {
			t.Fatal(err)
		}
		lease, err := s.store.Grant(ctx, w.ID, one.machine.ID, true, "owner")
		if err == nil && state == cpstore.LeaseRunning {
			err = s.store.SetLeaseState(ctx, w.ID, one.machine.ID, lease.Epoch, state, "")
		}
		if err != nil {
			t.Fatal(err)
		}
		next.resumeContinuing(ctx)
		if got := continuingNow(next, w.ID); got != want || stored(next) != btoi(want) {
			t.Fatalf("%s: continuing %v, %d stored", state, got, stored(next))
		}
		next.stopContinuing(w.ID)
		eventually(t, "the attempts end", func() bool { return !continuingNow(next, w.ID) })
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
