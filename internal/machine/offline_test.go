package machine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/cpstore"
)

// setOnline cuts or restores m's link to the control plane.
func setOnline(t *testing.T, m *worker, online bool) {
	t.Helper()
	c, err := Load(m.dir)
	if err != nil {
		t.Fatal(err)
	}
	down := filepath.Join(m.cpHome, "down-"+c.MachineID)
	if online {
		_ = os.Remove(down)
		waitFor(t, m.name+" links again", func() bool { return linked(t, m.cpHome, m.name) })
		return
	}
	_ = os.WriteFile(down, nil, 0600)
	_ = exec.Command("pkill", "-f", "_link --home "+m.cpHome+" --machine "+c.MachineID).Run()
	waitFor(t, m.name+" is offline", func() bool { return !linked(t, m.cpHome, m.name) })
}

// laptopWithFolder runs a client with a checkout added as workspace project.
func laptopWithFolder(t *testing.T, cpHome string) (*worker, Added) {
	t.Helper()
	laptop := startMachine(t, cpHome, "client", "laptop", "JARA_FAKE_ROLLOUTS=1")
	t.Setenv("JARA_MACHINE_HOME", laptop.dir)
	executable = func() (string, error) { return jaraBinary, nil }
	t.Cleanup(func() { executable = os.Executable })
	checkout := filepath.Join(t.TempDir(), "project")
	gitIn(t, filepath.Dir(checkout), "clone", "-q", originRepo(t), checkout)
	added, err := Add(laptop.dir, AddOptions{Path: checkout})
	if err != nil {
		t.Fatal(err)
	}
	return laptop, added
}

func conversations(t *testing.T, cpHome string) []cpstore.Conversation {
	return admin(t, cpHome, controlplane.AdminRequest{Command: "conversations"}).Conversations
}

func events(t *testing.T, cpHome, conversation string) []cpstore.Event {
	return admin(t, cpHome, controlplane.AdminRequest{Command: "events", Target: conversation}).Events
}

func TestALaptopWorksOfflineAndContinues(t *testing.T) {
	cpHome, _ := setup(t)
	laptop, added := laptopWithFolder(t, cpHome)
	admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "project", On: "laptop", Prompt: "first"})
	waitFor(t, "the first turn is stored", func() bool {
		list := conversations(t, cpHome)
		return len(list) == 1 && len(events(t, cpHome, list[0].ID)) == 4
	})
	conversation := conversations(t, cpHome)[0].ID
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})

	setOnline(t, laptop, false)
	readyOn(t, laptop.dir, "project", "") // starts it offline
	localTurn(t, laptop, added.Workspace, conversation, "on the plane")
	if err := os.WriteFile(filepath.Join(added.Path, "offline.txt"), []byte("written offline\n"), 0644); err != nil {
		t.Fatal(err)
	}

	setOnline(t, laptop, true)
	waitFor(t, "the offline turn reaches the control plane", func() bool {
		return len(events(t, cpHome, conversation)) == 8
	})
	if list := conversations(t, cpHome); len(list) != 1 {
		t.Fatalf("a continued session forked: %+v", list)
	}
	ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
	if ws.Machine != "laptop" || ws.Lease.State != "running" || ws.Lease.Epoch != 2 {
		t.Fatalf("after relinking: %+v", ws.Lease)
	}
	mirror := filepath.Join(cpHome, "mirrors", added.Workspace+".git")
	waitFor(t, "the offline file reaches a checkpoint", func() bool {
		latest := gitIn(t, mirror, "for-each-ref", "--sort=-committerdate", "--count=1", "--format=%(refname)", "refs/jara/")
		out, err := exec.Command("git", "-C", mirror, "show", latest+":offline.txt").CombinedOutput()
		return err == nil && strings.TrimSpace(string(out)) == "written offline"
	})
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
}

func TestOfflineWorkOnAWorkspaceThatMovedIsAFork(t *testing.T) {
	cpHome, _ := setup(t)
	startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	laptop, added := laptopWithFolder(t, cpHome)
	admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "project", On: "laptop", Prompt: "first"})
	waitFor(t, "the first turn is stored", func() bool {
		list := conversations(t, cpHome)
		return len(list) == 1 && len(events(t, cpHome, list[0].ID)) == 4
	})
	conversation := conversations(t, cpHome)[0].ID
	waitFor(t, "the laptop's agent session reaches the control plane", func() bool {
		files, _ := filepath.Glob(filepath.Join(cpHome, "native", conversation, "codex-*.jsonl"))
		return len(files) > 0
	})

	// Offline, the laptop goes on; meanwhile the phone continues on a worker.
	setOnline(t, laptop, false)
	localTurn(t, laptop, added.Workspace, conversation, "on the plane")
	reply := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "project", Prompt: "from the phone"}).Reply
	if !strings.Contains(reply, "(turn 2)") {
		t.Fatalf("the worker's turn: %q", reply)
	}

	setOnline(t, laptop, true)
	var fork cpstore.Conversation
	waitFor(t, "the laptop's offline turn arrives as a fork", func() bool {
		for _, c := range conversations(t, cpHome) {
			if c.ForkedFrom == conversation {
				fork = c
				return len(events(t, cpHome, c.ID)) == 4
			}
		}
		return false
	})
	if fork.ForkSeq != 4 {
		t.Fatalf("fork: %+v", fork)
	}
	for _, e := range events(t, cpHome, conversation) {
		if strings.Contains(string(e.Data), "on the plane") {
			t.Fatal("the offline turn went into the control plane's line")
		}
	}
	forked := events(t, cpHome, fork.ID)
	if !strings.Contains(string(forked[0].Data), "on the plane") || forked[0].Seq != 5 {
		t.Fatalf("fork events: %+v", forked[0])
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
}
