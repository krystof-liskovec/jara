package jara

import (
	"strings"
	"testing"
)

func TestBareCrunchOpensItsActions(t *testing.T) {
	term, wire := newTestChatTerminal(t)
	term.u.persistentSession = true
	typeChatKeys(t, term, "/crunch\r")
	if got := pickerRows(term); !strings.HasPrefix(got, "crunch|>Status|Stop") {
		t.Fatalf("/crunch opens its actions: %s", got)
	}
	wire.Reset()
	typeChatKeys(t, term, "\r")
	if term.picker.active() || !strings.Contains(wire.String(), `"jara/crunch/status"`) {
		t.Fatalf("Status runs /crunch status: %s", wire.String())
	}
}

func TestExitExplainsTheWaysToLeave(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	typeChatKeys(t, term, "/exit\r")
	got := pickerRows(term)
	for _, label := range []string{"Back to the launcher", "Detach", "Quit", "Stop the session"} {
		if !strings.Contains(got, label) {
			t.Fatalf("/exit lists %q: %s", label, got)
		}
	}
}
