//go:build linux

package jara

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func isolatePersistentChatProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
}

func killPersistentChatProcess(cmd *exec.Cmd) {
	if cmd.Process == nil || syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) != nil {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
}

// processMayBeJara reports whether pid's command name could be Jara's: it
// starts with "jara" or matches this executable's. An unreadable name
// counts as a match.
func processMayBeJara(pid int) bool {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return true
	}
	name := strings.TrimSpace(string(data))
	if strings.HasPrefix(name, "jara") {
		return true
	}
	self, err := os.Executable()
	if err != nil {
		return true
	}
	own := filepath.Base(self)
	return name == own[:min(len(own), 15)] // the kernel keeps 15 bytes
}
