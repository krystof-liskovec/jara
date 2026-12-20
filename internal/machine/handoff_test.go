package machine

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
)

// The hand-over to a phone: a project runs on the owner's PC with work
// never committed or pushed, and the owner continues from the phone,
// whether the PC is still on or not.

// pcProject is a project folder on a client, the PC, run there, with a
// conversation and work that exists only in the folder.
type pcProject struct {
	cpHome, checkout, id, thread string
	pc, worker                   *worker
}

const (
	unpushed  = "app.txt: committed, not pushed\n"
	edited    = "app.txt: changed, not committed\n"
	untracked = "notes.txt: never added\n"
)

func startPCProject(t *testing.T, env ...string) *pcProject {
	t.Helper()
	p := &pcProject{}
	p.cpHome, _ = setup(t)
	p.worker = startWorker(t, p.cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	p.pc = startMachine(t, p.cpHome, "client", "pc", append([]string{"JARA_FAKE_ROLLOUTS=1"}, env...)...)
	t.Setenv("JARA_MACHINE_HOME", p.pc.dir)
	executable = func() (string, error) { return jaraBinary, nil }
	t.Cleanup(func() { executable = os.Executable })
	t.Cleanup(func() {
		if t.Failed() {
			dumpEvents(t, p.cpHome)
		}
	})

	p.checkout = filepath.Join(t.TempDir(), "project")
	gitIn(t, filepath.Dir(p.checkout), "clone", "-q", originRepo(t), p.checkout)
	writeText(t, filepath.Join(p.checkout, "app.txt"), unpushed)
	gitIn(t, p.checkout, "add", "app.txt")
	gitIn(t, p.checkout, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "local work")
	added, err := Add(p.pc.dir, AddOptions{Path: p.checkout})
	if err != nil {
		t.Fatal(err)
	}
	p.id = added.Workspace
	readyOn(t, p.pc.dir, "project", "")
	admin(t, p.cpHome, controlplane.AdminRequest{Command: "open", Target: "project", Prompt: "start on the pc"})
	waitFor(t, "the conversation reaches the control plane", func() bool {
		c, events := transcript(t, p.cpHome)
		p.thread = c.ID
		return len(events) == 4
	})
	if ws := p.status(t); ws.Machine != "pc" || ws.HomeClient == "" {
		t.Fatalf("not running on the pc: %+v", ws)
	}
	// The owner's work after the turn: an edit and a new file, neither
	// committed.
	writeText(t, filepath.Join(p.checkout, "app.txt"), edited)
	writeText(t, filepath.Join(p.checkout, "notes.txt"), untracked)
	return p
}

func (p *pcProject) status(t *testing.T) controlplane.WorkspaceStatus {
	t.Helper()
	return admin(t, p.cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
}

// phone opens a window as a phone key does (jara cp connect), and runs a
// turn in the conversation; it returns the window for more.
func (p *pcProject) phone(t *testing.T, prompt string) net.Conn {
	t.Helper()
	conn, err := controlplane.Window(p.cpHome, "project", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	windowTurn(t, conn, p.thread, prompt, true)
	return conn
}

// answered says whether the conversation has the agent's answer to
// prompt, at turn n of its native session.
func (p *pcProject) answered(t *testing.T, prompt string, n int) bool {
	t.Helper()
	_, events := transcript(t, p.cpHome)
	want := "codex: " + prompt + " (turn " + string(rune('0'+n)) + ")"
	for _, e := range events {
		if e.Kind == "item.completed" && strings.Contains(string(e.Data), want) {
			return true
		}
	}
	return false
}

// checkpointed waits until the control plane's latest checkpoint of the
// workspace has files, path to content: the owner's uncommitted work
// when files is empty.
func (p *pcProject) checkpointed(t *testing.T, within time.Duration, files ...string) {
	t.Helper()
	if len(files) == 0 {
		files = []string{"app.txt", edited, "notes.txt", untracked}
	}
	mirror := filepath.Join(p.cpHome, "mirrors", p.id+".git")
	waitWithin(t, "a checkpoint has the uncommitted work", within, func() bool {
		refs, err := exec.Command("git", "--git-dir", mirror, "for-each-ref", "--sort=-version:refname",
			"--format=%(refname)", "refs/jara/"+p.id+"/checkpoints/").Output()
		if err != nil || len(refs) == 0 {
			return false
		}
		latest := strings.SplitN(strings.TrimSpace(string(refs)), "\n", 2)[0]
		for i := 0; i+1 < len(files); i += 2 {
			got, _ := exec.Command("git", "--git-dir", mirror, "show", latest+":"+files[i]).Output()
			if string(got) != files[i+1] {
				return false
			}
		}
		return true
	})
}

// hasTheWork checks that dir has the owner's work as they left it: the
// unpushed commit checked out, the rest still uncommitted.
func hasTheWork(t *testing.T, dir string) {
	t.Helper()
	if got := readText(t, filepath.Join(dir, "app.txt")); got != edited {
		t.Fatalf("app.txt in %s: %q", dir, got)
	}
	if got := readText(t, filepath.Join(dir, "notes.txt")); got != untracked {
		t.Fatalf("notes.txt in %s: %q", dir, got)
	}
	if got := gitIn(t, dir, "log", "-1", "--format=%s"); got != "local work" {
		t.Fatalf("HEAD in %s is %q, not the unpushed commit", dir, got)
	}
	if got := gitIn(t, dir, "show", "HEAD:app.txt"); got+"\n" != unpushed {
		t.Fatalf("the commit in %s has app.txt %q", dir, got)
	}
}

// Back on the PC, the folder has the owner's work and the phone's, still
// uncommitted, on the branch it had, and nothing was set aside.
func backOnThePC(t *testing.T, p *pcProject) {
	t.Helper()
	hasTheWork(t, p.checkout)
	if got := readText(t, filepath.Join(p.checkout, "from-phone.txt")); got != "phone\n" {
		t.Fatalf("the phone's work is not on the pc: %q", got)
	}
	if got := gitIn(t, p.checkout, "branch", "--show-current"); got != "main" {
		t.Fatalf("the pc's branch is %q", got)
	}
	if got := gitIn(t, p.checkout, "branch", "--list", "jara/aside-*"); got != "" {
		t.Fatalf("work was set aside: %q", got)
	}
	if got := gitIn(t, p.checkout, "diff", "--name-only"); got != "app.txt" {
		t.Fatalf("uncommitted changes on the pc: %q", got)
	}
	if got := gitIn(t, p.checkout, "diff", "--cached", "--name-only"); got != "" {
		t.Fatalf("changes staged on the pc: %q", got)
	}
	if got := gitIn(t, p.checkout, "ls-files", "--others", "--exclude-standard"); got != "from-phone.txt\nnotes.txt" {
		t.Fatalf("untracked files on the pc: %q", got)
	}
}

func TestThePhoneContinuesOnThePCWhileItIsOn(t *testing.T) {
	p := startPCProject(t)
	epoch := p.status(t).Lease.Epoch
	p.phone(t, "from the phone")
	waitFor(t, "the pc answers the phone", func() bool { return p.answered(t, "from the phone", 2) })
	if ws := p.status(t); ws.Machine != "pc" || ws.Lease.Epoch != epoch {
		t.Fatalf("the phone moved the workspace: %+v", ws)
	}
	hasTheWork(t, p.checkout)
	admin(t, p.cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
}

// With the PC on but the session ended there (/quit), the phone starts it
// again in the PC's folder rather than on a worker it would leave again.
func TestThePhoneRestartsItOnThePCWhenItsSessionEnded(t *testing.T) {
	p := startPCProject(t)
	admin(t, p.cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
	epoch := p.status(t).Lease.Epoch
	p.phone(t, "from the phone")
	waitFor(t, "the pc answers the phone", func() bool { return p.answered(t, "from the phone", 2) })
	time.Sleep(3 * time.Second) // a return home would have started by now
	if ws := p.status(t); ws.Machine != "pc" || ws.Lease.Epoch != epoch+1 {
		t.Fatalf("the phone did not run it on the pc: %+v", ws)
	}
	hasTheWork(t, p.checkout)
	admin(t, p.cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
}

// continueOnTheWorker has the phone continue the conversation once the PC
// is gone, checks the worker has the owner's work, and adds the phone's.
func continueOnTheWorker(t *testing.T, p *pcProject) net.Conn {
	t.Helper()
	conn := p.phone(t, "from the phone")
	if ws := p.status(t); ws.Machine != "build-1" || ws.Lease.State != "running" {
		t.Fatalf("not continued on the worker: %+v", ws)
	}
	waitFor(t, "the worker answers the phone", func() bool { return p.answered(t, "from the phone", 2) })
	onWorker := filepath.Join(p.worker.data, "workspaces", p.id)
	hasTheWork(t, onWorker)
	writeText(t, filepath.Join(onWorker, "from-phone.txt"), "phone\n")
	return conn
}

// toldToReconnect checks that a window still open when its session moved
// was told to reconnect, which the interface does by itself.
func toldToReconnect(t *testing.T, conn net.Conn) {
	t.Helper()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	lines := bufio.NewScanner(conn)
	lines.Buffer(make([]byte, 64<<10), 8<<20)
	for lines.Scan() {
		var m struct {
			Method string `json:"method"`
			Params struct {
				Reconnect bool `json:"reconnect"`
			} `json:"params"`
		}
		if json.Unmarshal(lines.Bytes(), &m) == nil && m.Method == "jara/session/ended" {
			if !m.Params.Reconnect {
				t.Fatal("the phone was told its session ended for good")
			}
			return
		}
	}
	t.Fatalf("the phone's window was not told the session moved: %v", lines.Err())
}

func TestThePhoneContinuesWhenThePCLosesPower(t *testing.T) {
	p := startPCProject(t)
	p.checkpointed(t, 5*time.Second) // the turn's checkpoint
	// More work by hand while the session idles: its files checkpoint,
	// every 20 seconds while they change, records it.
	writeText(t, filepath.Join(p.checkout, "notes.txt"), untracked+"later\n")
	p.checkpointed(t, 45*time.Second, "notes.txt", untracked+"later\n")
	writeText(t, filepath.Join(p.checkout, "notes.txt"), untracked)
	p.checkpointed(t, 45*time.Second)
	p.pc.kill()
	killSessionDaemons(p.pc.data)
	waitFor(t, "the pc is offline", func() bool { return !linked(t, p.cpHome, "pc") })
	phone := continueOnTheWorker(t, p)

	p.pc.run()
	waitFor(t, "the workspace returns to the pc", func() bool {
		ws := p.status(t)
		return ws.Machine == "pc" && ws.Lease.State == "running"
	})
	backOnThePC(t, p)
	toldToReconnect(t, phone)
	// The phone goes on with the conversation on the pc.
	p.phone(t, "back on the pc")
	waitFor(t, "the pc answers", func() bool { return p.answered(t, "back on the pc", 3) })
	admin(t, p.cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
}

// A PC shut down normally checkpoints its work on the way down, even work
// from moments before.
func TestThePhoneContinuesWhenThePCShutsDown(t *testing.T) {
	offlineAfter = time.Minute // only the shutdown's hand-over can move it in time
	t.Cleanup(func() { offlineAfter = 3 * time.Second })
	p := startPCProject(t)
	if err := p.pc.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := p.pc.cmd.Wait(); err != nil {
		t.Fatalf("the pc did not shut down cleanly: %v", err)
	}
	p.pc.cmd = nil
	killSessionDaemons(p.pc.data) // the machine is off
	p.checkpointed(t, 5*time.Second)
	continueOnTheWorker(t, p)

	p.pc.run()
	waitFor(t, "the workspace returns to the pc", func() bool {
		ws := p.status(t)
		return ws.Machine == "pc" && ws.Lease.State == "running"
	})
	backOnThePC(t, p)
	admin(t, p.cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
}

func writeText(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

// waitWithin is waitFor with its own time limit.
func waitWithin(t *testing.T, what string, within time.Duration, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting until %s", within, what)
}
