package jara

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestResumeWriterConflictExplainsRecovery(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	var output bytes.Buffer
	u := &chatUI{out: &output, thread: "01a1", items: map[string]json.RawMessage{}}
	message := appMessage{Error: &struct {
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}{Message: "thread 01a1 already has an active writer"}}
	if !recoverChatRequestError(u, chatPending{method: "thread/resume"}, message) {
		t.Fatal("resume failure was not recovered")
	}
	if !strings.Contains(output.String(), "codex app-server daemon stop") {
		t.Fatalf("missing recovery hint: %q", output.String())
	}
}
