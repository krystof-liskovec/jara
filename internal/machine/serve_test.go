package machine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/wire"
)

// A client its owner lets serve as a worker runs any workspace picked for
// it, starts new ones in its Git checkouts, and gives the owner its ports;
// before that, it does none of it.
func TestAClientServesAsAWorkerWhenItsOwnerSaysSo(t *testing.T) {
	cpHome, _ := setup(t)
	pc := startMachine(t, cpHome, "client", "pc", "JARA_FAKE_ROLLOUTS=1")
	t.Setenv("JARA_MACHINE_HOME", pc.dir)
	executable = func() (string, error) { return jaraBinary, nil }
	t.Cleanup(func() { executable = os.Executable })
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	checkout := filepath.Join(pc.home, "code", "proj")
	if err := os.MkdirAll(filepath.Dir(checkout), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, filepath.Dir(checkout), "clone", "-q", originRepo(t), checkout)
	port := echoServer(t)

	refused := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "serve") {
			t.Fatalf("%s before the PC serves: %v", what, err)
		}
	}
	_, err := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "pc"})
	refused("a workspace on the PC", err)
	_, err = controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "folders", Target: "pc"})
	refused("the PC's folders", err)
	_, err = controlplane.DialAccess(cpHome, wire.ForwardHeader{Type: wire.StreamForward, Worker: "pc", Port: port})
	refused("a forward to the PC", err)

	if err = serveCommand(pc.dir, []string{"on"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the control plane learns the PC serves", func() bool { return machineNamed(t, cpHome, "pc").Serves })

	// Any workspace, picked: like on a worker, and the PC is not its home.
	a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "pc", Prompt: "on the pc"})
	if a.Reply != "codex: on the pc (turn 1)" || a.Workspaces[0].Machine != "pc" || a.Workspaces[0].HomeClient != "" {
		t.Fatalf("demo on the PC: %q %+v", a.Reply, a.Workspaces[0].Workspace)
	}
	if _, err := os.Stat(filepath.Join(pc.data, "workspaces", a.Workspaces[0].ID, ".git")); err != nil {
		t.Fatalf("demo's checkout on the PC: %v", err)
	}

	// A new workspace from one of its checkouts, and nothing else.
	folders := admin(t, cpHome, controlplane.AdminRequest{Command: "folders", Target: "pc"}).Folders
	if len(folders) != 1 || folders[0].Path != checkout || folders[0].Workspace != "" {
		t.Fatalf("the PC offers %+v", folders)
	}
	if _, err = controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "folder-add", Target: "pc", Path: pc.home}); err == nil {
		t.Fatal("a folder the PC does not offer was added")
	}
	added := admin(t, cpHome, controlplane.AdminRequest{Command: "folder-add", Target: "pc", Path: checkout}).Workspaces[0]
	if added.Name != "proj" || added.Machine != "pc" || added.HomeClient == "" {
		t.Fatalf("the folder's workspace: %+v", added.Workspace)
	}
	if again := admin(t, cpHome, controlplane.AdminRequest{Command: "folders", Target: "pc"}).Folders; again[0].Workspace != "proj" {
		t.Fatalf("the PC offers, after: %+v", again)
	}

	// The owner reaches its ports.
	conn, err := controlplane.DialAccess(cpHome, wire.ForwardHeader{Type: wire.StreamForward, Worker: "pc", Port: port})
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, conn, "to the pc")
	conn.Close()

	// Off again: what runs keeps running; nothing new is taken.
	if err = serveCommand(pc.dir, []string{"off"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the control plane learns the PC no longer serves", func() bool { return !machineNamed(t, cpHome, "pc").Serves })
	_, err = controlplane.DialAccess(cpHome, wire.ForwardHeader{Type: wire.StreamForward, Worker: "pc", Port: port})
	refused("a forward after serving ends", err)
	if a = admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "still here"}); a.Reply != "codex: still here (turn 2)" {
		t.Fatalf("demo after serving ends: %q", a.Reply)
	}
}
