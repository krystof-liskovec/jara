package jara

import "strings"

// Ctrl+F or /find TEXT searches the transcript shown. The input box turns
// into the search box; every match is highlighted and the current one
// scrolled into view. Enter or n goes to the next older match and
// Shift+Enter or N to the next newer one, n and N once Enter has ended the
// typing; Escape leaves the search where it is.

type chatSearch struct {
	active, typing bool
	query          string
	hits           []chatSearchHit // top to bottom
	current        int             // index into hits
	reveal         bool            // scroll the current hit into view on the next frame
	// What hits were found in, so they are found again only on change.
	lines, width int
	found        string
}

type chatSearchHit struct{ row, column int }

func (t *chatTerminal) openSearch(query string) {
	t.search = chatSearch{active: true, typing: true, query: query, reveal: true, current: -1}
	t.dirty = true
}

// handleSearchKey drives an open search and reports whether it used the key.
func (t *chatTerminal) handleSearchKey(event chatTerminalKeyEvent) bool {
	s := &t.search
	if !s.active {
		return false
	}
	switch {
	case event.find:
		s.typing = true
		t.dirty = true
		return true
	case event.input == nil:
		return false // scrolling, taps and the like work as usual
	}
	input := *event.input
	switch input.Key {
	case chatEditorEscape:
		s.active = false
	case chatEditorEnter:
		if s.typing && s.current < 0 {
			s.reveal = true // the first match, once found
		} else {
			t.stepSearch(1)
		}
		s.typing = false
	case chatEditorUp:
		t.stepSearch(1)
	case chatEditorDown:
		t.stepSearch(-1)
	case chatEditorBackspace:
		if s.query == "" {
			s.active = false
			break
		}
		runes := []rune(s.query)
		s.query, s.typing, s.reveal, s.current = string(runes[:len(runes)-1]), true, true, -1
	case chatEditorText, chatEditorPaste:
		if input.Text == "\n" { // Shift+Enter
			t.stepSearch(-1)
			s.typing = false
			break
		}
		text := strings.ReplaceAll(input.Text, "\n", " ")
		if !s.typing && (text == "n" || text == "N") {
			t.stepSearch(map[bool]int{true: 1, false: -1}[text == "n"])
			break
		}
		s.query, s.typing, s.reveal, s.current = s.query+text, true, true, -1
	case chatEditorLeft, chatEditorRight, chatEditorHome, chatEditorEnd, chatEditorTab:
	default:
		s.active = false
		return false
	}
	t.dirty = true
	return true
}

// stepSearch moves to the next older (1) or newer (-1) match.
func (t *chatTerminal) stepSearch(step int) {
	s := &t.search
	if len(s.hits) == 0 {
		return
	}
	s.current = ((s.current-step)%len(s.hits) + len(s.hits)) % len(s.hits)
	s.reveal, t.dirty = true, true
}

// searchView finds the query in lines, scrolls the current match into view
// when asked, and returns what the view shows.
func (t *chatTerminal) searchView(lines []chatViewLine, width, rows int) chatSearchView {
	s := &t.search
	if !s.active {
		return chatSearchView{}
	}
	if s.lines != len(lines) || s.width != width || s.found != s.query {
		s.hits = s.hits[:0]
		if s.query != "" {
			for row, line := range lines {
				for _, column := range chatSearchMatches(line.text, s.query) {
					s.hits = append(s.hits, chatSearchHit{row: row, column: column})
				}
			}
		}
		s.lines, s.width, s.found = len(lines), width, s.query
		if s.current >= len(s.hits) {
			s.current = -1
		}
	}
	if s.current < 0 && len(s.hits) > 0 && s.reveal {
		s.current = t.nearestSearchHit(len(lines), rows)
	}
	view := chatSearchView{Active: true, Query: s.query, Row: -1, Count: len(s.hits)}
	if s.current < 0 || s.current >= len(s.hits) {
		s.reveal = false
		return view
	}
	hit := s.hits[s.current]
	view.Row, view.Column, view.Number = hit.row, hit.column, len(s.hits)-s.current
	if s.reveal && rows > 0 {
		start := min(max(0, hit.row-rows/2), max(0, len(lines)-rows))
		t.scrollOffset = max(0, len(lines)-rows-start)
	}
	s.reveal = false
	return view
}

// nearestSearchHit is the newest match at or above the bottom of the
// window, so a search starts from what is on screen.
func (t *chatTerminal) nearestSearchHit(count, rows int) int {
	bottom := count - 1 - t.scrollOffset
	if rows <= 0 {
		bottom = count - 1
	}
	for index := len(t.search.hits) - 1; index >= 0; index-- {
		if t.search.hits[index].row <= bottom {
			return index
		}
	}
	return len(t.search.hits) - 1
}
