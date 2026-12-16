package cpstore

import (
	"context"
	"testing"
)

func TestAWorkspaceAwayFromHome(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	laptop := joinTest(t, s, "laptop")
	w, err := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit, HomeClient: laptop.ID}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetAway(ctx, w.ID, "someone-else"); err != nil {
		t.Fatal(err)
	}
	if away, _ := s.Away(ctx); len(away) != 0 {
		t.Fatal("away from a client that is not its home")
	}
	if err = s.SetAway(ctx, w.ID, laptop.ID); err != nil {
		t.Fatal(err)
	}
	if away, _ := s.Away(ctx); len(away) != 1 || away[0].ID != w.ID {
		t.Fatalf("away: %v", away)
	}
	if err = s.SetAway(ctx, w.ID, ""); err != nil {
		t.Fatal(err)
	}
	if away, _ := s.Away(ctx); len(away) != 0 {
		t.Fatal("still away after coming home")
	}
	if err = s.SetAway(ctx, w.ID, laptop.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.SetHome(ctx, w.ID, "", "owner"); err != nil {
		t.Fatal(err)
	}
	if away, _ := s.Away(ctx); len(away) != 0 {
		t.Fatal("a workspace without a home is away")
	}
}

func TestDeletingAWorkspaceKeepsItsDataAndFreesItsName(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	worker := joinTest(t, s, "build-1")
	w, err := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	lease, err := s.Grant(ctx, w.ID, worker.ID, false, "cp")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteWorkspace(ctx, "demo", "owner"); err != ErrWorkspaceRunning {
		t.Fatalf("deleting a running workspace: %v", err)
	}
	if err = s.SetLeaseState(ctx, w.ID, worker.ID, lease.Epoch, LeaseReleased, "stopped"); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteWorkspace(ctx, "demo", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Workspace(ctx, "demo"); err != ErrNotFound {
		t.Fatalf("a deleted workspace is still found: %v", err)
	}
	if list, _ := s.Workspaces(ctx); len(list) != 0 {
		t.Fatalf("listed: %v", list)
	}
	again, err := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	if err != nil || again.ID == w.ID {
		t.Fatalf("reusing the name: %v", err)
	}
	if _, err = s.Lease(ctx, w.ID); err != nil {
		t.Fatalf("the deleted workspace's lease record is gone: %v", err)
	}
}
