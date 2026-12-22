package machine

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
)

// The laptop flow: a workspace runs in the laptop's own folder; the laptop
// goes away mid-turn and a worker finishes the turn; when the laptop is
// back the workspace returns to its folder, with the worker's work, and
// work only the laptop had is kept on a branch.
func TestAWorkspaceReturnsHomeAfterFailover(t *testing.T) {
	cpHome, _ := setup(t)
	build := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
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
	status := func() controlplane.WorkspaceStatus {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "project", On: "laptop"})
	if ws := status(); ws.Machine != "laptop" || ws.HomeClient == "" {
		t.Fatalf("not running on the laptop: %+v", ws)
	}

	// The laptop goes away in the middle of a turn.
	go func() {
		_, _ = controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "project", Prompt: "[slow] a long job"})
	}()
	waitFor(t, "the turn runs on the laptop", func() bool { return status().Session == "busy" })
	// Its agent's session is on the control plane, for the worker to continue.
	waitFor(t, "the turn's start is uploaded", func() bool {
		sent, _ := os.ReadFile(filepath.Join(laptop.dir, "native", added.Workspace+".json"))
		var state struct{ Files map[string]any }
		return json.Unmarshal(sent, &state) == nil && len(state.Files) > 0
	})
	laptop.kill()
	killSessionDaemons(laptop.data)
	waitFor(t, "a worker continues the turn", func() bool {
		ws := status()
		return ws.Machine == "build-1" && ws.Lease.State == "running"
	})
	waitFor(t, "the turn finishes on the worker", func() bool {
		_, events := transcript(t, cpHome)
		for _, e := range events {
			if e.Kind == "turn.completed" && e.Epoch == status().Lease.Epoch {
				return true
			}
		}
		return false
	})
	// Work done on the worker, and work only the laptop has.
	if err = os.WriteFile(filepath.Join(build.data, "workspaces", added.Workspace, "from-worker.txt"), []byte("worker\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// A commit on the workspace's branch, which is then not checked out.
	main := gitIn(t, checkout, "branch", "--show-current")
	gitIn(t, checkout, "branch", "side")
	gitIn(t, checkout, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "only here")
	commit := gitIn(t, checkout, "rev-parse", "HEAD")
	gitIn(t, checkout, "checkout", "-q", "side")
	if err = os.WriteFile(filepath.Join(checkout, "laptop-only.txt"), []byte("laptop\n"), 0644); err != nil {
		t.Fatal(err)
	}

	laptop.run()
	waitFor(t, "the workspace returns home", func() bool {
		ws := status()
		return ws.Machine == "laptop" && ws.Lease.State == "running"
	})
	if got := readText(t, filepath.Join(checkout, "from-worker.txt")); got != "worker\n" {
		t.Fatalf("the worker's work is not in the folder: %q", got)
	}
	if _, err = os.Stat(filepath.Join(checkout, "laptop-only.txt")); err == nil {
		t.Fatal("the laptop's own work was not set aside")
	}
	if got := gitIn(t, checkout, "branch", "--show-current"); got != main {
		t.Fatalf("on branch %q, not %q", got, main)
	}
	kept := gitIn(t, checkout, "branch", "--list", "jara/aside-*", "--contains", commit, "--format=%(refname:short)")
	if kept == "" || strings.Contains(kept, "\n") {
		t.Fatalf("the commit on %s is kept on %q", main, kept)
	}
	branches := strings.Fields(gitIn(t, checkout, "branch", "--list", "jara/aside-*", "--format=%(refname:short)"))
	if len(branches) != 2 {
		t.Fatalf("aside branches: %q", branches)
	}
	files := branches[0]
	if files == kept {
		files = branches[1]
	}
	if got := gitIn(t, checkout, "show", files+":laptop-only.txt"); got != "laptop" {
		t.Fatalf("the set-aside branch has %q", got)
	}
	if ws := status(); ws.HomeClient == "" {
		t.Fatal("the laptop is no longer home")
	}
	// The laptop's agent continues the same conversation.
	reply := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "project", Prompt: "back home"}).Reply
	if !strings.Contains(reply, "codex: back home (turn 3)") {
		t.Fatalf("the conversation did not continue at home: %q", reply)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
}

// openLine opens a window as jara open does, and returns its first
// line: the session's jara/ready, or a jara/error.
func openLine(t *testing.T, dir, workspace, on string) string {
	t.Helper()
	conn, err := OpenWindow(dir, workspace, on)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	line, _ := bufio.NewReader(conn).ReadString('\n')
	return line
}

func readyOn(t *testing.T, dir, workspace, on string) {
	t.Helper()
	if line := openLine(t, dir, workspace, on); !strings.Contains(line, "jara/ready") {
		t.Fatalf("open %s on %q: %q", workspace, on, line)
	}
}

func TestAClientOpensItsFolderHereOrMovesItToAWorker(t *testing.T) {
	cpHome, _ := setup(t)
	startWorker(t, cpHome, "build-1")
	laptop := startMachine(t, cpHome, "client", "laptop")
	t.Setenv("JARA_MACHINE_HOME", laptop.dir)
	executable = func() (string, error) { return jaraBinary, nil }
	t.Cleanup(func() { executable = os.Executable })
	checkout := filepath.Join(t.TempDir(), "project")
	gitIn(t, filepath.Dir(checkout), "clone", "-q", originRepo(t), checkout)
	if _, err := Add(laptop.dir, AddOptions{Path: checkout}); err != nil {
		t.Fatal(err)
	}
	status := func() controlplane.WorkspaceStatus {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
	}

	readyOn(t, laptop.dir, "project", "")
	if ws := status(); ws.Machine != "laptop" || ws.HomeClient == "" {
		t.Fatalf("opened from the laptop: %+v", ws)
	}
	if line := openLine(t, laptop.dir, "project", "build-1"); !strings.Contains(line, "runs on laptop; stop it first") {
		t.Fatalf("moving a running workspace: %q", line)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})

	readyOn(t, laptop.dir, "project", "build-1")
	if ws := status(); ws.Machine != "build-1" || ws.HomeClient != "" {
		t.Fatalf("moved to build-1: %+v", ws)
	}
	readyOn(t, laptop.dir, "project", "") // attaches where it runs
	if ws := status(); ws.Machine != "build-1" || ws.Lease.Epoch != 3 {
		t.Fatalf("a window from the laptop moved it: %+v", ws)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
	readyOn(t, laptop.dir, "project", "")
	if ws := status(); ws.Machine != "laptop" || ws.HomeClient == "" {
		t.Fatalf("opened from the laptop again: %+v", ws)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
}
