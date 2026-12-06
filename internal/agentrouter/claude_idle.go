package agentrouter

import (
	"os/exec"
	"time"
)

// Every Claude Code conversation the router opened keeps its own process.
// One left idle for ClaudeIdleTimeout is stopped to free its memory and MCP
// servers; the next turn starts it again on the same session (see
// ensureProcess). Nothing that still needs the process is cut off: a running
// turn or compaction, a queued message, a background subagent, a pending
// wake-up after one, or an active goal keeps it.

// ClaudeIdleTimeout is how long an idle Claude Code process is kept.
var ClaudeIdleTimeout = 15 * time.Minute

// armIdleStop checks process again once the idle timeout could have passed.
func (s *claudeSession) armIdleStop(process *exec.Cmd, after time.Duration) {
	events := s.r.events
	if events == nil || process == nil {
		return
	}
	time.AfterFunc(after, func() { events <- routerEvent{source: "claude-idle", session: s, process: process} })
}

// markIdle notes when the session last finished work it did.
func (s *claudeSession) markIdle() { s.idleSince = time.Now() }

// stopIfIdle stops the process when nothing kept it busy for the idle
// timeout, and otherwise checks again later.
func (s *claudeSession) stopIfIdle(process *exec.Cmd) {
	if process != s.cmd || s.cmd == nil {
		return // the process was replaced or stopped: its check ends
	}
	if !s.needsProcess() {
		if idle := time.Since(s.idleSince); idle < ClaudeIdleTimeout {
			s.armIdleStop(process, ClaudeIdleTimeout-idle)
			return
		}
		s.stop()
		return
	}
	s.armIdleStop(process, ClaudeIdleTimeout)
}

// needsProcess reports whether anything still depends on the running process.
func (s *claudeSession) needsProcess() bool {
	if s.turnID != "" || s.compacting || len(s.queued) > 0 || s.wakeText != "" {
		return true
	}
	if goal := s.thread.Goal; goal != nil && goal.Status == "active" {
		return true
	}
	for _, agent := range s.r.claudeAgents {
		if agent.parentThread == s.thread.ID && agent.background && agent.status == "running" {
			return true
		}
	}
	return false
}
