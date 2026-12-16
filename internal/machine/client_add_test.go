package machine

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
)

// linkClient joins dir as a client and keeps its link in this process, as
// its Jara daemon does; git's transport runs the jara binary against it.
func linkClient(t *testing.T, cpHome, dir, name string) {
	t.Helper()
	if _, err := Join(context.Background(), dir, inviteCode(t, cpHome, "client", name), "", false); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARA_MACHINE_HOME", dir)
	executable = func() (string, error) { return jaraBinary, nil }
	t.Cleanup(func() { executable = os.Executable })
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go func() { _ = Run(ctx, dir, log.New(io.Discard, "", 0)) }()
	waitFor(t, "the client is linked", func() bool { return linked(t, cpHome, name) })
}

func TestAClientAddsItsFoldersAsWorkspaces(t *testing.T) {
	cpHome, dir := setup(t)
	worker := startWorker(t, cpHome, "build-1")
	linkClient(t, cpHome, dir, "laptop")

	// A checkout with work that exists only on the laptop.
	origin := originRepo(t)
	checkout := filepath.Join(t.TempDir(), "My Project")
	gitIn(t, filepath.Dir(checkout), "clone", "-q", origin, checkout)
	if err := os.WriteFile(filepath.Join(checkout, "done.txt"), []byte("committed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, checkout, "add", "done.txt")
	gitIn(t, checkout, "commit", "-qm", "local commit")
	for name, text := range map[string]string{"staged.txt": "staged\n", "wip.txt": "edited\n"} {
		if err := os.WriteFile(filepath.Join(checkout, name), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, checkout, "add", "staged.txt")
	statusBefore, refsBefore := gitIn(t, checkout, "status", "--porcelain"), gitIn(t, checkout, "for-each-ref")

	added, err := Add(dir, AddOptions{Path: checkout})
	if err != nil {
		t.Fatal(err)
	}
	if added.Name != "my-project" || added.GitDir != "" {
		t.Fatalf("added: %+v", added)
	}
	if gitIn(t, checkout, "status", "--porcelain") != statusBefore || gitIn(t, checkout, "for-each-ref") != refsBefore {
		t.Fatal("adding changed the checkout")
	}
	if _, err = Add(dir, AddOptions{Path: checkout}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("adding it twice: %v", err)
	}

	a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "my-project", Prompt: "hello"})
	if a.Reply != "codex: hello" || a.Workspaces[0].Machine != "build-1" {
		t.Fatalf("open: %q on %q", a.Reply, a.Workspaces[0].Machine)
	}
	root := filepath.Join(worker.data, "workspaces", added.Workspace)
	for name, want := range map[string]string{"done.txt": "committed\n", "staged.txt": "staged\n", "wip.txt": "edited\n"} {
		if got := readText(t, filepath.Join(root, name)); got != want {
			t.Errorf("%s on the worker = %q", name, got)
		}
	}
	if subject := gitIn(t, root, "log", "-1", "--format=%s"); subject != "local commit" {
		t.Fatalf("the worker's HEAD is %q", subject)
	}
	if staged := gitIn(t, root, "diff", "--cached", "--name-only"); staged != "staged.txt" {
		t.Fatalf("staged on the worker: %q", staged)
	}
	if remote := gitIn(t, root, "remote", "get-url", "origin"); remote != origin {
		t.Fatalf("the worker's origin is %q", remote)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "my-project"})

	// A plain folder: Jara keeps its Git directory elsewhere.
	folder := t.TempDir()
	for name, text := range map[string]string{"notes.md": "# notes\n", ".gitignore": "cache/\n", "cache/big.bin": "skip\n"} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(folder, name)), 0755)
		if err = os.WriteFile(filepath.Join(folder, name), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if added, err = Add(dir, AddOptions{Path: folder, Name: "notes"}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(folder, ".git")); !os.IsNotExist(err) || added.GitDir == "" {
		t.Fatalf("the folder: %v %+v", err, added)
	}
	if a = admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "notes", Prompt: "read them"}); a.Reply != "codex: read them" {
		t.Fatalf("open notes: %q", a.Reply)
	}
	root = filepath.Join(worker.data, "workspaces", added.Workspace)
	if readText(t, filepath.Join(root, "notes.md")) != "# notes\n" || readText(t, filepath.Join(root, "cache/big.bin")) != "<missing>" {
		t.Fatal("the folder did not arrive as it is")
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "notes"})
}
