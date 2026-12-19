package jara

// Ctrl+G edits the input box in the user's editor and Ctrl+R searches the
// prompt history, as in a shell.

const (
	chatEditorExternalEditor chatEditorKey = "external-editor"
	chatEditorHistorySearch  chatEditorKey = "history-search"
)

// chatTerminalComposerKey maps Ctrl+G and Ctrl+R, given as a key code and
// modifier bits (4 is Ctrl), to their events; other keys give nil.
func chatTerminalComposerKey(code, modifiers int) *chatTerminalKeyEvent {
	if modifiers != 4 {
		return nil
	}
	var key chatEditorKey
	switch code {
	case 'g':
		key = chatEditorExternalEditor
	case 'r':
		key = chatEditorHistorySearch
	default:
		return nil
	}
	event := editorEvent(key)
	return &event
}

// chatTerminalControlKeys is chatTerminalComposerKey for a control byte
// already turned into its letter: no events, or one.
func chatTerminalControlKeys(code rune, modifiers int) []chatTerminalKeyEvent {
	if event := chatTerminalComposerKey(int(code), modifiers); event != nil {
		return []chatTerminalKeyEvent{*event}
	}
	return nil
}

// handleComposerKey drives an open history search and opens the editor or
// the search. It reports whether it used the event.
func (t *chatTerminal) handleComposerKey(event chatTerminalKeyEvent) (bool, error) {
	if t.history.active {
		return t.handleHistoryKey(event), nil
	}
	if event.input == nil {
		return false, nil
	}
	key := event.input.Key
	if key != chatEditorExternalEditor && key != chatEditorHistorySearch {
		return false, nil
	}
	if t.help != nil || t.search.active || t.picker.active() || t.sessionPicker || t.u.diff.fullScreen() {
		return true, nil // a menu or panel is open: the key does nothing
	}
	if key == chatEditorExternalEditor {
		return true, t.openExternalEditor()
	}
	t.openHistorySearch()
	return true, nil
}
