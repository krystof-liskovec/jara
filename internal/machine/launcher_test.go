package machine

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/wire"
)

func TestTheLauncherStartsMovesStopsAndDeletesWorkspaces(t *testing.T) {
	launcherScenario(t, func(cpHome string) controlplane.LauncherBackend { return controlplane.HostBackend(cpHome) })
}

// A client's launcher does the same through its link.
func TestAClientsLauncherWorksThroughItsLink(t *testing.T) {
	var client *worker
	launcherScenario(t, func(cpHome string) controlplane.LauncherBackend {
		client = startMachine(t, cpHome, "client", "laptop")
		return clientBackend(client.dir, "laptop")
	})
	if _, err := clientAdmin(client.dir, "laptop", controlplane.AdminRequest{Command: "invite", Role: "client", Name: "x"}); err == nil {
		t.Fatal("a client's launcher made an invite")
	}
	a, err := clientAdmin(client.dir, "laptop", controlplane.AdminRequest{Command: "machines"})
	if err != nil || len(a.Machines) < 3 {
		t.Fatalf("machines through the link: %v %+v", err, a.Machines)
	}
}

func launcherScenario(t *testing.T, backendFor func(cpHome string) controlplane.LauncherBackend) {
	t.Helper()
	cpHome, _ := setup(t)
	startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	startWorker(t, cpHome, "build-2", "JARA_FAKE_ROLLOUTS=1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})

	type window struct {
		conversation string
		isNew        bool
	}
	windows := make(chan window, 4)
	old := controlplane.RunWindow
	t.Cleanup(func() { controlplane.RunWindow = old })
	controlplane.RunWindow = func(conn net.Conn, _ func() (net.Conn, error), conversation string, isNew bool) error {
		defer conn.Close()
		if _, err := wire.ReadLine(conn); err != nil { // the session's ready line
			return err
		}
		windows <- window{conversation, isNew}
		return nil
	}
	backend := backendFor(cpHome)
	backend.RunWindow = controlplane.RunWindow
	do := func(a controlplane.LauncherAction) string {
		t.Helper()
		notice, err := a.Do(backend)
		if err != nil {
			t.Fatalf("%+v: %v", a, err)
		}
		return notice
	}
	where := func() (string, int64) {
		ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces
		if len(ws) == 0 {
			return "deleted", 0
		}
		if ws[0].Lease == nil || !ws[0].Lease.Active() {
			return "", 0
		}
		return ws[0].Machine, ws[0].Lease.Epoch
	}

	do(controlplane.LauncherAction{Kind: "new", Workspace: "demo", On: "build-2"})
	if w := <-windows; !w.isNew {
		t.Fatalf("a new conversation opened %+v", w)
	}
	if m, epoch := where(); m != "build-2" || epoch != 1 {
		t.Fatalf("started on %s at %d", m, epoch)
	}

	do(controlplane.LauncherAction{Kind: "open", Workspace: "demo", Conversation: "th-1"})
	if w := <-windows; w.isNew || w.conversation != "th-1" {
		t.Fatalf("opening a conversation showed %+v", w)
	}

	do(controlplane.LauncherAction{Kind: "move", Workspace: "demo", On: "build-1"})
	<-windows
	if m, epoch := where(); m != "build-1" || epoch != 2 {
		t.Fatalf("moved to %s at %d", m, epoch)
	}

	if _, err := (controlplane.LauncherAction{Kind: "delete", Workspace: "demo"}).Do(backend); err == nil {
		t.Fatal("deleted a running workspace")
	}
	do(controlplane.LauncherAction{Kind: "stop", Workspace: "demo"})
	if m, _ := where(); m != "" {
		t.Fatalf("still runs on %s", m)
	}
	do(controlplane.LauncherAction{Kind: "delete", Workspace: "demo"})
	if m, _ := where(); m != "deleted" {
		t.Fatalf("after delete: %s", m)
	}
}

// jara starts a conversation in a Git checkout, and opens the launcher
// elsewhere.
func TestJaraKnowsAProjectFolder(t *testing.T) {
	dir, repo, plain := t.TempDir(), t.TempDir(), t.TempDir()
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{repo: true, sub: true, plain: false, "": false} {
		if got := inProject(dir, path); got != want {
			t.Errorf("%q: %v, want %v", path, got, want)
		}
	}
}
