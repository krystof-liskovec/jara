package jara

import "testing"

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
