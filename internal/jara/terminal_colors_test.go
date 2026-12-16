package jara

import (
	"fmt"
	"testing"
)

func TestTerminalBackgroundAcceptsConfiguredColor(t *testing.T) {
	t.Setenv("JARA_TERMINAL_BACKGROUND", "#f5f5f5")
	got, err := terminalBackground()
	if err != nil {
		t.Fatal(err)
	}
	if hexColor(got) != "#f5f5f5" || got.foreground() != (terminalRGB{32, 32, 32}) {
		t.Fatalf("unexpected colors: background %s foreground %v", hexColor(got), got.foreground())
	}
}

func TestTerminalBackgroundRejectsMalformedColor(t *testing.T) {
	t.Setenv("JARA_TERMINAL_BACKGROUND", "#zzzzzz")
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
		if !ok || hexColor(got) != "#123456" {
			t.Fatalf("parse %q = %s, %t", response, hexColor(got), ok)
		}
	}
	if _, ok := parseOSCBackground([]byte("\x1b]11;rgb:12/34/56")); ok {
		t.Fatal("accepted incomplete OSC response")
	}
}

func hexColor(c terminalRGB) string { return fmt.Sprintf("#%02x%02x%02x", c.r, c.g, c.b) }
