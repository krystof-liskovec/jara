//go:build linux || darwin

package jara

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChatShowsEachHostsCodexCode(t *testing.T) {
	c, _ := fakeCodexHosts(t)
	t.Setenv("JARA_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	if err := saveConfig(c); err != nil {
		t.Fatal(err)
	}
	term, _ := newTestChatTerminal(t)
	term.u.c = offlineChatConnection()
	if _, err := term.u.line("/login codex device everywhere"); err != nil || term.u.login.stopEverywhere == nil {
		t.Fatalf("start: %v", err)
	}
	for deadline := time.After(10 * time.Second); term.u.backgroundRuns != nil; {
		select {
		case note := <-term.u.backgroundRuns:
			term.u.acceptChatBackground(note)
		case <-deadline:
			t.Fatal("never finished")
		}
	}
	screen := plainChatScreen(term.frame(160, 60, time.Now()))
	for _, want := range []string{"Codex on This device (1 of 3)", "CODE-local", "Codex on work (2 of 3)", "Codex sign-in", "work: signed in as me@example.com", "backup: not signed in"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("missing %q:\n%s", want, screen)
		}
	}
	if term.u.login.stopEverywhere != nil {
		t.Fatal("the stop stayed armed")
	}
}
