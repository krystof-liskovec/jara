package jara

import (
	"testing"
	"time"
)

func stubTerminals(t *testing.T, terminals map[int]string, lastInput map[string]time.Time) {
	t.Helper()
	oldTerminal, oldInput := terminalOfProcess, terminalLastInput
	t.Cleanup(func() { terminalOfProcess, terminalLastInput = oldTerminal, oldInput })
	terminalOfProcess = func(pid int) string { return terminals[pid] }
	terminalLastInput = func(terminal string) (time.Time, bool) {
		at, ok := lastInput[terminal]
		return at, ok
	}
}

// A Termius-style connection: listener 10, connection 20 (root), user sshd
// 21, then the programs it runs.
func sshConnectionProcesses(programs map[int]processInfo) map[int]processInfo {
	processes := map[int]processInfo{
		10: {parent: 1, sshd: true, command: "sshd: /usr/sbin/sshd -D [listener]"},
		20: {parent: 10, sshd: true, command: "sshd: alice [priv]"},
		21: {parent: 20, sshd: true, command: "sshd: alice@pts/3"},
	}
	for pid, process := range programs {
		processes[pid] = process
	}
	return processes
}

func TestIdleSSHConnection(t *testing.T) {
	now := time.Now()
	terminals := map[int]string{30: "/dev/pts/3", 31: "/dev/pts/3", 32: "/dev/pts/3", 33: "/dev/pts/3"}
	jaraClient := map[int]processInfo{
		30: {parent: 21, command: "jara connect"},
		31: {parent: 30, command: "jara"},
		32: {parent: 31, command: "codex app-server"},
	}
	cases := []struct {
		name     string
		programs map[int]processInfo
		typed    time.Duration
		idle     bool
	}{
		{"idle Jara client and its agents", jaraClient, 3 * time.Minute, true},
		{"Jara client typed in recently", jaraClient, 30 * time.Second, false},
		{"idle shell prompt", map[int]processInfo{30: {parent: 21, command: "-bash"}}, 5 * time.Minute, true},
		{"Jara started from a shell", map[int]processInfo{30: {parent: 21, command: "-bash"}, 31: {parent: 30, command: "jara"}}, 5 * time.Minute, true},
		{"editor in a shell", map[int]processInfo{30: {parent: 21, command: "-bash"}, 33: {parent: 30, command: "vim"}}, time.Hour, false},
		{"build in a shell", map[int]processInfo{30: {parent: 21, command: "-bash"}, 33: {parent: 30, command: "make test"}}, time.Hour, false},
	}
	for _, c := range cases {
		stubTerminals(t, terminals, map[string]time.Time{"/dev/pts/3": now.Add(-c.typed)})
		if got := idleSSHConnection(20, sshConnectionProcesses(c.programs), now); got != c.idle {
			t.Errorf("%s: idle = %v, want %v", c.name, got, c.idle)
		}
	}
	// Without a terminal (a command over SSH) nothing counts as idle.
	stubTerminals(t, map[int]string{}, map[string]time.Time{})
	if idleSSHConnection(20, sshConnectionProcesses(map[int]processInfo{30: {parent: 21, command: "-bash"}}), now) {
		t.Error("a connection without a terminal counted as idle")
	}
}

func TestStoppableClientsByMode(t *testing.T) {
	now := time.Now()
	stubTerminals(t, map[int]string{40: "/dev/pts/1", 41: "/dev/pts/2"},
		map[string]time.Time{"/dev/pts/1": now.Add(-5 * time.Minute), "/dev/pts/2": now.Add(-10 * time.Second)})
	idleOnly := chatDaemonState{AttachedClients: 2, ReconnectingClients: 1, ClientPIDs: []int{40}}
	busyTyping := chatDaemonState{AttachedClients: 2, ReconnectingClients: 1, ClientPIDs: []int{41}}
	if stoppableClients(idleOnly, chatStopHandoff) || stoppableClients(idleOnly, chatStopSuspend) {
		t.Fatal("handoffs and device takeovers must keep idle terminal clients")
	}
	if !stoppableClients(idleOnly, chatStopUpdate) {
		t.Fatal("an update should let an idle terminal client go")
	}
	if stoppableClients(busyTyping, chatStopUpdate) {
		t.Fatal("a client typed in recently must defer the update")
	}
}

func TestIdleShellProgram(t *testing.T) {
	for command, want := range map[string]bool{"-bash": true, "/bin/zsh": true, "sh -c": true, "vim notes": false, "": false, "jara": false} {
		if idleShellProgram(command) != want {
			t.Errorf("%q = %v", command, !want)
		}
	}
}
