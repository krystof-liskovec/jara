package jara

import (
	"encoding/json"
	"os"
	"path/filepath"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/theme"
)

// The window's preferences outlive it: the theme, animations, Vim editing
// and alerts are this device's, kept in chat-settings.json, and every
// window opens with them. /settings and the commands change them.

type chatPrefs struct {
	Theme         string `json:"theme,omitempty"` // "dark" or "light"; "" follows the terminal
	ReducedMotion bool   `json:"reducedMotion,omitempty"`
	Vim           bool   `json:"vim,omitempty"`
	AlertsOff     bool   `json:"alertsOff,omitempty"`
}

func chatPrefsPath() string { return filepath.Join(fsutil.DataRoot(), "chat-settings.json") }

// loadChatPrefs reads the preferences; a missing or unreadable file gives
// the defaults.
func loadChatPrefs() chatPrefs {
	var prefs chatPrefs
	if data, err := os.ReadFile(chatPrefsPath()); err == nil {
		_ = json.Unmarshal(data, &prefs)
	}
	return prefs
}

func saveChatPrefs(prefs chatPrefs) error {
	data, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(chatPrefsPath()), 0700); err != nil {
		return err
	}
	return fsutil.ReplaceFile(chatPrefsPath(), append(data, '\n'))
}

// chatPaletteFor is the palette a theme preference draws with: a chosen
// one, else JARA_THEME's, else the terminal's background decides.
func chatPaletteFor(choice string) menuPalette {
	switch choice {
	case "dark":
		return menuPaletteOf(theme.Dark())
	case "light":
		return menuPaletteOf(theme.Light())
	}
	return menuColorsForTerminal()
}

// applyPrefs makes the window look and behave as the preferences say.
func (t *chatTerminal) applyPrefs(prefs chatPrefs) {
	t.palette = chatPaletteFor(prefs.Theme)
	t.motion = chatMotionEnabled() && !prefs.ReducedMotion
	t.u.alertsOff = prefs.AlertsOff
	if on := t.editor.vim != chatVimOff; on != prefs.Vim {
		t.editor.vimCommand(map[bool]string{true: "on", false: "off"}[prefs.Vim])
	}
	t.dirty = true
}

// currentPrefs reads the preferences from the window as it is now.
func (t *chatTerminal) currentPrefs() chatPrefs {
	prefs := t.u.prefs
	prefs.Vim, prefs.AlertsOff = t.editor.vim != chatVimOff, t.u.alertsOff
	return prefs
}

// savePrefsIfChanged keeps what a setting or command changed for the next
// window.
func (t *chatTerminal) savePrefsIfChanged() {
	prefs := t.currentPrefs()
	if prefs == t.u.prefs && !t.u.prefsChanged {
		return
	}
	t.u.prefs, t.u.prefsChanged = prefs, false
	t.applyPrefs(prefs)
	if err := saveChatPrefs(prefs); err != nil {
		t.transcript.append("system", "Could not save the settings: "+err.Error()+"\n")
	}
}
