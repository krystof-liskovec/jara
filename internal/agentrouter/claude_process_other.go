//go:build !linux && !darwin

package agentrouter

import "os/exec"

func isolateClaudeProcess(*exec.Cmd) {}

func killClaudeProcess(cmd *exec.Cmd) { _ = cmd.Process.Kill() }
