package agentrouter

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// lastCodexRequest returns the ID of the latest request the router sent Codex.
func lastCodexRequest(t *testing.T, codex *bytes.Buffer) json.RawMessage {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(codex.String()), "\n")
	var request rpcMessage
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &request); err != nil || request.ID == nil {
		t.Fatalf("no Codex request in %q", codex.String())
	}
	return request.ID
}

func uiTurn(t *testing.T, r *agentRouter, id, method, text string) {
	t.Helper()
	params, _ := json.Marshal(map[string]any{"threadId": "main", "expectedTurnId": "t1", "input": []any{map[string]any{"type": "text", "text": text}}})
	if err := r.fromUI(rpcMessage{ID: json.RawMessage(id), Method: method, Params: params}); err != nil {
		t.Fatal(err)
	}
}

func TestCodexTranscriptKeepsOnlyTheMessagesCodexTook(t *testing.T) {
	r, codex, _ := newCodexBackgroundRouter(t)
	ui := r.out.(*bytes.Buffer)
	thread := r.threads["main"]
	refused := json.RawMessage(`{"code":-32600,"message":"no"}`)

	// Codex may report the turn before it answers turn/start.
	uiTurn(t, r, `1`, "turn/start", "fix the tests")
	start := lastCodexRequest(t, codex)
	if len(thread.Turns) != 0 {
		t.Fatalf("recorded before Codex took the turn: %+v", thread.Turns)
	}
	codexNotify(t, r, "turn/started", map[string]any{"threadId": "main", "turn": map[string]any{"id": "t1"}})
	_ = r.fromCodex(rpcMessage{ID: start, Result: json.RawMessage(`{"turn":{"id":"t1"}}`)})
	if len(thread.Turns) != 1 || thread.Turns[0].User != "fix the tests" || thread.Turns[0].ID != "t1" {
		t.Fatalf("started turn: %+v", thread.Turns)
	}
	if !strings.Contains(ui.String(), `"id":1,"result":{"turn":{"id":"t1"}}`) {
		t.Fatalf("turn/start not answered: %s", ui.String())
	}

	// A steer Codex accepts joins the turn; one it refuses is resent by the
	// interface as a turn of its own, and a refused turn/start leaves nothing.
	uiTurn(t, r, `2`, "turn/steer", "and the docs")
	_ = r.fromCodex(rpcMessage{ID: lastCodexRequest(t, codex), Result: json.RawMessage(`{"turnId":"t1"}`)})
	uiTurn(t, r, `3`, "turn/steer", "too late")
	_ = r.fromCodex(rpcMessage{ID: lastCodexRequest(t, codex), Error: refused})
	uiTurn(t, r, `4`, "turn/start", "while busy")
	_ = r.fromCodex(rpcMessage{ID: lastCodexRequest(t, codex), Error: refused})
	if !strings.Contains(ui.String(), `"id":3,"error"`) || !strings.Contains(ui.String(), `"id":4,"error"`) {
		t.Fatalf("refusals not forwarded: %s", ui.String())
	}
	codexNotify(t, r, "item/completed", map[string]any{"threadId": "main", "item": map[string]any{"type": "agentMessage", "text": "Done."}})
	if len(thread.Turns) != 1 || thread.Turns[0].User != "fix the tests\n\nand the docs" || thread.Turns[0].Reply != "Done." {
		t.Fatalf("transcript %+v", thread.Turns)
	}
}
