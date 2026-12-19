package jara

import (
	"os"
	"strings"

	"github.com/rivo/uniseg"
	"krystof.liskovec/jara/internal/textutil"
)

// The header row names the conversation and says where it runs, like an
// app's title bar: "jara › workspace   ● jellyfish · Codex · connected".
// The dot shows the connection: green while connected, the accent color
// while connecting or reconnecting, and red once a reconnect has failed.
// Short phone screens have no room for the row; the dot and machine then
// ride in the input's bottom border with the other controls.

// Connection states the header shows.
const (
	chatLinkConnected    = "connected"
	chatLinkConnecting   = "connecting"
	chatLinkReconnecting = "reconnecting"
	chatLinkOffline      = "offline"
)

// chatHeader is what the header row shows; the machine is the model's
// ControlHost.
type chatHeader struct {
	Title    string // the workspace
	Provider string // Codex or Claude Code
	Link     string // one of the chatLink states; "" leaves the header out
}

// chatHeaderDot is the connection glyph, which taps open the menu of places.
const chatHeaderDot = "●"

// chatHeaderRow is the header laid out: lead, title and right fill the
// row's width between them, with gap spaces before right.
type chatHeaderRow struct {
	lead, title, right string
	gap                int
	place              string // the dot and machine, which taps open the places
}

func (r chatHeaderRow) text() string {
	return r.lead + r.title + strings.Repeat(" ", r.gap) + r.right
}

// chatHeaderLayout lays the header out in width cells, dropping the
// provider and then the state's words when the title needs the room.
func chatHeaderLayout(header chatHeader, machine string, width int) chatHeaderRow {
	title := textutil.SanitizeText(header.Title)
	if title == "" {
		title = "conversation"
	}
	machine = textutil.SanitizeText(machine)
	if machine == "" {
		machine = "this device"
	}
	place := chatHeaderDot + " " + machine
	state := header.Link
	if state == chatLinkConnected && width < 100 {
		state = "" // the green dot says it; words only for trouble
	}
	parts := []string{place, textutil.SanitizeText(header.Provider), state}
	row := chatHeaderRow{lead: " jara › ", place: place}
	for _, drop := range []int{-1, 1, 2} {
		if drop >= 0 {
			parts[drop] = ""
		}
		kept := make([]string, 0, len(parts))
		for _, part := range parts {
			if part != "" {
				kept = append(kept, part)
			}
		}
		row.right = strings.Join(kept, " · ") + " "
		if uniseg.StringWidth(row.lead+title+row.right)+2 <= width {
			break
		}
	}
	room := width - uniseg.StringWidth(row.lead+row.right) - 2
	if room < 6 {
		row.lead = " "
		room = width - uniseg.StringWidth(row.lead+row.right) - 2
	}
	if room < 1 {
		row.right = fitChatView(row.right, max(0, width-2))
		room = 0
	}
	row.title = fitChatView(title, max(0, room))
	row.gap = max(0, width-uniseg.StringWidth(row.lead+row.title+row.right))
	return row
}

// chatLinkColor is the dot's color for a connection state.
func chatLinkColor(link string, palette menuPalette) string {
	switch link {
	case chatLinkConnected:
		return palette.green
	case chatLinkOffline:
		_, _, red := chatDiffColors(palette)
		return red
	}
	return palette.accent
}

// paintChatHeader paints the header row on the surface color: the app name
// and place muted, the title bold, and the dot in the connection's color.
func paintChatHeader(row chatHeaderRow, link string, width int, palette menuPalette, color bool) string {
	if !color || !chatColorAllowed() {
		return paintChatViewLine(row.text(), "header", "", false, width, palette, false)
	}
	right := row.right
	if before, after, ok := strings.Cut(right, chatHeaderDot); ok {
		right = before + menuFG(chatLinkColor(link, palette)) + chatHeaderDot + menuFG(palette.muted) + after
	}
	padding := strings.Repeat(" ", max(0, width-uniseg.StringWidth(row.text())))
	return menuBG(palette.surface) + menuFG(palette.muted) + row.lead + menuFG(palette.text) + "\x1b[1m" + row.title + "\x1b[22m" +
		menuFG(palette.muted) + strings.Repeat(" ", row.gap) + right + padding + "\x1b[0m"
}

// chatColorAllowed reports whether the environment allows color.
func chatColorAllowed() bool {
	return os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}

// colorChatBorderDot colors the connection dot inside a painted input
// border, where it rides on short screens.
func colorChatBorderDot(painted, place string, link string, palette menuPalette, color bool) string {
	if !color || place == "" || !chatColorAllowed() {
		return painted
	}
	_, fg, bold := chatViewLineStyle("composer-border", "", false, palette)
	return strings.Replace(painted, place, menuFG(chatLinkColor(link, palette))+chatHeaderDot+menuFG(fg)+bold+strings.TrimPrefix(place, chatHeaderDot), 1)
}

// chatKeyHints are the keys the controls row reminds of, most useful first;
// as many as fit show.
var chatKeyHints = []string{"/ commands", "F1 help", "Ctrl+F find", "PgUp scroll", "↑ history"}

// chatPhoneHints fit phones, which lack function keys.
var chatPhoneHints = []string{"/help"}

// chatHintText joins the hints that fit in room cells.
func chatHintText(hints []string, room int) string {
	text := ""
	for _, hint := range hints {
		next := hint
		if text != "" {
			next = text + " · " + hint
		}
		if uniseg.StringWidth(next) > room {
			break
		}
		text = next
	}
	return text
}

// joinChatRight puts right at the end of a line of width cells, after left,
// when both fit with a gap; otherwise it returns left.
func joinChatRight(left, right string, width int) string {
	if right == "" {
		return left
	}
	gap := width - uniseg.StringWidth(left) - uniseg.StringWidth(right)
	if gap < 3 {
		return left
	}
	return left + strings.Repeat(" ", gap) + right
}
