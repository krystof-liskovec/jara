//go:build linux || darwin

package agentrouter

import (
	"os/exec"
	"syscall"
)

// isolateClaudeProcess starts Claude Code in its own process group, so its
// MCP servers and background commands can be stopped with it.
func isolateClaudeProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killClaudeProcess stops Claude Code and everything left in its group.
func killClaudeProcess(cmd *exec.Cmd) {
	if syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) != nil {
		_ = cmd.Process.Kill()
	}
}
