package jara

import (
	"strconv"
	"strings"

	"github.com/rivo/uniseg"
)

// /resume opens a panel over the conversation, in the look of the help
// panel: this folder's saved conversations, newest first, filtered by what
// is typed. Every word typed must appear in the title, the first prompt or
// the ID. Enter or a tap opens the chosen one; Escape clears the filter,
// then closes the panel.

// chatResumeView is what the panel shows.
type chatResumeView struct {
	Filter   string
	Loading  bool
	Note     string         // why the list may be short, or a failure
	Rows     []Conversation // the conversations shown, after filtering
	Indexes  []int          // each row's index into the browser's matches
	Selected int            // an index into Rows
}

// chatSessionFilter returns the indexes of the matches every word of
// filter appears in, keeping their order.
func chatSessionFilter(matches []Conversation, filter string) []int {
	words := strings.Fields(strings.ToLower(filter))
	var indexes []int
	for index, conversation := range matches {
		text := strings.ToLower(conversation.Name + "\n" + conversation.Preview + "\n" + conversation.ID)
		kept := true
		for _, word := range words {
			if !strings.Contains(text, word) {
				kept = false
				break
			}
		}
		if kept {
			indexes = append(indexes, index)
		}
	}
	return indexes
}

// resumeView is the open panel, or nil while it is closed.
func (t *chatTerminal) resumeView() *chatResumeView {
	if !t.sessionPicker {
		return nil
	}
	view := &chatResumeView{Filter: t.sessionFilter, Loading: true}
	browser := t.u.sessions
	if browser == nil {
		return view
	}
	view.Loading = !browser.complete
	view.Indexes = chatSessionFilter(browser.matches, t.sessionFilter)
	for _, index := range view.Indexes {
		view.Rows = append(view.Rows, browser.matches[index])
	}
	t.sessionSelection = min(max(0, t.sessionSelection), max(0, len(view.Rows)-1))
	view.Selected = t.sessionSelection
	switch {
	case browser.failure != "":
		view.Note = "History lookup failed: " + compactChatSessionText(browser.failure, 120)
	case browser.more:
		view.Note = "Showing the newest " + strconv.Itoa(len(browser.matches)) + "; older ones are not listed"
	case browser.incomplete:
		view.Note = "Only part of the history could be read"
	}
	return view
}

func (t *chatTerminal) openResumePanel() {
	t.picker.close()
	t.help = nil
	t.sessionPicker, t.sessionSelection, t.sessionFilter = true, 0, ""
	t.dirty = true
}

func (t *chatTerminal) closeResumePanel() {
	t.sessionPicker, t.resumePickerPending, t.sessionFilter = false, false, ""
	t.dirty = true
}

// handleResumeKey drives the open panel, which takes every key, and
// reports whether it used the event.
func (t *chatTerminal) handleResumeKey(event chatTerminalKeyEvent) bool {
	if !t.sessionPicker || event.tap != nil || event.interrupt || event.leave {
		return false
	}
	t.dirty = true
	switch {
	case event.help:
		t.closeResumePanel()
		return false // F1 goes on to open the help
	case event.scrollRows != 0:
		t.sessionSelection -= event.scrollRows
	case event.scroll != 0:
		t.sessionSelection -= 10 * event.scroll
	case event.input != nil:
		t.resumeInput(*event.input)
	}
	return true
}

func (t *chatTerminal) resumeInput(input chatEditorInput) {
	switch input.Key {
	case chatEditorEscape, chatEditorLeft:
		if t.sessionFilter != "" && input.Key == chatEditorEscape {
			t.sessionFilter, t.sessionSelection = "", 0
		} else {
			t.closeResumePanel()
		}
	case chatEditorUp:
		t.sessionSelection--
	case chatEditorDown, chatEditorTab:
		t.sessionSelection++
	case chatEditorHome:
		t.sessionSelection = 0
	case chatEditorEnd:
		t.sessionSelection = 1 << 30 // clamped to the last row
	case chatEditorEnter, chatEditorRight:
		if view := t.resumeView(); view != nil && len(view.Rows) > 0 {
			t.openResumeChoice(view.Indexes[view.Selected])
		}
	case chatEditorBackspace:
		if runes := []rune(t.sessionFilter); len(runes) > 0 {
			t.sessionFilter, t.sessionSelection = string(runes[:len(runes)-1]), 0
		}
	case chatEditorText, chatEditorPaste:
		if text := strings.ReplaceAll(input.Text, "\n", " "); strings.TrimSpace(text) != "" || t.sessionFilter != "" {
			t.sessionFilter, t.sessionSelection = t.sessionFilter+text, 0
		}
	}
	if view := t.resumeView(); view != nil {
		t.sessionSelection = view.Selected
	}
}

// openResumeChoice opens the conversation at index of the browser's
// matches, unless a turn is running.
func (t *chatTerminal) openResumeChoice(index int) {
	u := t.u
	if u.busy {
		t.transcript.append("system", "A turn is running. Cancel or wait before opening a saved conversation.\n")
		return
	}
	t.closeResumePanel()
	if err := u.resumeChatSessionChoice(strconv.Itoa(index + 1)); err != nil {
		t.transcript.append("system", err.Error()+"\n")
	}
}

// tapResume handles a tap while the panel is open: a row opens its
// conversation, ✕ or a tap outside closes the panel.
func (t *chatTerminal) tapResume(action string) {
	t.dirty = true
	switch {
	case action == "resume-none":
	case strings.HasPrefix(action, "resume:"):
		index, _ := strconv.Atoi(strings.TrimPrefix(action, "resume:"))
		t.openResumeChoice(index)
	default:
		t.closeResumePanel()
	}
}

// paintChatResumeOverlay draws the panel over rows top to top+rows-1.
func paintChatResumeOverlay(frame *chatFrame, top, rows int, view chatResumeView, width int, palette menuPalette, color bool) {
	if rows < 4 || width < 20 {
		return
	}
	panel := min(width-2, 110)
	if width < chatNarrowColumns {
		panel = width
	}
	left := (width - panel) / 2
	inner := panel - 4
	body := rows - 2
	filter := "type to search"
	if view.Filter != "" {
		filter = "⌕ " + view.Filter + "▏"
	}
	count := ""
	if !view.Loading {
		count = " · " + strconv.Itoa(len(view.Rows))
	}
	title := "─ Resume" + count + " · " + filter + " "
	closeLabel := " ✕ "
	topBorder := "╭" + fitChatView(title, panel-2-uniseg.StringWidth(closeLabel)-1)
	topBorder += strings.Repeat("─", max(0, panel-1-uniseg.StringWidth(topBorder+closeLabel)-1)) + closeLabel + "─╮"
	frame.Lines[top] = paintChatPanelRow(left, topBorder, "", "help-border", width, palette, color)
	frame.addTarget(top, strings.Repeat(" ", left)+topBorder, closeLabel, "resume-close")

	lines := chatResumeLines(view, inner)
	start := 0
	if len(lines) > body {
		start = max(0, min(view.Selected-body/3, len(lines)-body))
	}
	for row := 0; row < body; row++ {
		line := chatResumeLine{kind: "help-blank", entry: -1}
		if start+row < len(lines) {
			line = lines[start+row]
		}
		if row == body-1 && start+body < len(lines) {
			line = chatResumeLine{text: "↓ " + strconv.Itoa(len(lines)-start-body) + " more", kind: "help-more", entry: -1}
		}
		kind := line.kind
		if line.entry >= 0 && line.entry == view.Selected {
			kind = "help-selected"
		}
		text := fitChatView(line.text, inner)
		text += strings.Repeat(" ", max(0, inner-uniseg.StringWidth(text)))
		frame.Lines[top+1+row] = paintChatPanelRow(left, "│ ", text+" │", kind, width, palette, color)
		action := "resume-none"
		if line.entry >= 0 {
			action = "resume:" + strconv.Itoa(view.Indexes[line.entry])
		}
		frame.Targets = append(frame.Targets, chatTapTarget{row: top + 1 + row, from: left, to: left + panel, action: action})
	}
	footer := "─ ↑↓ choose · Enter open · Esc close "
	if panel < 46 {
		footer = "─ Esc close "
	}
	footer = "╰" + fitChatView(footer, panel-2)
	footer += strings.Repeat("─", max(0, panel-1-uniseg.StringWidth(footer))) + "╯"
	frame.Lines[top+rows-1] = paintChatPanelRow(left, footer, "", "help-border", width, palette, color)
	frame.Targets = append(frame.Targets,
		chatTapTarget{row: top, from: left, to: left + panel, action: "resume-none"},
		chatTapTarget{row: top + rows - 1, from: left, to: left + panel, action: "resume-none"})
}

type chatResumeLine struct {
	text, kind string
	entry      int // the row of the view it shows, or -1
}

// chatResumeLines lays the rows out in inner cells: the title, with how
// long ago it changed at the right.
func chatResumeLines(view chatResumeView, inner int) []chatResumeLine {
	var lines []chatResumeLine
	for index, conversation := range view.Rows {
		title := conversation.Name
		if strings.TrimSpace(title) == "" {
			title = conversation.Preview
		}
		if strings.TrimSpace(title) == "" {
			title = conversation.ID
		}
		age := chatConversationAge(max(conversation.Updated, conversation.Created))
		room := max(4, inner-uniseg.StringWidth(age)-2)
		title = fitChatView(compactChatSessionText(title, 400), room)
		gap := max(2, inner-uniseg.StringWidth(title)-uniseg.StringWidth(age))
		lines = append(lines, chatResumeLine{text: title + strings.Repeat(" ", gap) + age, kind: "help-entry", entry: index})
	}
	switch {
	case view.Loading:
		lines = append(lines, chatResumeLine{text: "Loading conversations…", kind: "help-more", entry: -1})
	case len(lines) == 0 && view.Filter != "":
		lines = append(lines, chatResumeLine{text: "Nothing matches; Backspace edits the search.", kind: "help-more", entry: -1})
	case len(lines) == 0:
		lines = append(lines, chatResumeLine{text: "No saved conversations in this folder; /new starts one.", kind: "help-more", entry: -1})
	}
	if view.Note != "" {
		lines = append(lines, chatResumeLine{text: view.Note, kind: "help-more", entry: -1})
	}
	return lines
}
