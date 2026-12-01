// Package tui draws Jara's full-screen menus: a picker for any list of
// choices, and the launcher a phone or terminal opens on a host, with
// projects beside their conversations and where each one runs.
package tui

import (
	"image/color"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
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

// Theme holds the styles of one palette.
type Theme struct {
	dark bool

	Text, Muted, Faint, Border, Accent, Selection color.Color
	Local, Remote, Busy, Warn                     color.Color
}

func newTheme(dark bool) Theme {
	if dark {
		return Theme{dark: true,
			Text: lipgloss.Color("#E4E4E7"), Muted: lipgloss.Color("#9198A1"), Faint: lipgloss.Color("#5C636E"),
			Border: lipgloss.Color("#3A3F47"), Accent: lipgloss.Color("#F5A742"), Selection: lipgloss.Color("#262A31"),
			Local: lipgloss.Color("#7FD88F"), Remote: lipgloss.Color("#7AA2F7"), Busy: lipgloss.Color("#F5A742"), Warn: lipgloss.Color("#F7768E"),
		}
	}
	return Theme{
		Text: lipgloss.Color("#1F2328"), Muted: lipgloss.Color("#59636E"), Faint: lipgloss.Color("#8C959F"),
		Border: lipgloss.Color("#D0D7DE"), Accent: lipgloss.Color("#BC4C00"), Selection: lipgloss.Color("#EEF1F4"),
		Local: lipgloss.Color("#1A7F37"), Remote: lipgloss.Color("#0969DA"), Busy: lipgloss.Color("#BC4C00"), Warn: lipgloss.Color("#CF222E"),
	}
}

// forcedTheme reports a palette chosen with JARA_THEME, overriding the
// terminal's background.
func forcedTheme() (dark, forced bool) {
	switch strings.ToLower(os.Getenv("JARA_THEME")) {
	case "light":
		return false, true
	case "dark":
		return true, true
	}
	return true, false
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
