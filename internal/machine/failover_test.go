package machine

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
)

func TestABusyWorkspaceMovesWhenItsWorkerDies(t *testing.T) {
	cpHome, _ := setup(t)
	one := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	two := startWorker(t, cpHome, "build-2", "JARA_FAKE_ROLLOUTS=1")
	t.Cleanup(func() {
		if t.Failed() {
			dumpEvents(t, cpHome)
			t.Logf("build-2 agent: %s", readText(t, filepath.Join(two.home, "fake.log")))
			logs, _ := filepath.Glob(filepath.Join(two.data, "chat", "*"))
			for _, l := range logs {
				t.Logf("%s: %.2000s", l, readText(t, l))
			}
		}
	})
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "build-1"})

	go func() { // the window dies with the worker
		_, _ = controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "[slow] a long job"})
	}()
	waitFor(t, "the turn runs on build-1", func() bool {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Session == "busy"
	})
	time.Sleep(2 * time.Second) // the turn-start checkpoint
	died := time.Now()
	one.kill()
	killSessionDaemons(one.data) // the whole machine is gone

	waitFor(t, "the workspace moves to build-2", func() bool {
		ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
		return ws.Machine == "build-2" && ws.Lease.Epoch == 2 && ws.Lease.State == "running"
	})
	if moved := time.Since(died); moved > 40*time.Second {
		t.Fatalf("the move took %s", moved)
	}
	waitFor(t, "the interrupted turn continues on build-2", func() bool {
		_, events := transcript(t, cpHome)
		for _, e := range events {
			if e.Epoch == 2 && strings.Contains(string(e.Data), "codex: [Jara: the machine running this session went away") &&
				strings.Contains(string(e.Data), "(turn 2)") {
				return true
			}
		}
		return false
	})
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
}

func dumpEvents(t *testing.T, cpHome string) {
	_, events := transcript(t, cpHome)
	for _, e := range events {
		t.Logf("event %d epoch %d %s %.300s", e.Seq, e.Epoch, e.Kind, e.Data)
	}
}

func TestAWorkerShuttingDownHandsItsTurnOver(t *testing.T) {
	offlineAfter = time.Minute // only the drain can move it in time
	t.Cleanup(func() { offlineAfter = 3 * time.Second })
	cpHome, _ := setup(t)
	one := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	two := startWorker(t, cpHome, "build-2", "JARA_FAKE_ROLLOUTS=1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	id := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "build-1"}).Workspaces[0].ID
	go func() {
		_, _ = controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "[slow] a long job"})
	}()
	waitFor(t, "the turn runs on build-1", func() bool {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Session == "busy"
	})
	// The turn's work so far, which only the shutdown's checkpoint records.
	writeText(t, filepath.Join(one.data, "workspaces", id, "half-done.txt"), "half\n")
	if err := one.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	stopped := time.Now()
	waitFor(t, "the workspace moves to build-2", func() bool {
		ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
		return ws.Machine == "build-2" && ws.Lease.Epoch == 2 && ws.Lease.State == "running"
	})
	if moved := time.Since(stopped); moved > 15*time.Second {
		t.Fatalf("the hand-over took %s", moved)
	}
	if err := one.cmd.Wait(); err != nil {
		t.Fatalf("build-1 did not exit cleanly: %v", err)
	}
	one.cmd = nil
	if one.daemons() != 0 {
		t.Fatal("build-1 left its session running")
	}
	if got := readText(t, filepath.Join(two.data, "workspaces", id, "half-done.txt")); got != "half\n" {
		t.Fatalf("the turn's work did not move: %q", got)
	}
	waitFor(t, "the turn continues on build-2", func() bool {
		_, events := transcript(t, cpHome)
		for _, e := range events {
			if e.Epoch == 2 && strings.Contains(string(e.Data), "codex: [Jara: the machine running this session went away") &&
				strings.Contains(string(e.Data), "(turn 2)") {
				return true
			}
		}
		return false
	})
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
}
