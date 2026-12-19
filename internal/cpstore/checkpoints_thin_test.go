package cpstore

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Checkpoints older than ThinAfter keep the newest of each day, every final
// one and the one the workspace continues from; younger ones stay.
func TestOldCheckpointsAreThinnedToOnePerDay(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	m := joinTest(t, s, "one").ID
	w, _ := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	if _, err := s.Grant(ctx, w.ID, m, false, "cp"); err != nil {
		t.Fatal(err)
	}
	// 200 checkpoints, 4 a day from midnight over 50 days; thinned 60 days
	// after the first, the first 120 are older than ThinAfter.
	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	for i := range 200 {
		s.now = func() time.Time { return base.Add(time.Duration(i) * 6 * time.Hour) }
		kind := CheckpointTurn
		if i == 1 {
			kind = CheckpointFinal
		}
		c := Checkpoint{Workspace: w.ID, Epoch: 1, Machine: m, Kind: kind, Ref: fmt.Sprintf("r%d", i), Commit: fmt.Sprintf("c%d", i)}
		if _, err := s.RecordCheckpoint(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	s.now = func() time.Time { return base.Add(60 * 24 * time.Hour) } // the cutoff falls at checkpoint 120
	refs, err := s.ThinCheckpoints(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Of the 120 old ones, each day keeps its last (i%4 == 3) and r1 is final.
	if len(refs) != 120-30-1 {
		t.Fatalf("%d refs to delete", len(refs))
	}
	left, _ := s.Checkpoints(ctx, w.ID, 1000)
	kept := map[string]bool{}
	for _, c := range left {
		kept[c.Ref] = true
	}
	for i := range 200 {
		want := i >= 120 || i%4 == 3 || i == 1
		if kept[fmt.Sprintf("r%d", i)] != want {
			t.Errorf("checkpoint %d kept: %v, want %v", i, !want, want)
		}
	}
	if latest, err := s.LatestCheckpoint(ctx, w.ID); err != nil || latest.Ref != "r199" {
		t.Fatalf("the checkpoint to continue from: %+v %v", latest, err)
	}
	if refs, err = s.ThinCheckpoints(ctx, w.ID); err != nil || len(refs) != 0 {
		t.Fatalf("thinning again: %v %v", refs, err)
	}
}
