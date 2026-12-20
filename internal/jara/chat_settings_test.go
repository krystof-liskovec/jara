package jara

import (
	"bytes"
	"strings"
	"testing"
)

// chooseSetting selects the named setting in the open menu and presses Enter.
func chooseSetting(t *testing.T, term *chatTerminal, name string) {
	t.Helper()
	for index, setting := range chatSettings {
		if setting.name == name {
			term.picker.selected = index
			typeChatKeys(t, term, "\r")
			return
		}
	}
	t.Fatalf("no setting %q", name)
}

func TestSettingsMenuSwitchesAndOpensMenus(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	u := term.u
	typeChatKeys(t, term, "/settings\r")
	if got := pickerRows(term); !strings.Contains(got, ">Auto mode · on") || !strings.Contains(got, "Vim editing · off") ||
		!strings.Contains(got, "Theme · auto") || !strings.Contains(got, "Animations · on") {
		t.Fatalf("/settings lists the switches: %s", got)
	}
	chooseSetting(t, term, "Auto mode")
	if !u.manualApprovals || !strings.Contains(pickerRows(term), "Auto mode · off") {
		t.Fatalf("Enter switches auto mode off and the menu stays: %s", pickerRows(term))
	}
	chooseSetting(t, term, "Vim editing")
	if term.editor.vim == chatVimOff {
		t.Fatal("Enter switches Vim editing on")
	}
	chooseSetting(t, term, "Bottom bar…")
	if term.picker.kind != "statusline" {
		t.Fatalf("the bottom bar opens its menu: %q", term.picker.kind)
	}
	term.picker.close()
	typeChatKeys(t, term, "/settings\r")
	chooseSetting(t, term, "Default model…")
	if term.picker.kind != "default" && u.pickerRequested != "default" {
		t.Fatalf("the default model opens its menu: %q %q", term.picker.kind, u.pickerRequested)
	}
}

func TestSettingsAreKeptForTheNextWindow(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	typeChatKeys(t, term, "/settings\r")
	chooseSetting(t, term, "Theme")       // auto → dark
	chooseSetting(t, term, "Animations")  // off
	chooseSetting(t, term, "Vim editing") // on
	chooseSetting(t, term, "Alerts")      // off
	if term.motion || term.palette != chatPaletteFor("dark") || !strings.Contains(pickerRows(term), "Theme · dark") {
		t.Fatalf("applied at once: motion %v, rows %s", term.motion, pickerRows(term))
	}
	if saved := loadChatPrefs(); saved != (chatPrefs{Theme: "dark", ReducedMotion: true, Vim: true, AlertsOff: true}) {
		t.Fatalf("saved %+v", saved)
	}
	next := newChatTerminal(newChatCommandTestUI(&bytes.Buffer{}, &bytes.Buffer{}), term.output)
	if next.motion || next.editor.vim == chatVimOff || !next.u.alertsOff || next.palette != chatPaletteFor("dark") {
		t.Fatalf("the next window opens with them: motion %v vim %v alerts off %v", next.motion, next.editor.vim, next.u.alertsOff)
	}
}
