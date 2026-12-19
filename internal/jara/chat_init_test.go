package jara

import (
	"bytes"
	"strings"
	"testing"
)

// /init sends the AGENTS.md request as an ordinary turn.
func TestChatInitCommand(t *testing.T) {
	var out, sent bytes.Buffer
	u := newChatCommandTestUI(&out, &sent)
	u.persistentSession, u.connected = true, true
	if _, err := u.line("/init"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent.String(), `"method":"turn/start"`) || !strings.Contains(sent.String(), "AGENTS.md") ||
		!strings.Contains(sent.String(), "improve it instead of starting over") {
		t.Fatalf("init: %s", sent.String())
	}
}
