package machine

import (
	"context"
	"slices"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
)

// jara join --replace on the PC to another control plane takes its folder
// along: the previous control plane no longer has the workspace, the new
// one has it under the same ID with its whole conversation and the owner's
// uncommitted work, and the next turn there runs on the PC and continues
// the agent's session.
func TestJoinReplaceTakesTheFoldersToTheNewControlPlane(t *testing.T) {
	p := startPCProject(t)
	_, before := transcript(t, p.cpHome)
	previous := p.cpHome
	next := startCP(t, previous, "cp2.test:2222")

	joined, err := Join(context.Background(), p.pc.dir, inviteCode(t, next, "client", "pc"), "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(joined.Moved, []string{"project"}) || len(joined.Skipped) > 0 || joined.LeaveError != nil {
		t.Fatalf("moved %v, skipped %v, leave error %v", joined.Moved, joined.Skipped, joined.LeaveError)
	}
	if left := admin(t, previous, controlplane.AdminRequest{Command: "workspaces"}).Workspaces; len(left) != 0 {
		t.Fatalf("the previous control plane still has %+v", left)
	}

	p.cpHome = next
	waitFor(t, "the workspace reaches the new control plane", func() bool {
		list := admin(t, next, controlplane.AdminRequest{Command: "workspaces"}).Workspaces
		return len(list) == 1 && list[0].ID == p.id && list[0].Name == "project"
	})
	waitFor(t, "its conversation comes along", func() bool {
		c, events := transcript(t, next)
		return c.ID == p.thread && len(events) == len(before)
	})
	p.checkpointed(t, 15*time.Second)

	admin(t, next, controlplane.AdminRequest{Command: "open", Target: "project", Prompt: "after the move"})
	waitFor(t, "the PC answers on the new control plane", func() bool { return p.answered(t, "after the move", 2) })
	if ws := p.status(t); ws.Machine != "pc" {
		t.Fatalf("ran on %q, not the pc", ws.Machine)
	}
	admin(t, next, controlplane.AdminRequest{Command: "stop", Target: "project"})
}

// Joining the same control plane again keeps the PC's folder there, at
// home on the new machine.
func TestJoinReplaceOnTheSameControlPlaneKeepsTheFolders(t *testing.T) {
	p := startPCProject(t)
	joined, err := Join(context.Background(), p.pc.dir, inviteCode(t, p.cpHome, "client", "pc-new"), "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(joined.Rehomed, []string{"project"}) || len(joined.Moved) > 0 || joined.LeaveError != nil {
		t.Fatalf("rehomed %v, moved %v, leave error %v", joined.Rehomed, joined.Moved, joined.LeaveError)
	}
	admin(t, p.cpHome, controlplane.AdminRequest{Command: "open", Target: "project", Prompt: "as pc-new"})
	waitFor(t, "the new machine answers", func() bool { return p.answered(t, "as pc-new", 2) })
	if ws := p.status(t); ws.Machine != "pc-new" {
		t.Fatalf("ran on %q, not pc-new", ws.Machine)
	}
	admin(t, p.cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
}
