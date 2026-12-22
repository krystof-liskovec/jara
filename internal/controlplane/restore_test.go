package controlplane

import (
	"context"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// A linking machine's proven lease the store does not know replaces the
// older one, unless the workspace was opened elsewhere after the restore.
func TestTakingBackLeases(t *testing.T) {
	for name, c := range map[string]struct {
		epoch             int64
		running, forged   bool
		holder            string // of the lease the store knows, at epoch 1
		since             bool   // granted after the restore
		machine, state    string // the lease then
		epochThen, resent int64
	}{
		"running":           {epoch: 5, running: true, holder: "two", machine: "one", state: cpstore.LeaseRunning, epochThen: 5, resent: 1},
		"ended":             {epoch: 5, holder: "two", machine: "one", state: cpstore.LeasePreparing, epochThen: 5, resent: 1},
		"ended, same lease": {epoch: 1, holder: "one", machine: "one", state: cpstore.LeasePreparing, epochThen: 1, resent: 1},
		"still held":        {epoch: 1, running: true, holder: "one", machine: "one", state: cpstore.LeaseRunning, epochThen: 1},
		"forged":            {epoch: 5, running: true, forged: true, holder: "two", machine: "two", state: cpstore.LeaseRunning, epochThen: 1},
		"opened elsewhere":  {epoch: 5, running: true, holder: "two", since: true, machine: "two", state: cpstore.LeaseRunning, epochThen: 1},
	} {
		t.Run(name, func(t *testing.T) {
			s, one, two, _ := checkpointServer(t)
			ctx := context.Background()
			ids := map[string]string{"one": one.machine.ID, "two": two.machine.ID}
			w, err := s.store.CreateWorkspace(ctx, cpstore.Workspace{Name: "restored", Kind: cpstore.KindGit}, "owner")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.store.Grant(ctx, w.ID, ids[c.holder], false, "cp"); err != nil {
				t.Fatal(err)
			}
			_ = s.store.SetLeaseState(ctx, w.ID, ids[c.holder], 1, cpstore.LeaseRunning, "")
			s.started = time.Now().Add(time.Hour)
			if c.since {
				s.started = time.Now().Add(-time.Hour)
			}
			proof, _ := s.store.LeaseProof(w.ID, one.machine.ID, c.epoch)
			if c.forged {
				proof, _ = s.store.LeaseProof(w.ID, two.machine.ID, c.epoch)
			}
			resend, stored := s.takeBack(ctx, one, []wire.HadLease{{Workspace: w.ID, Epoch: c.epoch, Proof: proof, Running: c.running}})
			lease, err := s.store.Lease(ctx, w.ID)
			if err != nil || lease.Machine != ids[c.machine] || lease.Epoch != c.epochThen || lease.State != c.state || int64(len(resend)) != c.resent {
				t.Fatalf("lease %+v, resend %v, %v", lease, resend, err)
			}
			if _, told := stored[w.ID]; told == c.forged {
				t.Fatalf("stored = %v", stored)
			}
			// What it wrote under a lease it proved is kept, if only as a fork.
			if held, _ := s.store.HeldLease(ctx, w.ID, one.machine.ID, c.epoch); held == c.forged {
				t.Fatalf("held = %v", held)
			}
		})
	}
}

// A machine without a proof refuses the lease and says which it would take.
func TestAnEpochIsRaisedOnlyWithinReason(t *testing.T) {
	s, one, _, w := checkpointServer(t)
	ctx := context.Background()
	lease, _ := s.store.Lease(ctx, w.ID)
	_ = s.store.SetLeaseState(ctx, w.ID, one.machine.ID, lease.Epoch, cpstore.LeaseReleased, "refused")
	refusal := func(expected int64) error {
		err := wire.Errorf(wire.ReasonStaleEpoch, "older")
		err.Data.Expected = expected
		return err
	}
	for _, expected := range []int64{0, 1, 1 << 60} {
		if s.behind(ctx, lease, refusal(expected)) {
			t.Fatalf("the epoch was raised for %d", expected)
		}
	}
	if !s.behind(ctx, lease, refusal(8)) {
		t.Fatal("the epoch was not raised")
	}
	if next, err := s.store.Grant(ctx, w.ID, one.machine.ID, false, "cp"); err != nil || next.Epoch != 8 {
		t.Fatalf("granted %+v, %v", next, err)
	}
}
