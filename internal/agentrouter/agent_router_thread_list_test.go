package agentrouter

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/protocol"
)

func TestRoutedConversationsAreListedOnTheFirstPageOnly(t *testing.T) {
	r, codex, _ := newCodexBackgroundRouter(t)
	ui := r.out.(*bytes.Buffer)
	routed := &Thread{ID: "routed", Segments: []ThreadSegment{{Agent: protocol.AgentCodex, BackendID: "codex-a"}, {Agent: protocol.AgentClaude, BackendID: "claude-b"}}}
	routed.Save()
	page := func(id string, params map[string]any) string {
		t.Helper()
		ui.Reset()
		encoded, _ := json.Marshal(params)
		if err := r.fromUI(rpcMessage{ID: json.RawMessage(id), Method: "thread/list", Params: encoded}); err != nil {
			t.Fatal(err)
		}
		result := json.RawMessage(`{"data":[{"id":"codex-a"},{"id":"codex-plain"}],"nextCursor":"next"}`)
		if err := r.fromCodex(rpcMessage{ID: lastCodexRequest(t, codex), Result: result}); err != nil {
			t.Fatal(err)
		}
		return ui.String()
	}
	if first := page(`1`, map[string]any{}); !strings.Contains(first, `"id":"routed"`) || strings.Contains(first, `"codex-a"`) || !strings.Contains(first, `"codex-plain"`) {
		t.Fatalf("first page: %s", first)
	}
	if next := page(`2`, map[string]any{"cursor": "next"}); strings.Contains(next, `"id":"routed"`) || strings.Contains(next, `"codex-a"`) ||
		!strings.Contains(next, `"codex-plain"`) || !strings.Contains(next, `"id":2`) {
		t.Fatalf("later page: %s", next)
	}
}
