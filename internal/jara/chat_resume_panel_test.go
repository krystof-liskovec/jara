package jara

import (
	"strings"
	"testing"
)

func TestResumePanelSearchesAndOpens(t *testing.T) {
	term, wire := newTestChatTerminal(t)
	u := term.u
	u.cwd = t.TempDir()
	typeChatKeys(t, term, "/resume\r")
	if !term.sessionPicker || u.sessions == nil || u.sessions.limit <= chatSessionMaxShown {
		t.Fatalf("/resume opens the panel on a full list: open %v", term.sessionPicker)
	}
	if view := term.resumeView(); view == nil || !view.Loading {
		t.Fatalf("the panel shows while the list loads: %+v", view)
	}
	u.sessions.matches = []Conversation{
		{ID: "t-1", Name: "Fix the login page", Updated: 3},
		{ID: "t-2", Preview: "add a status line like codex", Updated: 2},
		{ID: "t-3", Name: "Refactor login tokens", Updated: 1},
	}
	u.sessions.complete = true
	typeChatKeys(t, term, "login")
	view := term.resumeView()
	if len(view.Rows) != 2 || view.Rows[0].ID != "t-1" || view.Rows[1].ID != "t-3" {
		t.Fatalf("filtered rows: %+v", view.Rows)
	}
	typeChatKeys(t, term, " tok")
	if view = term.resumeView(); len(view.Rows) != 1 || view.Rows[0].ID != "t-3" {
		t.Fatalf("every word must match: %+v", view.Rows)
	}
	frame := renderChatView(chatViewModel{Resume: view}, 100, 30, menuPalette{}, false)
	if text := strings.Join(frame.Lines, "\n"); !strings.Contains(text, "Refactor login tokens") || !strings.Contains(text, "⌕ login tok") {
		t.Fatalf("panel:\n%s", text)
	}
	wire.Reset()
	typeChatKeys(t, term, "\r")
	if term.sessionPicker || !strings.Contains(wire.String(), `"threadId":"t-3"`) {
		t.Fatalf("Enter opens the chosen conversation: open %v, sent %s", term.sessionPicker, wire.String())
	}
}

func TestResumePanelEscapeClearsThenCloses(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	term.u.cwd = t.TempDir()
	typeChatKeys(t, term, "/sessions codex\r")
	if !term.sessionPicker || term.sessionFilter != "codex" {
		t.Fatalf("/sessions searches in the panel: open %v filter %q", term.sessionPicker, term.sessionFilter)
	}
	typeChatKeys(t, term, "\x1b\x1b")
	if !term.sessionPicker || term.sessionFilter != "" {
		t.Fatalf("Escape clears the search first: open %v filter %q", term.sessionPicker, term.sessionFilter)
	}
	typeChatKeys(t, term, "\x1b\x1b")
	if term.sessionPicker {
		t.Fatal("a second Escape closes the panel")
	}
}
