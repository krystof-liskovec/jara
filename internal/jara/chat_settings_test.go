package jara

import (
	"strings"
	"testing"
)

func TestSettingsMenuSwitchesAndOpensTheBar(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	u := term.u
	typeChatKeys(t, term, "/settings\r")
	if got := pickerRows(term); !strings.Contains(got, ">Auto mode · on") || !strings.Contains(got, "Vim editing · off") {
		t.Fatalf("/settings lists the switches: %s", got)
	}
	typeChatKeys(t, term, "\r")
	if !u.manualApprovals || !strings.Contains(pickerRows(term), ">Auto mode · off") {
		t.Fatalf("Enter switches auto mode off and the menu stays: %s", pickerRows(term))
	}
	typeChatKeys(t, term, "\x1b[B\x1b[B\r") // Vim editing
	if term.editor.vim == chatVimOff {
		t.Fatal("Enter switches Vim editing on")
	}
	for range chatSettings {
		typeChatKeys(t, term, "\x1b[B")
	}
	typeChatKeys(t, term, "\r") // Bottom bar…
	if term.picker.kind != "statusline" {
		t.Fatalf("the bottom bar opens its menu: %q", term.picker.kind)
	}
}
