package jara

import (
	"strings"
	"testing"
	"time"
)

func TestCtrlRParses(t *testing.T) {
	parser := newChatTerminalKeyParser(1024)
	for _, sequence := range []string{"\x12", "\x1b[114;5u", "\x1b[27;5;114~"} {
		events := parser.feed([]byte(sequence))
		if len(events) != 1 || events[0].input == nil || events[0].input.Key != chatEditorHistorySearch {
			t.Fatalf("%q gave %+v, want Ctrl+R", sequence, events)
		}
	}
}

func TestCtrlRSearchesPromptHistory(t *testing.T) {
	term, wire := newTestChatTerminal(t)
	term.u.promptLog = []chatPromptEntry{{text: "fix the Login page"}, {text: "run the tests"}}
	term.editor.history = []string{"deploy to staging", "add a login test", "explain the diff"}
	term.editor.SetText("draft")

	typeChatKeys(t, term, "\x12")
	if choices := term.suggestions(); len(choices) != 1 || choices[0].Value != "(history) : explain the diff" {
		t.Fatalf("an empty query shows the newest prompt: %+v", choices)
	}
	typeChatKeys(t, term, "LOGIN")
	if choices := term.suggestions(); choices[0].Value != "(history) LOGIN: add a login test" || !strings.HasPrefix(choices[0].Description, "1/2") {
		t.Fatalf("typing narrows, ignoring case: %+v", choices)
	}
	typeChatKeys(t, term, "\x12")
	if match, _, _ := term.historyMatch(); match != "fix the Login page" {
		t.Fatalf("Ctrl+R again goes to the older match, from this conversation's prompts too: %q", match)
	}
	typeChatKeys(t, term, "\x12")
	if match, _, _ := term.historyMatch(); match != "fix the Login page" {
		t.Fatalf("the oldest match stays: %q", match)
	}
	typeChatKeys(t, term, "\r")
	if term.history.active || term.editor.Text() != "fix the Login page" || wire.Len() != 0 {
		t.Fatalf("Enter puts the match in the input box unsent: %q %s", term.editor.Text(), wire)
	}

	term.editor.SetText("draft")
	typeChatKeys(t, term, "\x12zzz")
	if choices := term.suggestions(); !strings.Contains(choices[0].Description, "no match") {
		t.Fatalf("no match: %+v", choices)
	}
	typeChatKeys(t, term, "\x7f\x7f\x7f")
	if match, _, _ := term.historyMatch(); match != "explain the diff" {
		t.Fatalf("Backspace widens the search again: %q", match)
	}
	typeChatKeys(t, term, "\x1b")
	if event := term.parser.flushEscape(time.Now().Add(time.Second)); event != nil {
		if _, err := term.handleKey(*event); err != nil {
			t.Fatal(err)
		}
	}
	if term.history.active || term.editor.Text() != "draft" {
		t.Fatalf("Escape cancels and keeps the input: %v %q", term.history.active, term.editor.Text())
	}
}
