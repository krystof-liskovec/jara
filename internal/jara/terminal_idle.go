package jara

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// An SSH terminal with no keyboard input for idleTerminalAfter does not defer
// updates, as long as it only runs a shell prompt or a Jara client. The update
// then disconnects it; the conversation itself is saved. This covers phone
// clients such as Termius that cannot reconnect by themselves, and connections
// a closed app left behind.
const idleTerminalAfter = 2 * time.Minute

// terminalLastInput and terminalOfProcess are replaced in tests.
var (
	terminalLastInput = terminalAccessTime
	terminalOfProcess = processTerminal
)

// processTerminal returns the /dev/pts terminal on pid's standard input, or
// that of its nearest ancestor that has one.
func processTerminal(pid int) string {
	for steps := 0; pid > 1 && steps < 64; steps++ {
		if target, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "fd", "0")); err == nil && strings.HasPrefix(target, "/dev/pts/") {
			return target
		}
		pid = parentPID(pid)
	}
	return ""
}

// terminalIdle reports whether nobody has typed on the terminal for a while.
func terminalIdle(terminal string, now time.Time) bool {
	if terminal == "" {
		return false
	}
	last, ok := terminalLastInput(terminal)
	return ok && now.Sub(last) >= idleTerminalAfter
}

// idleTerminalClient reports whether a Jara client process (pid) runs in a
// terminal that has been idle long enough to stop it for an update.
func idleTerminalClient(pid int) bool {
	return pid > 1 && terminalIdle(terminalOfProcess(pid), time.Now())
}

// idleShellProgram reports whether a command line is a shell, whose prompt
// holds nothing that an update could lose.
func idleShellProgram(command string) bool {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	switch strings.TrimPrefix(filepath.Base(fields[0]), "-") {
	case "bash", "sh", "dash", "zsh", "fish", "ksh":
		return true
	}
	return false
}

func jaraProgram(command string) bool {
	fields := strings.Fields(command)
	return len(fields) > 0 && filepath.Base(fields[0]) == "jara"
}

// idleSSHConnection reports whether the connection rooted at root is an idle
// terminal that runs only shells and Jara (with whatever Jara started; busy
// Jara sessions defer the update on their own).
func idleSSHConnection(root int, processes map[int]processInfo, now time.Time) bool {
	terminal := ""
	for pid, process := range processes {
		if pid == root || !descendsFrom(pid, root, processes) {
			continue
		}
		if process.sshd {
			continue
		}
		if terminal == "" {
			terminal = terminalOfProcess(pid)
		}
		if !idleShellProgram(process.command) && !underJara(pid, root, processes) {
			return false
		}
	}
	return terminalIdle(terminal, now)
}

// underJara reports whether pid is a Jara process or runs below one, within
// the connection rooted at root.
func underJara(pid, root int, processes map[int]processInfo) bool {
	for steps := 0; pid > 1 && pid != root && steps < 64; steps++ {
		if jaraProgram(processes[pid].command) {
			return true
		}
		pid = processes[pid].parent
	}
	return false
}
