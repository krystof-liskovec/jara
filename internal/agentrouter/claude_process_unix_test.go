//go:build linux || darwin

package agentrouter

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Stopping Claude Code also stops what it started, like MCP servers and
// background commands.
func TestClaudeStopEndsItsProcessGroup(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	dir := t.TempDir()
	script := dir + "/claude"
	if err := os.WriteFile(script, []byte(`#!/bin/sh
sleep 1000 >/dev/null 2>&1 </dev/null &
echo $! > "`+dir+`/child"
cat >/dev/null
`), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARA_CLAUDE_BIN", script)
	r := &agentRouter{out: &lockedBuffer{}, events: make(chan routerEvent, 64), threads: map[string]*Thread{}}
	s := newClaudeSession(r, &Thread{ID: "th", CWD: dir}, "backend-1", false)
	if err := s.startProcess(); err != nil {
		t.Fatal(err)
	}
	var child int
	for deadline := time.Now().Add(5 * time.Second); child == 0 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		data, _ := os.ReadFile(dir + "/child")
		child, _ = strconv.Atoi(strings.TrimSpace(string(data)))
	}
	if child == 0 {
		t.Fatal("the fake started no child")
	}
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	s.stop()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if syscall.Kill(child, 0) != nil {
			return
		}
	}
	t.Fatal("Claude Code's child outlived it")
}
