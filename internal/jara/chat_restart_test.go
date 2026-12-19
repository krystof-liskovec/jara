package jara

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rivo/uniseg"
)

// installNewerCodex makes a machine folder whose selection names Codex
// 0.180.0, and returns the launcher the session started with.
func installNewerCodex(t *testing.T) (dir, launcher string) {
	t.Helper()
	dir = t.TempDir()
	t.Setenv("JARA_MACHINE_HOME", dir)
	saved := chatAgentWatchInterval
	chatAgentWatchInterval = 10 * time.Millisecond
	t.Cleanup(func() { chatAgentWatchInterval = saved })
	return dir, filepath.Join(dir, "agents", "codex-0.179.0", "codex")
}

func selectCodex(t *testing.T, dir, version string) {
	t.Helper()
	launcher := filepath.Join(dir, "agents", "codex-"+version, "codex")
	if err := os.MkdirAll(filepath.Dir(launcher), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	selected := `{"codex": "` + launcher + `"}`
	if err := os.WriteFile(filepath.Join(dir, "agents", "selected.json"), []byte(selected), 0600); err != nil {
		t.Fatal(err)
	}
}

func awaitMethod(t *testing.T, c *daemonTestClient, method string) map[string]any {
	t.Helper()
	for {
		if m := c.next(); m["method"] == method || method == "" && m["method"] == nil {
			return m
		}
	}
}

// A window learns which agents its session runs and when the machine
// installed newer ones; /restart is refused during a turn and ends the
// session for a restart after it, telling the window to reconnect. With a
// window attached the session never restarts by itself.
func TestSessionTellsItsWindowsOfNewerAgentsAndRestartsWhenAsked(t *testing.T) {
	dir, old := installNewerCodex(t)
	h := startDaemonHarness(t, daemonHarnessOptions{
		state: chatDaemonState{Conversation: "th-0", AgentLaunchers: map[string]string{"codex": old}},
		hooks: chatDaemonRunnerHooks{keepIdle: true},
	})
	client, ready := h.attach()
	if ready.Agents["codex"] != "0.179.0" || len(ready.NewerAgents) != 0 {
		t.Fatalf("ready = %+v", ready)
	}
	selectCodex(t, dir, "0.180.0")
	agents := awaitMethod(t, client, chatAgentsMethod)
	if jsonString(t, agents["params"]) != `{"agents":{"codex":"0.179.0"},"newer":{"codex":"0.180.0"}}` {
		t.Fatalf("jara/agents = %v", agents)
	}
	time.Sleep(100 * time.Millisecond)
	h.assertRunning() // a window is attached

	client.send(map[string]any{"id": 7, "method": "turn/start", "params": map[string]any{"threadId": "th-0"}})
	h.waitState("busy", func(s chatDaemonState) bool { return s.ActiveTurn })
	client.send(map[string]any{"id": 8, "method": chatRestartMethod})
	for {
		if m := client.next(); m["id"] == float64(8) {
			if !strings.Contains(jsonString(t, m["error"]), "A turn is running") {
				t.Fatalf("/restart during a turn = %v", m)
			}
			break
		}
	}
	h.server.emit(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "th-0", "turn": map[string]any{"id": "turn-1", "status": "completed"}}})
	h.waitState("idle", func(s chatDaemonState) bool { return !s.ActiveTurn })

	client.send(map[string]any{"id": 9, "method": chatRestartMethod})
	ended := awaitMethod(t, client, "jara/session/ended")
	if jsonString(t, ended["params"]) != `{"reconnect":true}` {
		t.Fatalf("ended = %v", ended)
	}
	if err := h.wait(); !errors.Is(err, errChatDaemonRestart) {
		t.Fatalf("the session ended with %v, want a restart", err)
	}
	if _, err := os.Stat(chatRestartMarker(h.paths)); err != nil {
		t.Fatalf("no restart marker: %v", err)
	}
}

// With no window attached, an idle session on older agents restarts by
// itself; a busy one waits for its turn to finish.
func TestAnUnattendedSessionRestartsOntoNewerAgentsOnceIdle(t *testing.T) {
	dir, old := installNewerCodex(t)
	h := startDaemonHarness(t, daemonHarnessOptions{
		state: chatDaemonState{Conversation: "th-0", AgentLaunchers: map[string]string{"codex": old}},
		hooks: chatDaemonRunnerHooks{keepIdle: true},
	})
	client, _ := h.attach()
	client.send(map[string]any{"id": 7, "method": "turn/start", "params": map[string]any{"threadId": "th-0"}})
	h.waitState("busy", func(s chatDaemonState) bool { return s.ActiveTurn })
	client.send(map[string]string{"method": "jara/detach"})
	client.expectClosed()
	selectCodex(t, dir, "0.180.0")
	time.Sleep(150 * time.Millisecond)
	h.assertRunning() // busy

	h.server.emit(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "th-0", "turn": map[string]any{"id": "turn-1", "status": "completed"}}})
	if err := h.wait(); !errors.Is(err, errChatDaemonRestart) {
		t.Fatalf("the idle unattended session ended with %v, want a restart", err)
	}
}

// The controls row shows newer agents with /restart, short on a phone, in
// a row of its own when the controls leave no room, and taps run it.
func TestControlsShowNewerAgentsWithRestart(t *testing.T) {
	model := chatViewModel{ControlModel: "gpt-5.5", ControlReasoning: "Medium", ControlHost: "build-1",
		ControlNotice: chatAgentNotice(map[string]string{"codex": "0.180.0"}, false)}
	find := func(frame chatFrame, text string) int {
		for i, line := range frame.Lines {
			if strings.Contains(line, text) {
				return i
			}
		}
		return -1
	}
	wide := renderChatView(model, 140, 30, menuColorsForTerminal(), false)
	row := find(wide, "Codex 0.180.0 ready · /restart")
	if row < 0 || !strings.Contains(wide.Lines[row], "◈") {
		t.Fatalf("wide controls:\n%s", strings.Join(wide.Lines, "\n"))
	}
	line := wide.Lines[row]
	if at := strings.Index(line, "/restart"); wide.target(row, uniseg.StringWidth(line[:at])) != "restart" {
		t.Fatalf("the notice is not tappable: %+v", wide.Targets)
	}
	phone := renderChatView(model, 34, 30, menuColorsForTerminal(), false)
	if find(phone, "update · /restart") < 0 || find(phone, "Codex 0.180.0") >= 0 {
		t.Fatalf("phone controls:\n%s", strings.Join(phone.Lines, "\n"))
	}
	model.ControlNotice = ""
	if frame := renderChatView(model, 140, 30, menuColorsForTerminal(), false); find(frame, "/restart") >= 0 {
		t.Fatal("a notice without newer agents")
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// /restart asks the session, which ends; the window reconnects to its
// successor, continues the conversation and marks the versions it runs now.
func TestRestartReconnectsAndMarksTheNewVersions(t *testing.T) {
	first, firstSession := startScriptedChatSession(t)
	second, secondSession := startScriptedChatSession(t)
	options := chatLoopOptions{
		cwd: "/w", id: "th-1", persistentSession: true, initialized: true,
		agents: map[string]string{"codex": "0.179.0"}, newerAgents: map[string]string{"codex": "0.180.0"},
		reconnect: func(thread string) (*appConnection, remoteChatServerReady, error) {
			return second, remoteChatServerReady{CWD: "/w", Conversation: thread, Initialized: true, Agents: map[string]string{"codex": "0.180.0"}}, nil
		},
	}
	input, typed := io.Pipe()
	out := &lockedBuffer{}
	done := make(chan error, 1)
	go func() { done <- chatLoopWithOptions(first, input, out, options) }()
	firstSession.expect(t, "thread/resume")
	// Typed before the resume is answered, /restart would be refused as busy.
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(out.String(), "Conversation th-1"); {
		if time.Now().After(deadline) {
			t.Fatalf("the conversation did not resume:\n%s", out.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := io.WriteString(typed, "/restart\n"); err != nil {
		t.Fatal(err)
	}
	var ask map[string]any
	for ask == nil || ask["method"] != chatRestartMethod {
		select {
		case ask = <-firstSession.requests:
		case <-time.After(5 * time.Second):
			t.Fatalf("the session was not asked to restart; window:\n%s", out.String())
		}
	}
	firstSession.send(t, map[string]any{"id": ask["id"], "result": map[string]bool{"restarting": true}})
	firstSession.send(t, map[string]any{"method": "jara/session/ended", "params": map[string]bool{"reconnect": true}})
	time.Sleep(50 * time.Millisecond)
	_ = firstSession.conn.Close()
	if params := secondSession.expect(t, "thread/resume"); params["threadId"] != "th-1" {
		t.Fatalf("resumed %v", params["threadId"])
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(out.String(), "restarted on Codex 0.180.0") {
		if time.Now().After(deadline) {
			t.Fatalf("no divider after the restart:\n%s", out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = typed.Close()
	<-done
}
