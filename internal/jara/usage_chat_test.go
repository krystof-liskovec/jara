//go:build linux || darwin

package jara

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChatUsageListsEveryPlace(t *testing.T) {
	t.Setenv("JARA_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("JARA_DATA", t.TempDir())
	t.Setenv("JARA_CODEX_BIN", "/nonexistent/codex")
	t.Setenv("JARA_CLAUDE_BIN", "/nonexistent/claude")
	t.Setenv("PATH", t.TempDir()) // no agents and no ssh: the remote is unreachable
	if err := saveConfig(Config{Remotes: map[string]Remote{"work": {Host: "work.example"}}}); err != nil {
		t.Fatal(err)
	}
	term, _ := newTestChatTerminal(t)
	if _, err := term.u.line("/usage"); err != nil {
		t.Fatal(err)
	}
	select {
	case text := <-term.u.backgroundRuns:
		term.u.acceptChatBackground(text)
	case <-time.After(5 * time.Second):
		t.Fatal("/usage never finished")
	}
	screen := plainChatScreen(term.frame(140, 40, time.Now()))
	if !strings.Contains(screen, "Usage limits") || !strings.Contains(screen, "work · unreachable") || strings.Contains(screen, "This device") {
		t.Fatalf("%s", screen)
	}
	if _, err := term.u.line("/usage nowhere"); err != nil || term.u.backgroundRuns != nil {
		t.Fatalf("an unknown remote ran: %v", err)
	}
}
