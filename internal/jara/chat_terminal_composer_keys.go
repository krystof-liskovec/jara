package jara

// Ctrl+G edits the input box in the user's editor.

const (
	chatEditorExternalEditor chatEditorKey = "external-editor"
)

// chatTerminalComposerKey maps Ctrl+G, given as a key code and
// modifier bits (4 is Ctrl), to their events; other keys give nil.
func chatTerminalComposerKey(code, modifiers int) *chatTerminalKeyEvent {
	if modifiers != 4 {
		return nil
	}
	var key chatEditorKey
	switch code {
	case 'g':
		key = chatEditorExternalEditor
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

// handleComposerKey opens the editor and reports whether it used the event.
func (t *chatTerminal) handleComposerKey(event chatTerminalKeyEvent) (bool, error) {
	if event.input == nil {
		return false, nil
	}
	if event.input.Key != chatEditorExternalEditor {
		return false, nil
	}
	if t.help != nil || t.search.active || t.picker.active() || t.sessionPicker || t.u.diff.fullScreen() {
		return true, nil // a menu or panel is open: the key does nothing
	}
	return true, t.openExternalEditor()
}
