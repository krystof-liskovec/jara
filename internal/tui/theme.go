// Package tui draws Jara's full-screen menus: a picker for any list of
// choices, and the launcher a phone or terminal opens on a host, with
// projects beside their conversations and where each one runs.
package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"krystof.liskovec/jara/internal/theme"
)

// Tone colors a badge or status by meaning rather than by hue.
type Tone int

const (
	ToneNone   Tone = iota
	ToneMuted       // saved, idle, informational
	ToneLocal       // runs on a device
	ToneRemote      // runs on the remote host
	ToneBusy        // a turn is running
	ToneWarn        // needs attention
	ToneAccent      // actions, such as starting something new
)

// Theme holds the launcher's colors, taken from the palette the chat
// window draws with too.
type Theme struct {
	Text, Muted, Faint, Border, Accent, Selection color.Color
	Local, Remote, Busy, Warn                     color.Color
}

func newTheme(p theme.Palette) Theme {
	return Theme{
		Text: p.Text, Muted: p.Muted, Faint: p.Faint, Border: p.Border, Accent: p.Accent, Selection: p.Selection,
		Local: p.Local, Remote: p.Remote, Busy: p.Busy, Warn: p.Warn,
	}
}

// backgroundTheme is the theme for a terminal background Bubble Tea read.
func backgroundTheme(c color.Color) Theme {
	r, g, b, _ := c.RGBA()
	return newTheme(theme.ForBackground(theme.RGB{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8)}))
}

func (t Theme) tone(tone Tone) color.Color {
	switch tone {
	case ToneMuted:
		return t.Muted
	case ToneLocal:
		return t.Local
	case ToneRemote:
		return t.Remote
	case ToneBusy:
		return t.Busy
	case ToneWarn:
		return t.Warn
	case ToneAccent:
		return t.Accent
	}
	return t.Text
}

func (t Theme) fg(c color.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }

func (t Theme) text() lipgloss.Style   { return t.fg(t.Text) }
func (t Theme) muted() lipgloss.Style  { return t.fg(t.Muted) }
func (t Theme) faint() lipgloss.Style  { return t.fg(t.Faint) }
func (t Theme) border() lipgloss.Style { return t.fg(t.Border) }
func (t Theme) accent() lipgloss.Style { return t.fg(t.Accent) }
func (t Theme) title() lipgloss.Style  { return t.fg(t.Text).Bold(true) }
func (t Theme) label() lipgloss.Style  { return t.fg(t.Faint).Bold(true) }
