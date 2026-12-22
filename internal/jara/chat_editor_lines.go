package jara

import (
	"slices"
	"strings"
)

// Up and Down move between the lines of a multi-line draft, keeping the
// column, and step through prompt history only from its first or last line,
// as readline does.

func (e *chatEditor) moveUp() bool {
	if e.completionVisible() {
		if e.selected > 0 {
			e.selected--
			return true
		}
		return false
	}
	if e.lineStart() > 0 { // within a multi-line draft, move between its lines
		e.moveVimLine(-1)
		return true
	}
	if e.historyIndex == len(e.history) {
		e.recallPrompts()
	}
	if len(e.history) == 0 || e.historyIndex == 0 {
		return false
	}
	if e.historyIndex == len(e.history) {
		e.historyDraft = e.text
	}
	e.historyIndex--
	e.text = e.history[e.historyIndex]
	e.cursor = len(e.text)
	e.pastePreviews = nil
	e.afterCursorMove()
	return true
}

// recallPrompts adds the open conversation's prompts that this window did
// not send, such as those from before it opened, to the history: each
// before the next prompt that is there already, the latest ones last.
func (e *chatEditor) recallPrompts() {
	if e.prompts == nil || e.private {
		return
	}
	prompts := e.prompts()
	prompts = prompts[max(0, len(prompts)-chatEditorHistoryLimit):]
	have := map[string]bool{}
	for _, text := range e.history {
		have[strings.TrimSpace(text)] = true
	}
	at := len(e.history)
	for i := len(prompts) - 1; i >= 0; i-- {
		text := strings.TrimSpace(cleanChatEditorText(prompts[i]))
		if text == "" {
			continue
		}
		if !have[text] {
			have[text] = true
			e.history = slices.Insert(e.history, at, text)
			continue
		}
		for j := at - 1; j >= 0; j-- {
			if strings.TrimSpace(e.history[j]) == text {
				at = j
				break
			}
		}
	}
	e.history = e.history[max(0, len(e.history)-chatEditorHistoryLimit):]
	e.historyIndex = len(e.history)
}

func (e *chatEditor) moveDown() bool {
	if e.completionVisible() {
		if e.selected+1 < len(e.candidates) {
			e.selected++
			return true
		}
		return false
	}
	if e.lineEnd() < len(e.text) {
		e.moveVimLine(1)
		return true
	}
	if e.historyIndex >= len(e.history) {
		return false
	}
	e.historyIndex++
	if e.historyIndex == len(e.history) {
		e.text = e.historyDraft
	} else {
		e.text = e.history[e.historyIndex]
	}
	e.cursor = len(e.text)
	e.pastePreviews = nil
	e.afterCursorMove()
	return true
}
