package jara

import (
	"strconv"
	"strings"

	"github.com/rivo/uniseg"
)

// The help panel covers the conversation while it is open, in the look of
// the menus above the input box: commands and keys by topic, filtered by
// what is typed. Enter or a tap puts the chosen command in the input box;
// Escape, the ✕ or a tap outside closes it.

// chatHelpView is the open panel: its rows after filtering and the chosen
// entry, an index into Rows.
type chatHelpView struct {
	Filter   string
	Rows     []chatHelpRow
	Selected int
}

// chatHelpRow is a topic heading or one command or key.
type chatHelpRow struct {
	Heading    string
	Key, About string
	Insert     string // what choosing it puts in the input box; "" for keys
}

// chatHelpLine is one painted row of the panel's body.
type chatHelpLine struct {
	text  string
	kind  string // "help-heading", "help-entry", "help-more" or "help-blank"
	entry int    // the row of Rows it shows, or -1
}

// chatHelpLines lays the rows out inside inner cells: keys in a column,
// their descriptions beside them, wrapped below on narrow panels.
func chatHelpLines(rows []chatHelpRow, inner int) []chatHelpLine {
	keyWidth := 0
	for _, row := range rows {
		keyWidth = max(keyWidth, uniseg.StringWidth(row.Key))
	}
	keyWidth = min(keyWidth, max(10, inner*2/5))
	stacked := inner-keyWidth-2 < 24
	var lines []chatHelpLine
	for index, row := range rows {
		if row.Heading != "" {
			if len(lines) > 0 {
				lines = append(lines, chatHelpLine{kind: "help-blank", entry: -1})
			}
			lines = append(lines, chatHelpLine{text: row.Heading, kind: "help-heading", entry: -1})
			continue
		}
		key := fitChatView(row.Key, keyWidth)
		if stacked {
			lines = append(lines, chatHelpLine{text: fitChatView(row.Key, inner), kind: "help-entry", entry: index})
			for _, part := range wrapChatWords(row.About, inner-2, inner-2) {
				lines = append(lines, chatHelpLine{text: "  " + part, kind: "help-entry", entry: index})
			}
			continue
		}
		about := wrapChatWords(row.About, inner-keyWidth-2, inner-keyWidth-2)
		for part, text := range about {
			lead := strings.Repeat(" ", keyWidth+2)
			if part == 0 {
				lead = key + strings.Repeat(" ", keyWidth-uniseg.StringWidth(key)+2)
			}
			lines = append(lines, chatHelpLine{text: lead + text, kind: "help-entry", entry: index})
		}
	}
	if len(lines) == 0 {
		lines = append(lines, chatHelpLine{text: "Nothing matches; Backspace edits the filter.", kind: "help-more", entry: -1})
	}
	return lines
}

// paintChatHelpOverlay draws the panel over rows top to top+rows-1.
func paintChatHelpOverlay(frame *chatFrame, top, rows int, help chatHelpView, width int, palette menuPalette, color bool) {
	if rows < 4 || width < 20 {
		return
	}
	panel := min(width-2, 92)
	if width < chatNarrowColumns {
		panel = width
	}
	left := (width - panel) / 2
	inner := panel - 4
	lines := chatHelpLines(help.Rows, inner)
	body := rows - 2
	first, last := -1, -1
	for index, line := range lines {
		if line.entry == help.Selected && line.entry >= 0 {
			if first < 0 {
				first = index
			}
			last = index
		}
	}
	start := 0
	if first >= 0 {
		start = max(0, min(first-body/3, len(lines)-body))
		if last-start >= body {
			start = first
		}
	}
	filter := "type to filter"
	if help.Filter != "" {
		filter = "⌕ " + help.Filter + "▏"
	}
	title := "─ Help · " + filter + " "
	closeLabel := " ✕ "
	topBorder := "╭" + fitChatView(title, panel-2-uniseg.StringWidth(closeLabel)-1)
	topBorder += strings.Repeat("─", max(0, panel-1-uniseg.StringWidth(topBorder+closeLabel)-1)) + closeLabel + "─╮"
	frame.Lines[top] = paintChatPanelRow(left, topBorder, "", "help-border", width, palette, color)
	frame.addTarget(top, strings.Repeat(" ", left)+topBorder, closeLabel, "help-close")
	for row := 0; row < body; row++ {
		line := chatHelpLine{kind: "help-blank", entry: -1}
		if start+row < len(lines) {
			line = lines[start+row]
		}
		if row == body-1 && start+body < len(lines) {
			line = chatHelpLine{text: "↓ " + strconv.Itoa(len(lines)-start-body) + " more rows", kind: "help-more", entry: -1}
		}
		kind := line.kind
		if line.entry >= 0 && line.entry == help.Selected {
			kind = "help-selected"
		}
		text := fitChatView(line.text, inner)
		text += strings.Repeat(" ", max(0, inner-uniseg.StringWidth(text)))
		frame.Lines[top+1+row] = paintChatPanelRow(left, "│ ", text+" │", kind, width, palette, color)
		action := "help-none"
		if line.entry >= 0 {
			action = "help:" + strconv.Itoa(line.entry)
		}
		frame.Targets = append(frame.Targets, chatTapTarget{row: top + 1 + row, from: left, to: left + panel, action: action})
	}
	footer := "─ ↑↓ choose · Enter insert · Esc close "
	if panel < 46 {
		footer = "─ Esc close "
	}
	footer = "╰" + fitChatView(footer, panel-2)
	footer += strings.Repeat("─", max(0, panel-1-uniseg.StringWidth(footer))) + "╯"
	frame.Lines[top+rows-1] = paintChatPanelRow(left, footer, "", "help-border", width, palette, color)
	frame.Targets = append(frame.Targets,
		chatTapTarget{row: top, from: left, to: left + panel, action: "help-none"},
		chatTapTarget{row: top + rows - 1, from: left, to: left + panel, action: "help-none"})
}

// paintChatPanelRow paints a panel row: canvas margins around the panel's
// border and its text, which ends with the right border when it has one.
func paintChatPanelRow(left int, border, text, kind string, width int, palette menuPalette, color bool) string {
	plain := strings.Repeat(" ", left) + border + text
	plain += strings.Repeat(" ", max(0, width-uniseg.StringWidth(plain)))
	if !color || !chatColorAllowed() {
		return plain
	}
	edge := menuBG(palette.surface) + menuFG(palette.accent)
	bg, fg, bold := palette.surface, palette.text, ""
	switch kind {
	case "help-heading":
		fg, bold = palette.accent, "\x1b[1m"
	case "help-more", "help-blank":
		fg = palette.muted
	case "help-selected":
		bg, fg, bold = palette.selection, menuSelectionText(palette.selection), "\x1b[1m"
	}
	margin := menuBG(palette.canvas) + strings.Repeat(" ", left)
	tail := menuBG(palette.canvas) + strings.Repeat(" ", max(0, width-left-uniseg.StringWidth(border+text)))
	if text == "" { // a border row
		return margin + edge + border + tail + "\x1b[0m"
	}
	body, closing := strings.TrimSuffix(text, " │"), " │"
	return margin + edge + border + menuBG(bg) + menuFG(fg) + bold + body + "\x1b[22m" + edge + closing + tail + "\x1b[0m"
}
