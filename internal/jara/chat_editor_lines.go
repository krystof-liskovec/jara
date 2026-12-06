package jara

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
