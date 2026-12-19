package machine

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
)

// liveSession is what a worker's session daemon records of itself.
type liveSession struct {
	id             string
	PID            int               `json:"pid"`
	Conversation   string            `json:"conversation"`
	AgentLaunchers map[string]string `json:"agent_launchers"`
}

// sessionOn reads the state of the worker's one live session daemon.
func sessionOn(w *worker) (liveSession, bool) {
	pids, _ := filepath.Glob(filepath.Join(w.data, "chat", "*.pid"))
	for _, pid := range pids {
		s := liveSession{id: strings.TrimSuffix(filepath.Base(pid), ".pid")}
		data, err := os.ReadFile(filepath.Join(w.data, "chat", s.id+".json"))
		if err == nil && json.Unmarshal(data, &s) == nil && s.PID > 0 {
			return s, true
		}
	}
	return liveSession{}, false
}

// waitLong is waitFor with room for a slow turn.
func waitLong(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting until %s", what)
}

// sessionWindow is a raw window on a session daemon's socket.
type sessionWindow struct {
	conn  net.Conn
	lines chan map[string]any
}

func attachWindow(t *testing.T, w *worker, id string) *sessionWindow {
	t.Helper()
	conn, err := net.Dial("unix", filepath.Join(w.data, "chat", id+".sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	win := &sessionWindow{conn: conn, lines: make(chan map[string]any, 256)}
	go func() {
		defer close(win.lines)
		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 4096), 8<<20)
		for scanner.Scan() {
			var m map[string]any
			if json.Unmarshal(scanner.Bytes(), &m) == nil {
				win.lines <- m
			}
		}
	}()
	return win
}

// await reads until a line with method (or, for "", a response) arrives.
func (win *sessionWindow) await(t *testing.T, method string, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case m, ok := <-win.lines:
			if !ok {
				t.Fatalf("the session closed the window before %q", method)
			}
			if got, _ := m["method"].(string); got == method && (method != "" || m["id"] != nil) {
				return m
			}
		case <-deadline:
			t.Fatalf("no %q within %s", method, timeout)
		}
	}
}

func (win *sessionWindow) send(t *testing.T, message any) {
	t.Helper()
	data, _ := json.Marshal(message)
	if _, err := win.conn.Write(append(data, '\n')); err != nil {
		t.Fatal(err)
	}
}

// New agent versions install on a worker at once, while its session is
// busy, without restarting the worker; the running session keeps its
// version and its window hears of the new one. /restart is refused during
// a turn, restarts the session on the same machine with the same
// conversation after it; an idle session with no window restarts by
// itself; a version that fails its check is not selected; the owner's pin
// wins.
func TestAgentsInstallWithoutRestartsAndSessionsMoveOnRestart(t *testing.T) {
	npm := fakeRegistry(t)
	cpHome, _ := setup(t)
	w := startWorker(t, cpHome, "build-1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "hello"}); a.Reply != "codex: hello" {
		t.Fatalf("first reply %q", a.Reply)
	}
	before, ok := sessionOn(w)
	if !ok || before.AgentLaunchers["codex"] != w.codex {
		t.Fatalf("the session before: %+v", before)
	}
	win := attachWindow(t, w, before.id)
	win.await(t, "jara/ready", 5*time.Second)
	go func() {
		_, _ = controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "[slow] a long job"})
	}()
	waitFor(t, "the turn runs", func() bool {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Session == "busy"
	})

	npm.SetLatest("codex", "0.180.0")
	npm.SetLatest("claude", "2.1.300")
	a := admin(t, cpHome, controlplane.AdminRequest{Command: "agents-update"})
	if !strings.Contains(a.Value, "Codex (their own) → 0.180.0: every machine installs it now") {
		t.Fatalf("update: %q", a.Value)
	}
	launcher := filepath.Join(w.dir, "agents", "codex-0.180.0", "codex")
	waitFor(t, "the busy worker installs the new agents", func() bool {
		m := machineNamed(t, cpHome, "build-1")
		return m.Agents["codex"] == "0.180.0" && m.Agents["claude"] == "2.1.300" && readSelectedAgents(w.dir)["codex"] == launcher
	})
	if n := strings.Count(w.log.String(), "linked to the control plane"); n != 1 {
		t.Fatalf("the worker linked %d times: it restarted for the agents", n)
	}
	if u := updateOf(t, cpHome, "build-1"); u.State != "" {
		t.Fatalf("an agent install went through the rolling update: %+v", u)
	}
	agents := win.await(t, "jara/agents", 15*time.Second)
	if newer, _ := agents["params"].(map[string]any)["newer"].(map[string]any); newer["codex"] != "0.180.0" {
		t.Fatalf("the window heard %v", agents)
	}
	win.send(t, map[string]any{"id": 1, "method": "jara/restart"})
	refused := win.await(t, "", 5*time.Second)
	if e, _ := refused["error"].(map[string]any); e == nil || !strings.Contains(e["message"].(string), "A turn is running") {
		t.Fatalf("/restart during a turn: %v", refused)
	}
	if s, _ := sessionOn(w); s.PID != before.PID || s.AgentLaunchers["codex"] != w.codex {
		t.Fatalf("the busy session changed: %+v", s)
	}

	waitLong(t, "the turn finishes", func() bool {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Session == "idle"
	})
	time.Sleep(6 * time.Second) // more than a look at the agents: a window holds the session
	if s, _ := sessionOn(w); s.PID != before.PID {
		t.Fatal("a session with a window restarted by itself")
	}
	win.send(t, map[string]any{"id": 2, "method": "jara/restart"})
	if answer := win.await(t, "", 5*time.Second); answer["result"] == nil {
		t.Fatalf("/restart when idle: %v", answer)
	}
	ended := win.await(t, "jara/session/ended", 5*time.Second)
	if reconnect, _ := ended["params"].(map[string]any)["reconnect"].(bool); !reconnect {
		t.Fatalf("the window is not told to reconnect: %v", ended)
	}
	var after liveSession
	waitFor(t, "the session restarts on the new Codex", func() bool {
		after, ok = sessionOn(w)
		return ok && after.PID != before.PID && after.AgentLaunchers["codex"] == launcher
	})
	if after.Conversation != before.Conversation || after.id != before.id {
		t.Fatalf("the restarted session: %+v, before %+v", after, before)
	}
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "again"}); a.Reply != "codex: again" {
		t.Fatalf("after the restart: %q", a.Reply)
	}
	if ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]; ws.Machine != "build-1" {
		t.Fatalf("demo runs on %s", ws.Machine)
	}

	// No window: once idle, the session restarts onto the next version.
	npm.SetLatest("codex", "0.181.0")
	admin(t, cpHome, controlplane.AdminRequest{Command: "agents-update"})
	next := filepath.Join(w.dir, "agents", "codex-0.181.0", "codex")
	waitFor(t, "the unattended session restarts by itself", func() bool {
		s, ok := sessionOn(w)
		return ok && s.AgentLaunchers["codex"] == next && s.Conversation == before.Conversation
	})

	// 0.182.0 reports its version but does not run: it is not selected.
	npm.Break("0.182.0")
	npm.SetLatest("codex", "0.182.0")
	admin(t, cpHome, controlplane.AdminRequest{Command: "agents-update"})
	waitFor(t, "the failed check reaches the control plane", func() bool {
		return strings.Contains(machineNamed(t, cpHome, "build-1").AgentsFailure, "failed its check")
	})
	if got := readSelectedAgents(w.dir)["codex"]; got != next {
		t.Fatalf("after a failed check the worker selected %s", got)
	}

	// The owner's pin wins over the newest.
	admin(t, cpHome, controlplane.AdminRequest{Command: "config-set", Key: "codex-version", Value: "0.179.0"})
	waitFor(t, "the worker installs the pinned version", func() bool {
		return machineNamed(t, cpHome, "build-1").Agents["codex"] == "0.179.0"
	})
	if a = admin(t, cpHome, controlplane.AdminRequest{Command: "agents-update"}); !strings.Contains(a.Value, "Codex stays at 0.179.0: the owner pinned it") {
		t.Fatalf("with a pin: %q", a.Value)
	}
}

// Pruning keeps the versions selected now and before, and any a live
// session runs.
func TestPruningKeepsAgentVersionsInUse(t *testing.T) {
	dir := t.TempDir()
	launcher := func(version string) string {
		path := filepath.Join(agentsDir(dir), "codex-"+version, "codex")
		_ = os.MkdirAll(filepath.Dir(path), 0700)
		_ = os.WriteFile(path, nil, 0700)
		return path
	}
	used, old, before, now := launcher("0.1.0"), launcher("0.2.0"), launcher("0.3.0"), launcher("0.4.0")
	saved := AgentsInUse
	AgentsInUse = func() []string { return []string{used} }
	defer func() { AgentsInUse = saved }()
	removeUnusedAgents(dir, map[string]string{"codex": before}, map[string]string{"codex": now})
	for path, kept := range map[string]bool{used: true, old: false, before: true, now: true} {
		if fileExists(path) != kept {
			t.Errorf("%s kept: %v, want %v", path, fileExists(path), kept)
		}
	}
}
