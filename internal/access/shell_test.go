package access

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"krystof.liskovec/jara/internal/wire"
)

func TestServeShellMarksTerminalRemote(t *testing.T) {
	dir := t.TempDir()
	shell := filepath.Join(dir, "shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nprintf %s \"$"+RemoteTerminalEnv+"\" > remote\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv(RemoteTerminalEnv, "")
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	go func() { _, _ = io.Copy(io.Discard, client) }()
	if err := ServeShell(server, wire.ShellHeader{}, dir); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "remote")); err != nil || string(got) != "1" {
		t.Fatalf("remote marker %q: %v", got, err)
	}
}
