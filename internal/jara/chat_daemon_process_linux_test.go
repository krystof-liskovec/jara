//go:build linux

package jara

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
)

// A PID file that outlived its daemon (reboot, container restart) may name
// an unrelated live process; it must not keep the session looking alive.
func TestChatDaemonPIDIgnoresReusedPIDs(t *testing.T) {
	useChatDaemonData(t)
	paths := chatDaemonTestPaths(t, "w-reused")
	other := exec.Command("sleep", "30")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	if chatProcessExists(other.Process.Pid) {
		t.Fatal("an unrelated process counted as a Jara process")
	}
	if !chatProcessExists(os.Getpid()) {
		t.Fatal("this Jara process did not count as alive")
	}
	if err := os.WriteFile(paths.pid, []byte(strconv.Itoa(other.Process.Pid)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if pid := chatDaemonPID(paths); pid != 0 {
		t.Fatalf("reused PID reported as daemon %d", pid)
	}
}
