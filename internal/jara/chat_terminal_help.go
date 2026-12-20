package jara

import (
	"strconv"
	"strings"
)

// chatHelpState is the open help panel: its filter and the chosen entry,
// an index into the filtered rows.
type chatHelpState struct {
	filter   string
	selected int
}

func (t *chatTerminal) openHelp() {
	if t.info != nil {
		t.closeInfo()
	}
	t.help = &chatHelpState{selected: -1}
	if t.u.diff.fullScreen() {
		t.u.diff.hideOnScreen() // the panel shows over the conversation
	}
	t.picker.close()
	t.sessionPicker = false
	t.dirty = true
}

// helpView is what the view shows of the panel, or nil while it is closed.
func (t *chatTerminal) helpView() *chatHelpView {
	if t.help == nil {
		return nil
	}
	rows := chatHelpRows(t.help.filter)
	if t.help.selected < 0 || t.help.selected >= len(rows) || rows[t.help.selected].Heading != "" {
		t.help.selected = chatHelpStep(rows, -1, 1)
	}
	return &chatHelpView{Filter: t.help.filter, Rows: rows, Selected: t.help.selected}
}

// chatHelpStep returns the entry count entries after from (before, when
// negative), skipping headings and stopping at the ends; -1 when there are
// no entries.
func chatHelpStep(rows []chatHelpRow, from, count int) int {
	direction := 1
	if count < 0 {
		direction, count = -1, -count
	}
	at := from
	for index := from + direction; index >= 0 && index < len(rows) && count > 0; index += direction {
		if rows[index].Heading == "" {
			at, count = index, count-1
		}
	}
	if at < 0 || at >= len(rows) || rows[at].Heading != "" {
		for index, row := range rows {
			if row.Heading == "" {
				return index
			}
		}
		return -1
	}
	return at
}

// handleHelpKey drives the open panel and reports whether it used the event.
func (t *chatTerminal) handleHelpKey(event chatTerminalKeyEvent) bool {
	h := t.help
	if h == nil || event.tap != nil || event.interrupt || event.leave {
		return false
	}
	view := t.helpView()
	t.dirty = true
	switch {
	case event.help:
		t.help = nil
	case event.scrollRows != 0:
		h.selected = chatHelpStep(view.Rows, h.selected, -event.scrollRows)
	case event.scroll != 0:
		h.selected = chatHelpStep(view.Rows, h.selected, -8*event.scroll)
	case event.input == nil:
		return false
	default:
		t.helpInput(*event.input, view)
	}
	return true
}

func (t *chatTerminal) helpInput(input chatEditorInput, view *chatHelpView) {
	h := t.help
	switch input.Key {
	case chatEditorEscape:
		t.help = nil
	case chatEditorUp:
		h.selected = chatHelpStep(view.Rows, h.selected, -1)
	case chatEditorDown, chatEditorTab:
		h.selected = chatHelpStep(view.Rows, h.selected, 1)
	case chatEditorEnter, chatEditorRight:
		t.chooseHelp(h.selected, view)
	case chatEditorBackspace:
		if runes := []rune(h.filter); len(runes) > 0 {
			h.filter, h.selected = string(runes[:len(runes)-1]), -1
		}
	case chatEditorText, chatEditorPaste:
		if input.Text != "\n" {
			h.filter, h.selected = h.filter+strings.ReplaceAll(input.Text, "\n", " "), -1
		}
	}
}

// chooseHelp puts entry's command in the input box and closes the panel;
// a key has nothing to insert, so the panel just closes.
func (t *chatTerminal) chooseHelp(entry int, view *chatHelpView) {
	t.help = nil
	if view == nil || entry < 0 || entry >= len(view.Rows) || view.Rows[entry].Insert == "" {
		return
	}
	t.editor.SetText(view.Rows[entry].Insert)
	t.u.noteChatComposer(t.editor.Text(), t.editor.CursorByte())
}

// tapHelp handles a tap while the panel is open: on an entry it chooses
// it, on ✕ or outside the panel it closes it.
func (t *chatTerminal) tapHelp(action string) {
	t.dirty = true
	switch {
	case action == "help-none":
	case strings.HasPrefix(action, "help:"):
		entry, _ := strconv.Atoi(strings.TrimPrefix(action, "help:"))
		t.chooseHelp(entry, t.helpView())
	default:
		t.help = nil
	}
}

// handleOverlayKey routes keys to the help panel or the search while one is
// open, opens them with F1 and Ctrl+F, and lets End follow new output again
// from a window scrolled back. It reports whether it used the event.
func (t *chatTerminal) handleOverlayKey(event chatTerminalKeyEvent) bool {
	switch {
	case t.handleResumeKey(event), t.handleInfoKey(event):
		return true
	case t.handleHelpKey(event):
		return true
	case event.help:
		t.openHelp()
		return true
	case t.handleSearchKey(event):
		return true
	case event.find:
		t.openSearch("")
		return true
	case event.input != nil && event.input.Key == chatEditorEnd && t.scrollOffset > 0 &&
		t.editor.CursorByte() == len(t.editor.Text()):
		t.scroll(0) // already at the input's end: follow the conversation
		return true
	}
	return false
}

// openOverlayCommand opens the help panel for /help and the search for
// /find, and reports whether line was one of them.
func (t *chatTerminal) openOverlayCommand(line string) bool {
	name, args := splitChatCommand(line)
	switch name {
	case "/help":
		if args != "" {
			return false
		}
		t.openHelp()
	case "/status", "/context", "/usage", "/mcp":
		if args != "" || t.u.composing {
			return false
		}
		t.openInfo(chatInfoTab(name))
	case "/find":
		t.openSearch(args)
		t.search.typing = args == ""
	case "/copy":
		t.copyCommand(args)
	case "/compose": // the editor writes long messages here
		if args != "" || t.u.composing {
			return false
		}
		if err := t.openExternalEditor(); err != nil {
			t.transcript.append("system", err.Error()+"\n")
		}
	default:
		return false
	}
	return true
}
