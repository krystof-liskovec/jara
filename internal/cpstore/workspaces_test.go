package cpstore

import (
	"context"
	"errors"
	"testing"
	"time"
)

// joinTest registers a worker named name.
func joinTest(t *testing.T, s *Store, name string) Machine {
	t.Helper()
	ctx := context.Background()
	now := time.Now().Unix()
	if err := s.CreateInvite(ctx, Invite{ID: "i-" + name, PublicKey: "ssh-ed25519 " + name, Role: RoleWorker, Name: name,
		CreatedAt: now, ExpiresAt: now + 60}, "owner"); err != nil {
		t.Fatal(err)
	}
	m, err := s.Join(ctx, "i-"+name, JoinRequest{PublicKey: "ssh-ed25519 key-" + name}, "SHA256:"+name)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestWorkspacesHaveUniqueNames(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	w, err := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit, Origin: "https://example.com/demo.git"}, "owner")
	if err != nil || w.ID == "" {
		t.Fatalf("create: %+v %v", w, err)
	}
	if _, err = s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner"); !errors.Is(err, ErrExists) {
		t.Fatalf("a second demo: %v", err)
	}
	if _, err = s.CreateWorkspace(ctx, Workspace{Name: "Bad Name", Kind: KindGit}, "owner"); err == nil {
		t.Fatal("an invalid name was accepted")
	}
	got, err := s.Workspace(ctx, "demo")
	if err != nil || got.ID != w.ID || got.Origin != w.Origin {
		t.Fatalf("by name: %+v %v", got, err)
	}
	m := joinTest(t, s, "build")
	if err = s.SetWorkspacePath(ctx, w.ID, m.ID, "/srv/a"); err != nil {
		t.Fatal(err)
	}
	if err = s.SetWorkspacePath(ctx, w.ID, m.ID, "/srv/b"); err != nil {
		t.Fatal(err)
	}
	if paths, _ := s.WorkspacePaths(ctx, w.ID); paths[m.ID] != "/srv/b" || len(paths) != 1 {
		t.Fatalf("paths = %v", paths)
	}
}

func TestLeaseEpochsOnlyGrow(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	w, _ := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	a, b := joinTest(t, s, "a"), joinTest(t, s, "b")

	first, err := s.Grant(ctx, w.ID, a.ID, false, "cp")
	if err != nil || first.Epoch != 1 || first.State != LeasePreparing {
		t.Fatalf("first grant: %+v %v", first, err)
	}
	if err = s.SetLeaseState(ctx, w.ID, a.ID, 1, LeaseRunning, ""); err != nil {
		t.Fatal(err)
	}
	var busy *BusyError
	if _, err = s.Grant(ctx, w.ID, b.ID, false, "cp"); !errors.As(err, &busy) || busy.Lease.Machine != a.ID {
		t.Fatalf("grant while busy: %v", err)
	}
	moved, err := s.Grant(ctx, w.ID, b.ID, true, "cp")
	if err != nil || moved.Epoch != 2 || moved.Machine != b.ID {
		t.Fatalf("take over: %+v %v", moved, err)
	}
	if err = s.SetLeaseState(ctx, w.ID, a.ID, 1, LeaseReleased, ""); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("the old holder changed the lease: %v", err)
	}
	if err = s.SetLeaseState(ctx, w.ID, b.ID, 2, LeaseReleased, "stopped"); err != nil {
		t.Fatal(err)
	}
	if active, _ := s.ActiveLeases(ctx, ""); len(active) != 0 {
		t.Fatalf("active after release: %+v", active)
	}
	again, err := s.Grant(ctx, w.ID, a.ID, false, "cp")
	if err != nil || again.Epoch != 3 {
		t.Fatalf("grant after release: %+v %v", again, err)
	}
	if active, _ := s.ActiveLeases(ctx, a.ID); len(active) != 1 || active[0].Epoch != 3 {
		t.Fatalf("active of a: %+v", active)
	}
}
