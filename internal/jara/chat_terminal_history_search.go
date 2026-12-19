package jara

import (
	"strconv"
	"strings"
)

// Ctrl+R searches the prompt history like a shell's reverse search. A row
// above the input box shows "(history) query: match"; typing narrows the
// match (any part of a prompt, ignoring case, newest first), Ctrl+R or ↑
// goes to older matches and ↓ to newer ones, Enter puts the match in the
// input box without sending it, and Escape leaves the input as it was.

type chatHistorySearch struct {
	active bool
	query  string
	step   int // the match shown, 0 being the newest
}

func (t *chatTerminal) openHistorySearch() {
	t.history = chatHistorySearch{active: true}
	t.dirty = true
}

// historyPrompts lists the prompts ↑ steps through, then the rest of this
// conversation's prompts (those sent before the window opened), newest
// first and each once.
func (t *chatTerminal) historyPrompts() []string {
	seen := map[string]bool{}
	var prompts []string
	add := func(text string) {
		if strings.TrimSpace(text) != "" && !seen[text] {
			seen[text] = true
			prompts = append(prompts, text)
		}
	}
	for index := len(t.editor.history) - 1; index >= 0; index-- {
		add(t.editor.history[index])
	}
	for index := len(t.u.promptLog) - 1; index >= 0; index-- {
		add(t.u.promptLog[index].text)
	}
	return prompts
}

// historyMatches lists the prompts containing the query, newest first.
func (t *chatTerminal) historyMatches() []string {
	query := strings.ToLower(t.history.query)
	var matches []string
	for _, prompt := range t.historyPrompts() {
		if strings.Contains(strings.ToLower(prompt), query) {
			matches = append(matches, prompt)
		}
	}
	return matches
}

// historyMatch is the match shown, or "" when nothing matches.
func (t *chatTerminal) historyMatch() (string, int, int) {
	matches := t.historyMatches()
	if len(matches) == 0 {
		return "", 0, 0
	}
	step := min(max(0, t.history.step), len(matches)-1)
	return matches[step], step, len(matches)
}

// handleHistoryKey drives the open search and reports whether it used the
// event; scrolling and taps go on as usual.
func (t *chatTerminal) handleHistoryKey(event chatTerminalKeyEvent) bool {
	h := &t.history
	if event.interrupt {
		h.active, t.dirty = false, true
		return true
	}
	if event.input == nil {
		return false
	}
	t.dirty = true
	switch input := *event.input; input.Key {
	case chatEditorHistorySearch, chatEditorUp:
		if _, step, count := t.historyMatch(); step+1 < count {
			h.step = step + 1
		}
	case chatEditorDown:
		h.step = max(0, h.step-1)
	case chatEditorEnter, chatEditorRight, chatEditorEnd, chatEditorTab:
		if match, _, _ := t.historyMatch(); match != "" {
			t.editor.SetText(match)
			t.u.noteChatComposer(t.editor.Text(), t.editor.CursorByte())
		}
		h.active = false
	case chatEditorEscape:
		h.active = false
	case chatEditorBackspace:
		if runes := []rune(h.query); len(runes) > 0 {
			h.query, h.step = string(runes[:len(runes)-1]), 0
		}
	case chatEditorText, chatEditorPaste:
		h.query, h.step = h.query+strings.ReplaceAll(input.Text, "\n", " "), 0
	}
	return true
}

// historyChoices is the search row shown above the input box.
func (t *chatTerminal) historyChoices() []chatCompletionChoice {
	match, step, count := t.historyMatch()
	value := "(history) " + t.history.query + ": "
	description := "no match · Esc cancels"
	if count > 0 {
		value += strings.Join(strings.Fields(match), " ")
		description = strconv.Itoa(step+1) + "/" + strconv.Itoa(count) + " · Ctrl+R older"
	}
	return []chatCompletionChoice{{Value: value, Description: description, Selected: true}}
}
