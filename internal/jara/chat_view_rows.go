package jara

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// chatSearchView is what the transcript search shows: the query, every
// match highlighted, the current one (a transcript row and the byte column
// in its text) more strongly, and its number counted from the newest.
type chatSearchView struct {
	Active        bool
	Query         string
	Row, Column   int // the current match; Row is -1 when nothing matches
	Number, Count int
}

// chatSearchMarker starts the search box's line in place of the prompt.
const chatSearchMarker = "⌕"

// chatSearchBorderLabel says where the search is and which keys move it.
func chatSearchBorderLabel(search chatSearchView, width int) string {
	count := "no matches"
	switch {
	case search.Query == "":
		count = "type to search"
	case search.Count > 0:
		count = strconv.Itoa(search.Number) + "/" + strconv.Itoa(search.Count)
	}
	for _, label := range []string{
		count + " · Enter older · Shift+Enter newer · Esc close",
		count + " · Enter older · Esc close",
		count + " · Esc",
		count,
	} {
		if uniseg.StringWidth(label)+6 <= width {
			return " " + label + " "
		}
	}
	return ""
}

// chatSearchMatches returns the byte offsets in text where query starts,
// ignoring case.
func chatSearchMatches(text, query string) []int {
	if query == "" || len(query) > len(text) {
		return nil
	}
	var found []int
	for index := 0; index+len(query) <= len(text); {
		if strings.EqualFold(text[index:index+len(query)], query) {
			found = append(found, index)
			index += len(query)
			continue
		}
		_, size := utf8.DecodeRuneInString(text[index:])
		index += size
	}
	return found
}

// paintChatTranscriptRow paints transcript row index: rows from before a
// reconnect dimmed, search matches highlighted, and others as usual.
func paintChatTranscriptRow(line chatViewLine, index, staleRows int, search *chatSearchView, width int, palette menuPalette, color bool) string {
	if index < staleRows && line.kind != "blank" {
		return paintChatFittedLine(fitChatView(" "+line.text, width), "stale", "", false, width, palette, color)
	}
	if search.Active && search.Query != "" && line.text != "" {
		if matches := chatSearchMatches(line.text, search.Query); len(matches) > 0 {
			current := -1
			if index == search.Row {
				current = search.Column
			}
			return paintChatSearchRow(" ", line, matches, len(search.Query), current, width, palette, color)
		}
	}
	return paintChatTranscriptLine(" ", line, width, palette, color)
}

// paintChatSearchRow paints a row with its matches on the selection color
// and the current match on the accent color.
func paintChatSearchRow(lead string, line chatViewLine, matches []int, length, current, width int, palette menuPalette, color bool) string {
	text := fitChatView(lead+line.text, width)
	if !color || !chatColorAllowed() {
		return paintChatFittedLine(text, line.kind, line.role, false, width, palette, false)
	}
	bg, fg, bold := chatViewLineStyle(line.kind, line.role, false, palette)
	normal := "\x1b[22m" + menuBG(bg) + menuFG(fg) + bold
	var b strings.Builder
	b.WriteString(normal)
	at := 0
	for _, match := range matches {
		from, to := len(lead)+match, len(lead)+match+length
		if to > len(text) {
			break // cut off by the ellipsis
		}
		highlight := palette.selection
		if match == current {
			highlight = palette.accent
		}
		b.WriteString(text[at:from] + menuBG(highlight) + menuFG(menuSelectionText(highlight)) + "\x1b[1m" + text[from:to] + normal)
		at = to
	}
	b.WriteString(text[at:] + strings.Repeat(" ", max(0, width-uniseg.StringWidth(text))) + "\x1b[0m")
	return b.String()
}

// paintChatNewBelow pins "↓ 12 new lines · End to follow" over the last
// transcript row while the window is scrolled back; a tap follows.
func paintChatNewBelow(frame *chatFrame, row, lines int, narrow bool, width int, palette menuPalette, color bool) {
	noun := " new lines"
	if lines == 1 {
		noun = " new line"
	}
	label := "↓ " + strconv.Itoa(lines) + noun + " · End to follow"
	if narrow {
		label = "↓ " + strconv.Itoa(lines) + noun + " · tap to follow"
	}
	label = " " + fitChatView(label, width-4) + " "
	frame.Lines[row] = paintChatFittedLine(fitChatView(centerChatViewText(label, width), width), "new-below", "", false, width, palette, color)
	frame.Targets = append(frame.Targets, chatTapTarget{row: row, from: 0, to: width, action: "follow"})
}
