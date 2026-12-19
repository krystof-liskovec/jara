package jara

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// TestChatPreview writes the chat window's screens, as plain text and with
// colors, for reviewing the layout by eye. TUI_PREVIEW=1 runs it and
// TUI_PREVIEW_DIR names the folder; normal runs skip it.
func TestChatPreview(t *testing.T) {
	if os.Getenv("TUI_PREVIEW") == "" {
		t.Skip("set TUI_PREVIEW=1 and TUI_PREVIEW_DIR to write the previews")
	}
	dir := os.Getenv("TUI_PREVIEW_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARA_THEME", "dark")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	now := time.Date(2026, 12, 19, 18, 49, 0, 0, time.Local)
	sizes := [][2]int{{120, 40}, {60, 30}, {60, 16}}
	capture := func(term *chatTerminal, name string) {
		for _, size := range sizes {
			frame := term.frame(size[0], size[1], now)
			var plain strings.Builder
			for _, line := range frame.Lines {
				plain.WriteString(strings.TrimRight(ansi.Strip(line), " ") + "\n")
			}
			base := filepath.Join(dir, fmt.Sprintf("%s-%dx%d", name, size[0], size[1]))
			if err := os.WriteFile(base+".txt", []byte(plain.String()), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(base+".ansi", []byte(strings.Join(frame.Lines, "\x1b[0m\n")+"\x1b[0m\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	term, wire := newTestChatTerminal(t)
	term.palette = menuColors()
	u := term.u
	u.workspaceLabel, u.machine = "jara", "jellyfish"
	u.afterHistory = "The agent runs on jellyfish; the control plane keeps every conversation after each turn.\n"
	openTestChatThread(t, term, wire, `{"thread":{"id":"thread-new","turns":[]},"model":"gpt-5.5-codex"}`)
	u.setEffectiveModel("gpt-5.5-codex")
	u.effectiveReasoning = "high"
	capture(term, "welcome")

	u.printRole("user", "Fix the sync lockout when the laptop goes offline mid-turn\n")
	u.printRole("assistant", "I'll look at the **sync** code first.\n\n- `internal/sync/lock.go` holds the lease\n- the timeout is 30s\n\n```go\nfunc lease() error { return nil }\n```\n")
	sendChatToolEvent(t, u, "item/started", map[string]any{"item": map[string]any{"id": "c1", "type": "commandExecution", "command": "go test ./internal/sync/..."}})
	sendChatToolEvent(t, u, "item/commandExecution/outputDelta", map[string]any{"itemId": "c1", "delta": "ok\n"})
	sendChatToolEvent(t, u, "item/completed", map[string]any{"item": map[string]any{"id": "c1", "type": "commandExecution", "command": "go test ./internal/sync/...", "exitCode": 0}})
	sendChatToolEvent(t, u, "item/completed", map[string]any{"item": map[string]any{"id": "f1", "type": "fileChange", "status": "completed",
		"changes": []any{map[string]any{"path": "internal/sync/lock.go", "kind": "update", "diff": "@@ -1 +1 @@\n-old\n+new"}}}})
	capture(term, "tools")
	u.busy, u.turn, u.turnStartedAt = true, "t1", now.Add(-42*time.Second)
	u.setActivityLabel("Thinking")
	capture(term, "busy")
	u.busy, u.turn = false, ""
	u.setActivityLabel("")

	// The desktop goes away; the window reconnects to the session, which now
	// runs on another machine.
	u.machine = "desktop"
	u.c = offlineChatConnection()
	u.startReconnect(func(string) (*appConnection, remoteChatServerReady, error) {
		return nil, remoteChatServerReady{}, io.EOF // the preview applies the result itself
	}, "Reconnecting", "connection lost", "Reconnecting (EOF); prompts you send wait in the queue. /quit stops waiting.")
	u.reconnectFailures = 1
	capture(term, "offline")
	var resumed bytes.Buffer
	u.stopReconnecting()
	u.adoptReconnect(chatReconnectResult{conn: &appConnection{encoder: json.NewEncoder(&resumed)},
		ready: remoteChatServerReady{Initialized: true, Machine: "jellyfish", Conversation: "thread-new"}})
	capture(term, "stale")
	if err := u.initializeChatServer(); err != nil {
		t.Fatal(err)
	}
	requests := decodeModelRequests(t, &resumed)
	resume := requests[len(requests)-1]
	history := `{"thread":{"id":"thread-new","turns":[{"id":"t1","items":[` +
		`{"type":"userMessage","content":[{"type":"text","text":"Fix the sync lockout when the laptop goes offline mid-turn"}]},` +
		`{"type":"agentMessage","text":"I'll look at the sync code first. The lease in internal/sync/lock.go times out after 30s."}]}]},"model":"gpt-5.5-codex"}`
	if err := term.handleMessage(appMessage{ID: resume.ID, Result: json.RawMessage(history)}); err != nil {
		t.Fatal(err)
	}
	capture(term, "handoff")

	typeChatKeys(t, term, "/")
	capture(term, "slash")
	typeChatKeys(t, term, "re")
	capture(term, "slash-re")
	term.editor.SetText("")
	escape := func() {
		if _, err := term.handleKey(editorEvent(chatEditorEscape)); err != nil {
			t.Fatal(err)
		}
	}
	escape()
	typeChatKeys(t, term, "\x1bOP")
	capture(term, "help")
	typeChatKeys(t, term, "mod")
	capture(term, "help-filter")
	escape()

	for i := 0; i < 30; i++ {
		u.printRole("assistant", fmt.Sprintf("Step %d: checked the lease renewal path and its timeout handling.\n", i))
	}
	// Scrolled back while new output arrives: each size reads back on its own.
	sizes, all := sizes[:0:0], sizes
	for index, size := range all {
		sizes = all[index : index+1]
		term.scroll(0)
		term.frame(size[0], size[1], now)
		term.scroll(12)
		term.frame(size[0], size[1], now)
		u.printRole("assistant", fmt.Sprintf("New finding %d arrived while scrolled back.\nIt shows below the window.\n", index))
		capture(term, "scrolled")
	}
	sizes = all
	term.scroll(0)

	typeChatKeys(t, term, "\x06lease")
	capture(term, "search")
	typeChatKeys(t, term, "\rn")
	capture(term, "search-next")
	escape()

	typeChatKeys(t, term, "/status\r")
	capture(term, "status")
}
