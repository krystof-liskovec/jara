package jara

import (
	"strings"
	"testing"
)

func TestMenuAndLeftReturnToTheLauncher(t *testing.T) {
	t.Cleanup(func() { launcherBehind.Store(false) })
	// Without a launcher behind the window, /menu explains and Left opens
	// the recent sessions as before.
	term, wire := newTestChatTerminal(t)
	term.u.persistentSession = true
	if quit, err := term.u.line("/menu"); quit || err != nil || strings.Contains(wire.String(), "jara/detach") {
		t.Fatalf("/menu without a launcher: quit %v err %v wire %s", quit, err, wire.String())
	}
	if done := typeChatKeys(t, term, "\x1b[D"); done || strings.Contains(wire.String(), "jara/detach") {
		t.Fatalf("left without a launcher: done %v wire %s", done, wire.String())
	}

	launcherBehind.Store(true)
	// /menu leaves the session running, even during a turn.
	term, wire = newTestChatTerminal(t)
	term.u.persistentSession, term.u.busy, term.u.turn = true, true, "turn-1"
	if quit, err := term.u.line("/menu"); !quit || err != nil || !strings.Contains(wire.String(), `"jara/detach"`) {
		t.Fatalf("/menu: quit %v err %v wire %s", quit, err, wire.String())
	}
	// Left on an empty box does the same; with text typed it moves the cursor.
	term, wire = newTestChatTerminal(t)
	term.u.persistentSession = true
	if done := typeChatKeys(t, term, "ab\x1b[D"); done || term.editor.Text() != "ab" {
		t.Fatalf("left with text: done %v text %q", done, term.editor.Text())
	}
	term.editor.SetText("")
	if done := typeChatKeys(t, term, "\x1b[D"); !done || !strings.Contains(wire.String(), `"jara/detach"`) {
		t.Fatalf("left on an empty box: done %v wire %s", done, wire.String())
	}
}
