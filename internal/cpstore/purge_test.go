package cpstore

import (
	"context"
	"errors"
	"os"
	"testing"
)

// A deleted workspace's conversations, native files and checkpoints go,
// and a client that worked on it offline cannot bring them back.
func TestPurgingADeletedWorkspace(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	m := joinTest(t, s, "one").ID
	w, _ := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	other, _ := s.CreateWorkspace(ctx, Workspace{Name: "other", Kind: KindGit}, "owner")
	if _, err := s.Grant(ctx, w.ID, m, false, "cp"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendEvents(ctx, w.ID, "th", events(1, 3, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendEvents(ctx, other.ID, "kept", events(1, 2, 1)); err != nil {
		t.Fatal(err)
	}
	f := NativeFile{Workspace: w.ID, Conversation: "native-only", Agent: "codex", BackendID: "abc", RelPath: "sessions/x.jsonl"}
	if _, err := s.AppendNative(ctx, m, 1, f, 0, nil, []byte("one\n")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRecord(ctx, m, 1, w.ID, "native-only", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordCheckpoint(ctx, Checkpoint{Workspace: w.ID, Epoch: 1, Machine: m, Kind: CheckpointTurn, Ref: "r", Commit: "c"}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PurgeWorkspace(ctx, w.ID); err != nil || n != 0 {
		t.Fatalf("purged a workspace that is not deleted: %d %v", n, err)
	}
	if err := s.SetLeaseState(ctx, w.ID, m, 1, LeaseReleased, "test"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWorkspace(ctx, w.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PurgeWorkspace(ctx, w.ID); err != nil || n != 2 {
		t.Fatalf("purge: %d %v", n, err)
	}
	for _, path := range []string{s.eventDir("th"), s.nativeDir("native-only")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", path, err)
		}
	}
	if got, _ := s.Events(ctx, "th", 0, 0); len(got) != 0 {
		t.Fatalf("events left: %d", len(got))
	}
	if list, _ := s.Checkpoints(ctx, w.ID, 10); len(list) != 0 {
		t.Fatalf("checkpoints left: %v", list)
	}
	if got, _ := s.Events(ctx, "kept", 0, 0); len(got) != 2 {
		t.Fatalf("another workspace lost its events: %d", len(got))
	}
	if n, err := s.PurgeWorkspace(ctx, w.ID); err != nil || n != 0 {
		t.Fatalf("purging again: %d %v", n, err)
	}
	if err := s.ResumeLease(ctx, w.ID, m, 1); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("resumed the lease of a deleted workspace: %v", err)
	}
	if _, _, err := s.Fork(ctx, w.ID, "th", m, 1, 3, events(4, 5, 1)); !errors.Is(err, ErrWorkspaceDeleted) {
		t.Fatalf("forked into a deleted workspace: %v", err)
	}
}
