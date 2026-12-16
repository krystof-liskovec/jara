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
