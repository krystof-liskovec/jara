package machine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
)

// fakeMise runs commands as they are: the session daemon starts the agent
// through `mise exec --`.
const fakeMise = "#!/bin/sh\ncase \"$1\" in\ninstall) exit 0 ;;\nexec) shift; [ \"$1\" = -- ] && shift; exec \"$@\" ;;\nesac\nexit 1\n"

// originRepo makes a Git repository with one commit and returns its URL.
func originRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "first"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return "file://" + dir
}

// worker is a `jara worker run` process, or a client's `jara daemon run`, with the
// fake agent as Codex.
type worker struct {
	t                      *testing.T
	cpHome, name, role     string
	dir, data, home, codex string
	cmd                    *exec.Cmd
	log                    *syncBuffer
	env                    []string
}

// startWorker joins a worker and runs it, with env added to its own.
func startWorker(t *testing.T, cpHome, name string, env ...string) *worker {
	t.Helper()
	return startMachine(t, cpHome, "worker", name, env...)
}

// startMachine joins a machine with role and runs it.
func startMachine(t *testing.T, cpHome, role, name string, env ...string) *worker {
	t.Helper()
	w := &worker{t: t, cpHome: cpHome, name: name, role: role, dir: t.TempDir(), data: t.TempDir(), home: t.TempDir(), log: &syncBuffer{}, env: env}
	if _, err := Join(context.Background(), w.dir, inviteCode(t, cpHome, role, name), "", false); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Dir(must(exec.LookPath("ssh")))
	if err := os.WriteFile(filepath.Join(bin, "mise"), []byte(fakeMise), 0700); err != nil {
		t.Fatal(err)
	}
	w.codex = must(os.Executable())
	t.Cleanup(func() {
		w.kill()
		killSessionDaemons(w.data)
		if t.Failed() {
			t.Logf("%s log:\n%s", name, w.log.String())
			logs, _ := filepath.Glob(filepath.Join(w.data, "chat", "*.log"))
			for _, file := range logs {
				text, _ := os.ReadFile(file)
				t.Logf("%s session log:\n%s", name, text)
			}
		}
	})
	w.run()
	return w
}

func (w *worker) run() {
	w.t.Helper()
	w.cmd = exec.Command(jaraBinary, "worker", "run")
	if w.role == "client" {
		w.cmd = exec.Command(jaraBinary, "daemon", "run")
	}
	w.cmd.Env = append(os.Environ(), "JARA_MACHINE_HOME="+w.dir, "JARA_DATA="+w.data, "HOME="+w.home,
		"CODEX_HOME="+filepath.Join(w.home, "codex"), "JARA_CODEX_BIN="+w.codex, "JARA_CODEX_ARGS=[]",
		"JARA_FAKE_AGENT=1", "JARA_FAKE_LOG="+filepath.Join(w.home, "fake.log"))
	w.cmd.Env = append(w.cmd.Env, w.env...)
	w.cmd.Stdout, w.cmd.Stderr = w.log, w.log
	if err := w.cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	waitFor(w.t, w.name+" is linked", func() bool { return linked(w.t, w.cpHome, w.name) })
}

// kill ends the worker process and its link, as a crash would; its
// detached session daemons keep running.
func (w *worker) kill() {
	if w.cmd == nil {
		return
	}
	_ = w.cmd.Process.Kill()
	_ = w.cmd.Wait()
	w.cmd = nil
	c, err := Load(w.dir)
	if err == nil {
		_ = exec.Command("pkill", "-f", "_link --home "+w.cpHome+" --machine "+c.MachineID).Run()
	}
}

// daemons counts the worker's live session daemons, by their PID files.
func (w *worker) daemons() int {
	n := 0
	files, _ := filepath.Glob(filepath.Join(w.data, "chat", "*.pid"))
	for _, file := range files {
		if text, err := os.ReadFile(file); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(text))); err == nil && pid > 1 && syscall.Kill(pid, 0) == nil {
				n++
			}
		}
	}
	return n
}

// killSessionDaemons ends the detached session daemons a test left.
func killSessionDaemons(data string) {
	_ = filepath.WalkDir(data, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".pid") {
			if text, readErr := os.ReadFile(path); readErr == nil {
				if pid, convErr := strconv.Atoi(strings.TrimSpace(string(text))); convErr == nil && pid > 1 {
					killTree(pid)
				}
			}
		}
		return nil
	})
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func admin(t *testing.T, cpHome string, r controlplane.AdminRequest) controlplane.AdminAnswer {
	t.Helper()
	a, err := controlplane.Admin(cpHome, r)
	if err != nil {
		t.Fatalf("%s: %v", r.Command, err)
	}
	return a
}

func TestWorkerRunsAWorkspaceTurn(t *testing.T) {
	cpHome, _ := setup(t)
	startWorker(t, cpHome, "build-1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})

	a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "hello there"})
	ws := a.Workspaces[0]
	if ws.Machine != "build-1" || ws.Lease == nil || ws.Lease.Epoch != 1 || ws.Lease.State != "running" {
		t.Fatalf("open: %+v %+v", ws, ws.Lease)
	}
	if a.Reply != "codex: hello there" {
		t.Fatalf("reply = %q", a.Reply)
	}

	// A second prompt reaches the same session and conversation.
	a = admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "and again"})
	if a.Workspaces[0].Lease.Epoch != 1 || a.Reply != "codex: and again" {
		t.Fatalf("second prompt: epoch %d, reply %q", a.Workspaces[0].Lease.Epoch, a.Reply)
	}
	waitFor(t, "the worker reports the session idle", func() bool {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Session == "idle"
	})

	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
	ws = admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
	if ws.Lease.State != "released" {
		t.Fatalf("after stop: %+v", ws.Lease)
	}

	// Opening it again takes a new epoch; the clone is reused.
	a = admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "back"})
	if a.Workspaces[0].Lease.Epoch != 2 || a.Reply != "codex: back" {
		t.Fatalf("reopen: epoch %d, reply %q", a.Workspaces[0].Lease.Epoch, a.Reply)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})

	// Placement honors labels.
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "gpu-job", Origin: originRepo(t), Labels: []string{"gpu"}})
	if _, err := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "gpu-job"}); err == nil ||
		!strings.Contains(err.Error(), "no linked worker") {
		t.Fatalf("open without a gpu worker: %v", err)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "label", Target: "build-1", Labels: []string{"gpu"}})
	if a = admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "gpu-job"}); a.Workspaces[0].Machine != "build-1" {
		t.Fatalf("gpu-job placed on %q", a.Workspaces[0].Machine)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "gpu-job"})
}

func TestAWorkerThatWasAwayStopsAMovedSession(t *testing.T) {
	cpHome, _ := setup(t)
	one := startWorker(t, cpHome, "build-1")
	two := startWorker(t, cpHome, "build-2")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "build-1", Prompt: "first"}); a.Reply != "codex: first" {
		t.Fatalf("reply = %q", a.Reply)
	}
	if one.daemons() != 1 {
		t.Fatalf("build-1 runs %d sessions", one.daemons())
	}

	// build-1 crashes; its session daemon lives on. The owner opens the
	// workspace again and it moves to build-2 at a new epoch.
	one.kill()
	waitFor(t, "build-1 is away", func() bool { return !linked(t, cpHome, "build-1") })
	a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "second"})
	if ws := a.Workspaces[0]; ws.Machine != "build-2" || ws.Lease.Epoch != 2 || a.Reply != "codex: second" {
		t.Fatalf("moved: %s epoch %d reply %q", ws.Machine, ws.Lease.Epoch, a.Reply)
	}
	if one.daemons() != 1 || two.daemons() != 1 {
		t.Fatalf("sessions: build-1 %d, build-2 %d", one.daemons(), two.daemons())
	}

	// build-1 comes back, learns its lease is gone and stops its session.
	one.run()
	waitFor(t, "build-1 stops the moved session", func() bool { return one.daemons() == 0 })
	ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
	if ws.Machine != "build-2" || ws.Lease.Epoch != 2 || ws.Lease.State != "running" {
		t.Fatalf("after build-1 returned: %s %+v", ws.Machine, ws.Lease)
	}
	if !strings.Contains(one.log.String(), "lease at epoch 1 is gone") {
		t.Fatalf("build-1 log:\n%s", one.log.String())
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
}

// killTree kills pid and its children, each with its process group: the
// session daemon runs its agent in a group of its own.
func killTree(pid int) {
	children, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "task", strconv.Itoa(pid), "children"))
	for _, field := range strings.Fields(string(children)) {
		if child, err := strconv.Atoi(field); err == nil && child > 1 {
			killTree(child)
		}
	}
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
