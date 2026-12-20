package agentrouter

import (
	"os"
	"path/filepath"
	"testing"

	"krystof.liskovec/jara/internal/agentfake"
	"krystof.liskovec/jara/internal/protocol"
)

// listedModels asks the router for its model list and returns the IDs.
func listedModels(t *testing.T, h *agentfake.Harness) []string {
	t.Helper()
	answer := h.Response(h.Request("model/list", map[string]any{"limit": 50}))
	result, ok := answer["result"].(map[string]any)
	if !ok {
		t.Fatalf("model/list answered %v", answer)
	}
	var ids []string
	for _, entry := range result["data"].([]any) {
		ids = append(ids, entry.(map[string]any)["id"].(string))
	}
	return ids
}

func hasModel(ids []string, id string) bool {
	for _, have := range ids {
		if have == id {
			return true
		}
	}
	return false
}

func TestModelListOffersOnlySignedInAgents(t *testing.T) {
	agentfake.Setup(t)
	h := startRouterHarness(t, protocol.AgentCodex)
	h.Response(h.Request("initialize", map[string]any{}))
	if ids := listedModels(t, h); !hasModel(ids, "gpt-x") || !hasModel(ids, protocol.ClaudeBaseModel) {
		t.Fatalf("both signed in: %v", ids)
	}
	if err := os.Remove(filepath.Join(os.Getenv("JARA_DATA"), "auth", "claude-token")); err != nil {
		t.Fatal(err)
	}
	if ids := listedModels(t, h); !hasModel(ids, "gpt-x") || hasModel(ids, protocol.ClaudeBaseModel) {
		t.Fatalf("Claude Code has no login: %v", ids)
	}
}

func TestSignedOutCodexGivesWayToClaude(t *testing.T) {
	agentfake.Setup(t)
	t.Setenv("JARA_FAKE_CODEX_SIGNED_OUT", "1")
	h := startRouterHarness(t, protocol.AgentCodex)
	h.Response(h.Request("initialize", map[string]any{}))
	defaults := h.Response(h.Request("jara/defaultModel/get", map[string]any{}))
	if agent := defaults["result"].(map[string]any)["agent"]; agent != protocol.AgentClaude {
		t.Fatalf("new conversations start on %v, want Claude", agent)
	}
	if ids := listedModels(t, h); hasModel(ids, "gpt-x") || !hasModel(ids, protocol.ClaudeBaseModel) {
		t.Fatalf("Codex has no login: %v", ids)
	}
}
