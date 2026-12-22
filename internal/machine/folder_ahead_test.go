package machine

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
)

// The user commits, pulls or edits in a folder while no session runs there.
// Opened again, it stays as it is: the last checkpoint is its own.
func TestAFolderWorkedOnOutsideJaraIsLeftAlone(t *testing.T) {
	cpHome, _ := setup(t)
	_, added := laptopWithFolder(t, cpHome)
	open := func(prompt string) {
		admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "project", On: "laptop"})
		admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "project", Prompt: prompt})
	}
	stop := func() { admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"}) }
	file := func(name string) string { return filepath.Join(added.Path, name) }
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(file(name), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("draft.txt", "draft\n") // uncommitted in the checkpoint
	open("one")
	stop()

	write("draft.txt", "finished\n")
	gitIn(t, added.Path, "add", "draft.txt")
	gitIn(t, added.Path, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "-m", "outside")
	head := gitIn(t, added.Path, "rev-parse", "HEAD")
	write("edit.txt", "not committed\n")
	open("two")
	unchanged := func(when string) {
		t.Helper()
		if got := gitIn(t, added.Path, "rev-parse", "HEAD"); got != head {
			t.Fatalf("%s: HEAD moved from %s to %s", when, head, got)
		}
		if got := readText(t, file("draft.txt")) + readText(t, file("edit.txt")); got != "finished\nnot committed\n" {
			t.Fatalf("%s: files %q", when, got)
		}
		if got := gitIn(t, added.Path, "branch", "--list", "jara/aside-*"); got != "" {
			t.Fatalf("%s: set aside on %s", when, got)
		}
	}
	unchanged("opened again")
	stop()

	// The next checkpoint has that work: a worker continues from it.
	build := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "project", On: "build-1", Prompt: "three"})
	there := filepath.Join(build.data, "workspaces", added.Workspace)
	if got := gitIn(t, there, "rev-parse", "HEAD") + readText(t, filepath.Join(there, "edit.txt")); got != head+"not committed\n" {
		t.Fatalf("the worker has %q", got)
	}

	// The worker commits it all, the folder is ahead of that: it stays too.
	gitIn(t, there, "add", "-A")
	gitIn(t, there, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "-m", "on the worker")
	stop()
	gitIn(t, added.Path, "reset", "-q", "--hard")
	_ = os.Remove(file("edit.txt"))
	gitIn(t, added.Path, "pull", "-q", there, "HEAD")
	gitIn(t, added.Path, "-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "ahead")
	head = gitIn(t, added.Path, "rev-parse", "HEAD")
	open("four")
	unchanged("opened ahead of the worker")
	stop()
}

// Work that does differ is still set aside, and the session's windows say
// where.
func TestWindowsAreToldOfWorkSetAside(t *testing.T) {
	cpHome, _ := setup(t)
	laptop, added := laptopWithFolder(t, cpHome)
	build := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	open := func(on string) {
		admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "project", On: on})
	}
	stop := func() { admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"}) }
	open("laptop")
	stop()
	open("build-1")
	if err := os.WriteFile(filepath.Join(build.data, "workspaces", added.Workspace, "theirs.txt"), []byte("theirs\n"), 0644); err != nil {
		t.Fatal(err)
	}
	stop()
	if err := os.WriteFile(filepath.Join(added.Path, "ours.txt"), []byte("ours\n"), 0644); err != nil {
		t.Fatal(err)
	}
	open("laptop")
	branch := strings.TrimSpace(gitIn(t, added.Path, "branch", "--list", "jara/aside-*", "--format=%(refname:short)"))
	if branch == "" || gitIn(t, added.Path, "show", branch+":ours.txt") != "ours" {
		t.Fatalf("set aside on %q", branch)
	}
	waitFor(t, "the window is told", func() bool { return strings.Contains(windowNotices(t, laptop, added.Workspace), branch) })
	stop()
}

// windowNotices is what a window attaching to workspace's session on w is
// told.
func windowNotices(t *testing.T, w *worker, workspace string) string {
	t.Helper()
	conn, err := net.Dial("unix", filepath.Join(w.data, "chat", workspace+".sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
	var out strings.Builder
	lines := bufio.NewScanner(conn)
	for lines.Scan() {
		if strings.Contains(lines.Text(), `"jara/notice"`) {
			out.WriteString(lines.Text() + "\n")
		}
	}
	return out.String()
}
