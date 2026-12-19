package jara

import (
	"testing"

	"krystof.liskovec/jara/internal/theme"
)

func TestTerminalThemeUsesBackgroundWithVisibleCards(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("JARA_THEME", "")
	for _, background := range []string{"#05070a", "#262626", "#808080", "#c6c6c6", "#fafafa"} {
		t.Run(background, func(t *testing.T) {
			t.Setenv("JARA_TMUX_BACKGROUND", background)
			p := menuColors()
			if p.canvas == p.surface || p.surface == p.selection {
				t.Fatalf("invisible cards on %s: %+v", background, p)
			}
			if menuBrightness(p.canvas) == menuBrightness(p.surface) {
				t.Fatal("card has no luminance difference")
			}
		})
	}
}

// The chat window and the launcher draw with one palette, so opening a
// conversation keeps the app's colors.
func TestChatColorsComeFromTheSharedPalette(t *testing.T) {
	for _, background := range []terminalRGB{{30, 30, 30}, {250, 250, 250}} {
		p := menuColorsForBackground(background)
		shared := theme.ForBackground(theme.RGB{R: background.r, G: background.g, B: background.b})
		if p.canvas != shared.Background.SGR() || p.accent != shared.Accent.SGR() || p.green != shared.Local.SGR() ||
			p.text != shared.Text.SGR() || p.surface != shared.Surface.SGR() || p.remote != shared.Remote.SGR() {
			t.Fatalf("chat palette %+v differs from the shared one %+v", p, shared)
		}
	}
	t.Setenv("JARA_THEME", "light")
	if p := menuColorsForTerminal(); p.canvas != theme.Light().Background.SGR() || p.accent != theme.Light().Accent.SGR() {
		t.Fatalf("JARA_THEME=light: %+v", p)
	}
}
