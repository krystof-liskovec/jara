package jara

import (
	"testing"
)

func TestTerminalBackgroundAcceptsConfiguredColor(t *testing.T) {
	t.Setenv("JARA_TMUX_BACKGROUND", "#f5f5f5")
	got, err := terminalBackground()
	if err != nil {
		t.Fatal(err)
	}
	if got.hex() != "#f5f5f5" || got.foreground() != (terminalRGB{32, 32, 32}) {
		t.Fatalf("unexpected colors: background %s foreground %v", got.hex(), got.foreground())
	}
}

func TestTerminalBackgroundRejectsMalformedColor(t *testing.T) {
	t.Setenv("JARA_TMUX_BACKGROUND", "#zzzzzz")
	if _, err := terminalBackground(); err == nil {
		t.Fatal("malformed color was accepted")
	}
}

func TestParseOSCBackgroundResponses(t *testing.T) {
	for _, response := range []string{
		"\x1b]11;rgb:1212/3434/5656\x07",
		"\x1b]11;rgb:12/34/56\x1b\\",
	} {
		got, ok := parseOSCBackground([]byte(response))
		if !ok || got.hex() != "#123456" {
			t.Fatalf("parse %q = %s, %t", response, got.hex(), ok)
		}
	}
	if _, ok := parseOSCBackground([]byte("\x1b]11;rgb:12/34/56")); ok {
		t.Fatal("accepted incomplete OSC response")
	}
}
