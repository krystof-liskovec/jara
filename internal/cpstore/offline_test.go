package cpstore

import (
	"context"
	"errors"
	"testing"
)

func TestOfflineLeasesResumeOrFork(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	laptop, other := joinTest(t, s, "laptop"), joinTest(t, s, "build")
	w, err := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.Grant(ctx, w.ID, laptop.ID, false, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetLeaseState(ctx, w.ID, laptop.ID, first.Epoch, LeaseReleased, "stopped"); err != nil {
		t.Fatal(err)
	}
	if err = s.ResumeLease(ctx, w.ID, laptop.ID, first.Epoch); err != nil {
		t.Fatal("resuming the latest lease:", err)
	}
	if l, _ := s.Lease(ctx, w.ID); l.State != LeaseRunning {
		t.Fatalf("resumed lease: %+v", l)
	}
	if _, err = s.Grant(ctx, w.ID, other.ID, true, "owner"); err != nil {
		t.Fatal(err)
	}
	if err = s.ResumeLease(ctx, w.ID, laptop.ID, first.Epoch); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("resuming a lease that moved on: %v", err)
	}
	if held, _ := s.HeldLease(ctx, w.ID, laptop.ID, first.Epoch); !held {
		t.Fatal("the laptop held epoch 1")
	}
	if held, _ := s.HeldLease(ctx, w.ID, laptop.ID, first.Epoch+1); held {
		t.Fatal("the laptop never held epoch 2")
	}

	main := []Event{{Seq: 1, Epoch: 1, Kind: "user.message"}, {Seq: 2, Epoch: 2, Kind: "user.message"}}
	if _, err = s.AppendEvents(ctx, w.ID, "conv", main); err != nil {
		t.Fatal(err)
	}
	offline := []Event{{Seq: 2, Epoch: 1, Kind: "user.message"}, {Seq: 3, Epoch: 1, Kind: "turn.completed"}}
	id, acked, err := s.Fork(ctx, w.ID, "conv", laptop.ID, 1, 1, offline)
	if err != nil || acked != 3 {
		t.Fatalf("fork: %s %d %v", id, acked, err)
	}
	if again, _, err := s.Fork(ctx, w.ID, "conv", laptop.ID, 1, 1, offline); err != nil || again != id {
		t.Fatalf("the fork sent again: %s %v", again, err)
	}
	c, err := s.Conversation(ctx, id)
	if err != nil || c.ForkedFrom != "conv" || c.ForkSeq != 1 || c.LastSeq != 3 {
		t.Fatalf("fork conversation: %+v %v", c, err)
	}
	if events, _ := s.Events(ctx, id, 0, 0); len(events) != 2 || events[0].Seq != 2 {
		t.Fatalf("fork events: %+v", events)
	}
	if p, _ := s.Conversation(ctx, "conv"); p.LastSeq != 2 {
		t.Fatalf("the CP's line changed: %+v", p)
	}
}
