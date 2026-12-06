//go:build linux || darwin

package agentrouter

import (
	"os"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

func TestIdleClaudeProcessIsStoppedOnlyWhenNothingNeedsIt(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	defer func(timeout time.Duration) { ClaudeIdleTimeout = timeout }(ClaudeIdleTimeout)
	ClaudeIdleTimeout = 20 * time.Millisecond
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/claude", []byte("#!/bin/sh\ncat >/dev/null\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARA_CLAUDE_BIN", dir+"/claude")
	thread := &Thread{ID: "th", CWD: dir, Segments: []ThreadSegment{{Agent: protocol.AgentClaude, BackendID: "b1"}}}
	r := &agentRouter{out: &lockedBuffer{}, events: make(chan routerEvent, 64), threads: map[string]*Thread{"th": thread},
		claudeAgents: map[string]*claudeSubagent{}}
	s := newClaudeSession(r, thread, "b1", false)
	thread.claude = s
	if err := s.startProcess(); err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	check := func() {
		t.Helper()
		for deadline := time.After(5 * time.Second); ; {
			select {
			case event := <-r.events:
				if event.source == "claude-idle" {
					if err := r.handle(event); err != nil {
						t.Fatal(err)
					}
					return
				}
			case <-deadline:
				t.Fatal("no idle check")
			}
		}
	}

	s.turnID = "b1-turn-1" // a running turn
	check()
	s.turnID = ""
	r.claudeAgents["agent"] = &claudeSubagent{parentThread: "th", background: true, status: "running"}
	check()
	r.claudeAgents["agent"].status = "completed"
	thread.Goal = &protocol.ThreadGoal{Status: "active"}
	check()
	if s.cmd == nil {
		t.Fatal("a process that was still needed was stopped")
	}
	thread.Goal.Status = "complete"
	s.markIdle()
	check() // idle, but not for the whole timeout yet
	for s.cmd != nil {
		check()
	}
	if time.Since(s.idleSince) < ClaudeIdleTimeout {
		t.Fatal("stopped before the idle timeout passed")
	}
}
