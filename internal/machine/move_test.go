package machine

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return "<missing>"
	}
	return string(data)
}

func TestAWorkspaceContinuesOnAnotherWorker(t *testing.T) {
	cpHome, _ := setup(t)
	one := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	two := startWorker(t, cpHome, "build-2", "JARA_FAKE_ROLLOUTS=1")
	origin := originRepo(t)
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: origin})

	a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "build-1", Prompt: "first"})
	if a.Reply != "codex: first (turn 1)" {
		t.Fatalf("first reply = %q", a.Reply)
	}
	id := a.Workspaces[0].ID
	root1, root2 := filepath.Join(one.data, "workspaces", id), filepath.Join(two.data, "workspaces", id)
	mirror := filepath.Join(cpHome, "mirrors", id+".git")
	waitFor(t, "a checkpoint after the turn", func() bool {
		out, _ := exec.Command("git", "-C", mirror, "for-each-ref", "refs/jara/"+id+"/checkpoints/").Output()
		return len(out) > 0
	})

	// The agent's work on build-1: an unpublished commit and edits.
	if err := os.WriteFile(filepath.Join(root1, "notes.txt"), []byte("committed here\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root1, "add", "notes.txt")
	gitIn(t, root1, "commit", "-qm", "unpublished work")
	if err := os.WriteFile(filepath.Join(root1, "wip.txt"), []byte("not committed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})

	a = admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "build-2", Prompt: "second"})
	if a.Reply != "codex: second (turn 2)" {
		t.Fatalf("on build-2 the conversation did not continue natively: %q\n%s", a.Reply, readText(t, filepath.Join(two.home, "fake.log")))
	}
	if got := readText(t, filepath.Join(root2, "wip.txt")); got != "not committed\n" {
		t.Fatalf("wip.txt on build-2 = %q", got)
	}
	if subject := gitIn(t, root2, "log", "-1", "--format=%s"); subject != "unpublished work" {
		t.Fatalf("build-2's HEAD is %q", subject)
	}
	if staged := gitIn(t, root2, "diff", "--cached", "--name-only"); staged != "" {
		t.Fatalf("staged on build-2: %s", staged)
	}
	// /resume on build-2 lists the conversation that moved there.
	conversation := admin(t, cpHome, controlplane.AdminRequest{Command: "conversations", Target: "demo"}).Conversations[0].ID
	if list := threadList(t, cpHome, "demo"); !strings.Contains(list, `"id":"`+conversation+`"`) {
		t.Fatalf("thread/list on build-2 lacks %s: %s", conversation, list)
	}
	// The user's repository is never written to.
	if refs := gitIn(t, strings.TrimPrefix(origin, "file://"), "for-each-ref", "--format=%(refname)"); refs != "refs/heads/main" {
		t.Fatalf("origin refs: %s", refs)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})

	// Work left on build-1 that no checkpoint has is set aside, not lost.
	if err := os.WriteFile(filepath.Join(root1, "stray.txt"), []byte("only on build-1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	a = admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "build-1", Prompt: "third"})
	if a.Reply != "codex: third (turn 3)" {
		t.Fatalf("back on build-1: %q", a.Reply)
	}
	if got := readText(t, filepath.Join(root1, "stray.txt")); got != "<missing>" {
		t.Fatalf("stray.txt is still in the working tree: %q", got)
	}
	aside := gitIn(t, root1, "for-each-ref", "--format=%(refname)", "refs/jara/aside/")
	if aside == "" || gitIn(t, root1, "show", aside+":stray.txt") != "only on build-1" {
		t.Fatalf("set-aside work: %q", aside)
	}
	if refs := gitIn(t, mirror, "for-each-ref", "--format=%(refname)"); !strings.Contains(refs, "refs/jara/"+id+"/aside/") ||
		!strings.Contains(refs, "refs/jara/"+id+"/checkpoints/") {
		t.Fatalf("mirror refs:\n%s", refs)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
}

// threadList asks the workspace's session for its conversations, as the
// interface's /resume does, and returns the raw answer.
func threadList(t *testing.T, cpHome, workspace string) string {
	t.Helper()
	conn, err := controlplane.Window(cpHome, workspace, false)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	lines := bufio.NewScanner(conn)
	lines.Buffer(make([]byte, 64<<10), 8<<20)
	if !lines.Scan() || !strings.Contains(lines.Text(), "jara/ready") {
		t.Fatalf("no greeting: %v", lines.Err())
	}
	if _, err = conn.Write([]byte(`{"id":"l","method":"thread/list","params":{}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	for lines.Scan() {
		if strings.HasPrefix(lines.Text(), `{"id":"l"`) {
			return lines.Text()
		}
	}
	t.Fatalf("no answer to thread/list: %v", lines.Err())
	return ""
}
