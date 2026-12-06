//go:build linux

package jara

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeDaemonForReload answers pings on the daemon socket with the PID in pid,
// and installs a service file so reload treats the daemon as installed.
func fakeDaemonForReload(t *testing.T) (pid *atomic.Int64, restarts *atomic.Int64) {
	t.Helper()
	dir := shortTempDir(t)
	t.Setenv("JARA_DATA", filepath.Join(dir, "d"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "c"))
	file, err := daemonServiceFile()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, []byte("[Service]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(daemonDir(), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", daemonSocketPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	pid, restarts = &atomic.Int64{}, &atomic.Int64{}
	pid.Store(100)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = bufio.NewReader(conn).ReadBytes('\n')
			_ = json.NewEncoder(conn).Encode(daemonMessage{Version: "new", PID: int(pid.Load())})
			conn.Close()
		}
	}()
	previous := restartDaemonService
	restartDaemonService = func() error {
		restarts.Add(1)
		pid.Add(1)
		return nil
	}
	t.Cleanup(func() { restartDaemonService = previous })
	return pid, restarts
}

func TestDaemonReloadRestartsAnIdleDaemon(t *testing.T) {
	_, restarts := fakeDaemonForReload(t)
	out, err := captureStdout(t, reloadDaemon)
	if err != nil || restarts.Load() != 1 || !strings.Contains(out, "Restarted the Jara daemon on new") {
		t.Fatalf("reload: err %v, %d restarts, output %q", err, restarts.Load(), out)
	}
}

func TestDaemonReloadWaitsForBusyWorkspaces(t *testing.T) {
	_, restarts := fakeDaemonForReload(t)
	locks := filepath.Join(os.Getenv("JARA_DATA"), "workspaces")
	if err := os.MkdirAll(filepath.Join(locks, "w-0123456789abcdef.lock"), 0700); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, reloadDaemon)
	if err != nil || restarts.Load() != 0 || !strings.Contains(out, "until its sessions are idle") || !strings.Contains(out, "w-0123456789abcdef") {
		t.Fatalf("reload while busy: err %v, %d restarts, output %q", err, restarts.Load(), out)
	}
}

func TestDaemonReloadWithoutAnInstalledDaemon(t *testing.T) {
	dir := shortTempDir(t)
	t.Setenv("JARA_DATA", filepath.Join(dir, "d"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "c"))
	out, err := captureStdout(t, reloadDaemon)
	if err != nil || !strings.Contains(out, "No Jara daemon is installed") {
		t.Fatalf("reload without a daemon: err %v, output %q", err, out)
	}
}
