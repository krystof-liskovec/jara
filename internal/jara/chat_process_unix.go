//go:build linux || darwin

package jara

import (
	"os/exec"
	"syscall"
)

// Only the Jara interface receives terminal Ctrl-C; it interrupts a turn via RPC.
func isolateChatProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killChatProcessGroupOnCancel makes a canceled cmd stop its whole process
// group, so background children it started cannot outlive the deadline.
func killChatProcessGroupOnCancel(cmd *exec.Cmd) {
	isolateChatProcess(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
