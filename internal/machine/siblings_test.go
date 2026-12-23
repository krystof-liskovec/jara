package machine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/controlplane"
)

// A repository cloned on the laptop and on the PC, changed on both: each
// clone is a workspace, they know each other, and one takes over the
// other's changes from the control plane with that machine's files alone.
func TestClonesOnTwoClientsAreSiblings(t *testing.T) {
	cpHome, _ := setup(t)
	laptop, onLaptop := laptopWithFolder(t, cpHome)
	origin := gitIn(t, onLaptop.Path, "remote", "get-url", "origin")
	pc := startMachine(t, cpHome, "client", "pc", "JARA_FAKE_ROLLOUTS=1")
	t.Setenv("JARA_MACHINE_HOME", pc.dir)
	clone := filepath.Join(t.TempDir(), "project")
	gitIn(t, filepath.Dir(clone), "clone", "-q", origin, clone)
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(clone, name), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("pc.txt", "committed on the pc\n")
	gitIn(t, clone, "add", "pc.txt")
	gitIn(t, clone, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-qm", "pc")
	big := strings.Repeat("a line that makes the answer longer than a stream header\n", 4000)
	write("draft.txt", big)

	if _, err := Add(pc.dir, AddOptions{Path: clone, Name: "project"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("a taken name the user gave: %v", err)
	}
	onPC, err := Add(pc.dir, AddOptions{Path: clone})
	if err != nil {
		t.Fatal(err)
	}
	if onPC.Name != "project-pc" || len(onPC.Siblings) != 1 || onPC.Siblings[0] != "project" {
		t.Fatalf("added: %+v", onPC)
	}
	if _, err = Add(laptop.dir, AddOptions{Path: onLaptop.Path}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("adding the laptop's folder again: %v", err)
	}

	siblings := admin(t, cpHome, controlplane.AdminRequest{Command: "siblings"}).Siblings
	if got := siblings[onLaptop.Workspace]; len(got) != 1 || got[0].Name != "project-pc" || got[0].Machine != "pc" ||
		got[0].Changed != 1 || got[0].Ahead != 1 || got[0].Behind != 0 {
		t.Fatalf("the laptop sees %+v", got)
	}
	if got := siblings[onPC.Workspace]; len(got) != 1 || got[0].Name != "project" || got[0].Changed != 0 || got[0].Ahead != 0 || got[0].Behind != 1 {
		t.Fatalf("the pc sees %+v", got)
	}

	// Over the laptop's link, as its window asks.
	answer, err := clientAdmin(laptop.dir, "laptop", controlplane.AdminRequest{Command: "sibling-changes", Target: "project", Name: "pc"})
	if err != nil || answer.Changes == nil || answer.Changes.At == 0 {
		t.Fatalf("changes: %+v %v", answer.Changes, err)
	}
	merged, err := checkpoint.Merge(onLaptop.Path, answer.Changes.Base, answer.Changes.Patch)
	if err != nil || merged.Stat.Files != 2 || len(merged.Conflicts) != 0 {
		t.Fatalf("merge: %+v %v", merged, err)
	}
	if readText(t, filepath.Join(onLaptop.Path, "pc.txt")) != "committed on the pc\n" || readText(t, filepath.Join(onLaptop.Path, "draft.txt")) != big {
		t.Fatal("the laptop lacks the pc's changes")
	}
}
