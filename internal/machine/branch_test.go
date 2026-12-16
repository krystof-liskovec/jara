package machine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
)

// A worktree: a new workspace from another's latest checkpoint, on a branch
// of its own, running beside it.
func TestAWorktreeRunsBesideItsWorkspace(t *testing.T) {
	cpHome, _ := setup(t)
	one := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	two := startWorker(t, cpHome, "build-2", "JARA_FAKE_ROLLOUTS=1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	if _, err := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "workspace-branch", Target: "demo"}); err == nil {
		t.Fatal("a workspace that never ran was branched")
	}
	a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "build-1", Prompt: "first"})
	demo := a.Workspaces[0].ID
	root1 := filepath.Join(one.data, "workspaces", demo)
	if err := os.WriteFile(filepath.Join(root1, "wip.txt"), []byte("not committed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root1, "add", "wip.txt")
	mirror := filepath.Join(cpHome, "mirrors", demo+".git")
	waitFor(t, "the edit reaches a checkpoint", func() bool {
		refs, err := exec.Command("git", "-C", mirror, "for-each-ref", "--sort=-committerdate", "--format=%(refname)", "refs/jara/").Output()
		list := strings.Fields(string(refs))
		if err != nil || len(list) == 0 || exec.Command("git", "-C", mirror, "cat-file", "-e", list[0]+":wip.txt").Run() != nil {
			return false
		}
		// The control plane records a checkpoint just after its commit arrives.
		lease := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Lease
		return lease != nil && lease.CheckpointSeq == int64(len(list))
	})

	branched := admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-branch", Target: "demo"}).Workspaces[0]
	if branched.Name != "demo-2" || branched.Branch != "jara/demo-2" {
		t.Fatalf("branched: %+v", branched.Workspace)
	}
	a = admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo-2", On: "build-2", Prompt: "in the worktree"})
	if a.Reply != "codex: in the worktree (turn 1)" {
		t.Fatalf("the worktree's first turn: %q (a conversation of its own)", a.Reply)
	}
	root2 := filepath.Join(two.data, "workspaces", branched.ID)
	if got := readText(t, filepath.Join(root2, "wip.txt")); got != "not committed\n" {
		t.Fatalf("wip.txt in the worktree = %q", got)
	}
	if branch := gitIn(t, root2, "branch", "--show-current"); branch != "jara/demo-2" {
		t.Fatalf("the worktree is on %q", branch)
	}
	if staged := gitIn(t, root2, "diff", "--cached", "--name-only"); staged != "wip.txt" {
		t.Fatalf("staged in the worktree: %q", staged)
	}

	// Both run at once, each its own lease and conversation.
	if a = admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "second"}); a.Reply != "codex: second (turn 2)" ||
		a.Workspaces[0].Machine != "build-1" {
		t.Fatalf("demo meanwhile: %q on %s", a.Reply, a.Workspaces[0].Machine)
	}
	waitFor(t, "the worktree's conversation is stored", func() bool {
		return len(admin(t, cpHome, controlplane.AdminRequest{Command: "conversations", Target: "demo-2"}).Conversations) == 1
	})
	if again := admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-branch", Target: "demo"}).Workspaces[0]; again.Name != "demo-3" {
		t.Fatalf("a second worktree: %s", again.Name)
	}
}
