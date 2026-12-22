package main

import (
	"strings"
	"testing"
)

func TestHelpFlagShowsTheCommandWithoutRunningIt(t *testing.T) {
	t.Setenv("JARA_MACHINE_HOME", t.TempDir()) // not joined: a command that ran would fail
	for _, command := range []string{"add", "update", "new", "open", "leave", "serve", "shell", "join", "auth", "worker"} {
		if err := run([]string{command, "--help"}); err != nil {
			t.Errorf("jara %s --help: %v", command, err)
		}
	}
	add := commandUsage("add")
	if !strings.HasPrefix(add, "  jara add [PATH]") || strings.Count(add, "\n") != 2 {
		t.Fatalf("add: %q", add)
	}
	if open := commandUsage("open"); strings.Count(open, "  jara open") != 2 {
		t.Fatalf("open: %q", open)
	}
	if commandUsage("nothing") != "" || helped([]string{"add", "folder"}) {
		t.Fatal("help for what did not ask for it")
	}
}
