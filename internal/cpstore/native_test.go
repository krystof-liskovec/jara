package cpstore

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestNativeFilesGrowOnlyByContinuing(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	m := joinTest(t, s, "one")
	var err error
	w, _ := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	f := NativeFile{Workspace: w.ID, Conversation: "th", Agent: "codex", BackendID: "abc", RelPath: "sessions/x.jsonl"}
	if _, err = s.AppendNative(ctx, m.ID, 1, f, 0, nil, []byte("a\n")); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("without a lease: %v", err)
	}
	if _, err = s.Grant(ctx, w.ID, m.ID, false, "cp"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.AppendNative(ctx, m.ID, 1, f, 0, nil, []byte("one\n")); err != nil || n != 4 {
		t.Fatalf("first: %d %v", n, err)
	}
	if n, err := s.AppendNative(ctx, m.ID, 1, f, 4, []byte("one\n"), []byte("two\n")); err != nil || n != 8 {
		t.Fatalf("append: %d %v", n, err)
	}
	if n, err := s.AppendNative(ctx, m.ID, 1, f, 4, []byte("one\n"), []byte("dup\n")); !errors.Is(err, ErrRepair) || n != 8 {
		t.Fatalf("an offset behind the copy: %d %v", n, err)
	}
	if _, err = s.AppendNative(ctx, m.ID, 1, f, 8, []byte("other\n"), []byte("x\n")); !errors.Is(err, ErrRepair) {
		t.Fatalf("a tail that differs: %v", err)
	}
	if n, err := s.AppendNative(ctx, m.ID, 1, f, 0, nil, []byte("whole\n")); err != nil || n != 6 {
		t.Fatalf("a repair sends it whole: %d %v", n, err)
	}
	if data, _ := os.ReadFile(s.NativePath(f)); string(data) != "whole\n" {
		t.Fatalf("stored %q", data)
	}
	list, err := s.NativeFiles(ctx, w.ID)
	if err != nil || len(list) != 1 || list[0].Length != 6 || list[0].RelPath != "sessions/x.jsonl" {
		t.Fatalf("files: %+v %v", list, err)
	}
	if err = s.SetRecord(ctx, m.ID, 2, w.ID, "th", []byte("{}")); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("a record at another epoch: %v", err)
	}
}

func TestAsideCheckpointsAreNotContinuedFrom(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	m1, m2 := joinTest(t, s, "one").ID, joinTest(t, s, "two").ID
	w, _ := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	if _, err := s.Grant(ctx, w.ID, m1, false, "cp"); err != nil {
		t.Fatal(err)
	}
	c := Checkpoint{Workspace: w.ID, Epoch: 1, Machine: m1, Kind: CheckpointTurn, Ref: "r1", Commit: "c1"}
	if got, err := s.RecordCheckpoint(ctx, c); err != nil || got.Seq != 1 {
		t.Fatalf("first: %+v %v", got, err)
	}
	c.Kind, c.Ref, c.Commit = CheckpointAside, "r2", "c2"
	if got, err := s.RecordCheckpoint(ctx, c); err != nil || got.Seq != 2 {
		t.Fatalf("aside: %+v %v", got, err)
	}
	if latest, err := s.LatestCheckpoint(ctx, w.ID); err != nil || latest.Commit != "c1" {
		t.Fatalf("latest after an aside: %+v %v", latest, err)
	}
	c.Machine = m2
	if _, err := s.RecordCheckpoint(ctx, c); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("a machine without the lease: %v", err)
	}
	// A new lease continues from the same checkpoint, and counts on.
	if _, err := s.Grant(ctx, w.ID, m2, true, "cp"); err != nil {
		t.Fatal(err)
	}
	if latest, err := s.LatestCheckpoint(ctx, w.ID); err != nil || latest.Commit != "c1" {
		t.Fatalf("latest after a new lease: %+v %v", latest, err)
	}
	c.Epoch, c.Kind, c.Commit = 2, CheckpointFinal, "c3"
	if got, err := s.RecordCheckpoint(ctx, c); err != nil || got.Seq != 3 {
		t.Fatalf("next: %+v %v", got, err)
	}
	if list, _ := s.Checkpoints(ctx, w.ID, 10); len(list) != 3 || list[0].Commit != "c3" {
		t.Fatalf("list: %+v", list)
	}
}
