package jara

import (
	"fmt"
	"sync"

	"krystof.liskovec/jara/internal/theme"
)

// menuPalette is the chat window's view of Jara's one palette
// (internal/theme), as "r;g;b" strings for SGR sequences. The launcher
// draws with the same colors, so opening a conversation keeps the app's
// look. green is the palette's Local color and brand its Accent: names the
// chat window's roles already use.
type menuPalette struct {
	canvas, surface, selection, text, muted, accent, green, brand string
	faint, border, remote, busy, warn, error                      string
}

var menuTerminalTheme struct {
	once    sync.Once
	palette menuPalette
}

func menuColors() menuPalette {
	if p, forced := theme.Forced(); forced {
		return menuPaletteOf(p)
	}
	background, err := terminalBackground()
	if err != nil {
		background = fallbackTerminalBackground
	}
	return menuColorsForBackground(background)
}

func menuColorsForBackground(background terminalRGB) menuPalette {
	return menuPaletteOf(theme.ForBackground(theme.RGB{R: background.r, G: background.g, B: background.b}))
}

func menuPaletteOf(p theme.Palette) menuPalette {
	return menuPalette{
		canvas: p.Background.SGR(), surface: p.Surface.SGR(), selection: p.Selection.SGR(),
		text: p.Text.SGR(), muted: p.Muted.SGR(), accent: p.Accent.SGR(), green: p.Local.SGR(), brand: p.Accent.SGR(),
		faint: p.Faint.SGR(), border: p.Border.SGR(), remote: p.Remote.SGR(), busy: p.Busy.SGR(),
		warn: p.Warn.SGR(), error: p.Error.SGR(),
	}
}

// Read the terminal once before entering raw menu mode. Nested menus share its palette.
func menuColorsForTerminal() menuPalette {
	if p, forced := theme.Forced(); forced {
		return menuPaletteOf(p)
	}
	menuTerminalTheme.once.Do(func() {
		background, err := menuTerminalBackground()
		if err != nil {
			background = fallbackTerminalBackground
		}
		menuTerminalTheme.palette = menuColorsForBackground(background)
	})
	return menuTerminalTheme.palette
}
func menuBrightness(color string) int {
	var r, g, b int
	if _, err := fmt.Sscanf(color, "%d;%d;%d", &r, &g, &b); err != nil {
		return 0
	}
	return (299*r + 587*g + 114*b) / 1000
}
func menuSelectionText(color string) string {
	if menuBrightness(color) > 115 {
		return "21;24;33"
	}
	return "244;246;255"
}

func menuFG(color string) string { return "\x1b[38;2;" + color + "m" }
func menuBG(color string) string { return "\x1b[48;2;" + color + "m" }
