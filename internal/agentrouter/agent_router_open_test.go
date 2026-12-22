package agentrouter

import (
	"slices"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/agentfake"
	"krystof.liskovec/jara/internal/portable"
	"krystof.liskovec/jara/internal/protocol"
)

// A turn for a saved conversation the session has not opened, such as a
// scheduled prompt's after a restart, continues it with its agent and keeps
// its transcript.
func TestATurnOpensItsSavedConversation(t *testing.T) {
	for _, agent := range []string{protocol.AgentClaude, protocol.AgentCodex} {
		t.Run(agent, func(t *testing.T) {
			agentfake.Setup(t)
			t.Setenv(PortableThreadsEnv, "1")
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
			cwd, id := t.TempDir(), "0000abcd-0000-4000-8000-00000000000a"
			record := &Thread{ID: id, CWD: cwd, Turns: []TranscriptTurn{{User: "earlier", Agent: agent, Reply: "done"}},
				Segments: []ThreadSegment{{Agent: agent, BackendID: id, StartTurn: 1, Started: true}}}
			if err := StoreThread(record); err != nil {
				t.Fatal(err)
			}
			if err := portable.WriteFileAtomic(portable.ClaudeSessionPath(cwd, id), []byte("{}\n")); err != nil {
				t.Fatal(err)
			}
			h := startRouterHarness(t, protocol.AgentCodex)
			h.Response(h.Request("initialize", map[string]any{}))
			routedTurn(h, id, textInput("scheduled"))
			h.Response(h.Request("thread/resume", map[string]any{"threadId": id, "approvalsReviewer": "user"}))
			saved := LoadThread(id)
			if saved == nil || len(saved.Turns) != 2 || saved.Turns[0].User != "earlier" || saved.Current().Agent != agent {
				t.Fatalf("the saved conversation is now %+v", saved)
			}
			if agent == protocol.AgentClaude {
				if prompts := agentfake.ReadLog(t, "claude-prompt"); !slices.Contains(prompts, "scheduled") {
					t.Fatalf("Claude's prompts: %q", prompts)
				}
			}
		})
	}
}

// When Codex cannot open the conversation, the turn fails and the saved
// conversation stays.
func TestATurnThatCannotOpenItsConversationKeepsIt(t *testing.T) {
	agentfake.Setup(t)
	t.Setenv("JARA_FAKE_CODEX_RESUME_ERROR", "no such thread")
	record := &Thread{ID: "saved", CWD: t.TempDir(), Segments: []ThreadSegment{{Agent: protocol.AgentCodex, BackendID: "saved", StartTurn: 1}}}
	if err := StoreThread(record); err != nil {
		t.Fatal(err)
	}
	h := startRouterHarness(t, protocol.AgentCodex)
	h.Response(h.Request("initialize", map[string]any{}))
	answer := h.Response(h.Request("turn/start", map[string]any{"threadId": "saved", "input": textInput("scheduled")}))
	failure, _ := answer["error"].(map[string]any)
	if failure == nil || !strings.Contains(failure["message"].(string), "no such thread") {
		t.Fatalf("answer %v", answer)
	}
	if saved := LoadThread("saved"); saved == nil || saved.Current().BackendID != "saved" {
		t.Fatalf("the saved conversation is now %+v", saved)
	}
}
