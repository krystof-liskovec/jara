package jara

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// useChatDaemonData points Jara's data root at a short temporary directory.
func useChatDaemonData(t *testing.T) string {
	t.Helper()
	root := shortTempDir(t)
	t.Setenv("JARA_DATA", root)
	return root
}

func chatDaemonTestPaths(t *testing.T, id string) chatDaemonPaths {
	t.Helper()
	paths, err := chatDaemonPathSet(id)
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// registerChatDaemon records the current test process as a live daemon.
func registerChatDaemon(t *testing.T, id string, state chatDaemonState) chatDaemonPaths {
	t.Helper()
	paths := chatDaemonTestPaths(t, id)
	if err := os.WriteFile(paths.pid, []byte(strconv.Itoa(os.Getpid())+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	state.WorkspaceID, state.PID = id, os.Getpid()
	if err := writeChatDaemonState(paths, state); err != nil {
		t.Fatal(err)
	}
	return paths
}

func exitedPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func TestChatDaemonPathSetValidatesLocation(t *testing.T) {
	root := useChatDaemonData(t)
	if _, err := chatDaemonPathSet("../escape"); err == nil {
		t.Fatal("invalid workspace ID accepted")
	}
	paths := chatDaemonTestPaths(t, "w-1")
	base := filepath.Join(root, "chat", "w-1")
	if paths.socket != base+".sock" || paths.state != base+".json" || paths.schedules != base+".schedules.json" || paths.crunch != base+".crunch.json" || paths.pid != base+".pid" || paths.start != base+".start" || paths.log != base+".log" {
		t.Fatalf("paths = %+v", paths)
	}
	if info, err := os.Stat(filepath.Join(root, "chat")); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("chat directory = %v %v", info, err)
	}
	t.Setenv("JARA_DATA", filepath.Join(root, strings.Repeat("d", 40)))
	if _, err := chatDaemonPathSet(strings.Repeat("a", 64)); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("overlong socket path = %v", err)
	}

	unsafe := shortTempDir(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(unsafe, "chat")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARA_DATA", unsafe)
	if _, err := chatDaemonPathSet("w-1"); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("symlinked chat directory = %v", err)
	}
}

func TestChatDaemonPIDIgnoresStaleRecords(t *testing.T) {
	useChatDaemonData(t)
	paths := chatDaemonTestPaths(t, "w-1")
	if chatDaemonPID(paths) != 0 {
		t.Fatal("missing pid file reported a daemon")
	}
	for _, content := range []string{"garbage", "1", strconv.Itoa(exitedPID(t))} {
		if err := os.WriteFile(paths.pid, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if chatDaemonPID(paths) != 0 {
			t.Fatalf("pid %q reported a daemon", content)
		}
		if _, err := os.Stat(paths.pid); !os.IsNotExist(err) {
			t.Fatalf("stale pid %q was kept", content)
		}
	}
	registerChatDaemon(t, "w-1", chatDaemonState{})
	if chatDaemonPID(paths) != os.Getpid() || !chatDaemonRunning("w-1") {
		t.Fatal("live daemon not detected")
	}
	if chatDaemonRunning("w-2") || chatDaemonRunning("bad/id") {
		t.Fatal("unregistered workspace reported running")
	}

	removeChatDaemonPID(paths, os.Getpid()+1)
	if _, err := os.Stat(paths.pid); err != nil {
		t.Fatal("another process's pid file was removed")
	}
	removeChatDaemonPID(paths, os.Getpid())
	if _, err := os.Stat(paths.pid); !os.IsNotExist(err) {
		t.Fatal("own pid file was kept")
	}
}

func TestReadChatDaemonStateRequiresMatchingProcess(t *testing.T) {
	useChatDaemonData(t)
	if _, ok := readChatDaemonState("bad/id"); ok {
		t.Fatal("invalid ID returned state")
	}
	paths := registerChatDaemon(t, "w-1", chatDaemonState{Conversation: "th", ActiveTurn: true})
	state, ok := readChatDaemonState("w-1")
	if !ok || state.Conversation != "th" || !state.ActiveTurn {
		t.Fatalf("state = %+v %v", state, ok)
	}
	for _, mutate := range []func(*chatDaemonState){
		func(s *chatDaemonState) { s.WorkspaceID = "w-other" },
		func(s *chatDaemonState) { s.PID++ },
	} {
		changed := state
		mutate(&changed)
		if err := writeChatDaemonState(paths, changed); err != nil {
			t.Fatal(err)
		}
		if _, ok := readChatDaemonState("w-1"); ok {
			t.Fatalf("mismatched state accepted: %+v", changed)
		}
	}
	if err := os.WriteFile(paths.state, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := readChatDaemonState("w-1"); ok {
		t.Fatal("corrupt state accepted")
	}
}
