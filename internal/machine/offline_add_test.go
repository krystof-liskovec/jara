package machine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
)

// A folder added while the control plane is away runs on the laptop, and
// reaches the control plane, conversation and files, at the next link.
func TestALaptopAddsAFolderWhileOffline(t *testing.T) {
	cpHome, _ := setup(t)
	laptop := startMachine(t, cpHome, "client", "laptop", "JARA_FAKE_ROLLOUTS=1")
	t.Setenv("JARA_MACHINE_HOME", laptop.dir)
	executable = func() (string, error) { return jaraBinary, nil }
	t.Cleanup(func() { executable = os.Executable })
	setOnline(t, laptop, false)

	folder := filepath.Join(t.TempDir(), "notes")
	if err := os.MkdirAll(folder, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "idea.txt"), []byte("an idea\n"), 0644); err != nil {
		t.Fatal(err)
	}
	added, err := Add(laptop.dir, AddOptions{Path: folder})
	if err != nil || !added.Offline || added.Name != "notes" {
		t.Fatalf("added offline: %+v %v", added, err)
	}
	if _, err := os.Stat(filepath.Join(folder, ".git")); err == nil {
		t.Fatal("the plain folder got a .git")
	}
	conn, err := OpenWindow(laptop.dir, "notes", "")
	if err != nil {
		t.Fatal(err)
	}
	thread := startThread(t, conn)
	windowTurn(t, conn, thread, "offline idea", false)
	conn.Close()
	if err := os.WriteFile(filepath.Join(folder, "draft.txt"), []byte("drafted offline\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Meanwhile the name was taken on the control plane.
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "notes", Origin: originRepo(t)})

	setOnline(t, laptop, true)
	waitFor(t, "the workspace reaches the control plane", func() bool {
		for _, w := range admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces {
			if w.ID == added.Workspace && w.Name == "notes-2" && w.Machine == "laptop" && w.Lease != nil && w.Lease.CheckpointSeq > 0 {
				return true
			}
		}
		return false
	})
	waitFor(t, "the offline turn reaches the control plane", func() bool {
		list := admin(t, cpHome, controlplane.AdminRequest{Command: "conversations", Target: "notes-2"}).Conversations
		return len(list) == 1 && list[0].ID == thread && len(events(t, cpHome, thread)) == 4
	})
	mirror := filepath.Join(cpHome, "mirrors", added.Workspace+".git")
	waitFor(t, "the folder's files reach a checkpoint", func() bool {
		refs, _ := exec.Command("git", "-C", mirror, "for-each-ref", "--sort=-committerdate", "--format=%(refname)", "refs/jara/").Output()
		list := strings.Fields(string(refs))
		return len(list) > 0 && exec.Command("git", "-C", mirror, "cat-file", "-e", list[0]+":draft.txt").Run() == nil
	})
	if f, ok := Folder(laptop.dir, added.Workspace); !ok || f.Name != "notes-2" {
		t.Fatalf("the laptop's folder record: %+v", f)
	}
	var told strings.Builder
	if tellNotices(laptop.dir, &told); !strings.Contains(told.String(), "is called notes-2") {
		t.Fatalf("the laptop's notice: %q", told.String())
	}

	// It continues on a worker like any other workspace.
	startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	waitFor(t, "the workspace stops", func() bool {
		_, err := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "stop", Target: "notes-2"})
		return err == nil
	})
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "notes-2", On: "build-1", Prompt: "on the worker"}); a.Reply != "codex: on the worker (turn 2)" {
		t.Fatalf("on build-1: %q", a.Reply)
	}
}
