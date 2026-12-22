package agentrouter

import (
	"testing"

	"krystof.liskovec/jara/internal/agentfake"
	"krystof.liskovec/jara/internal/protocol"
)

// The model list names the version each Claude alias stands for; one Claude
// Code says nothing of keeps its plain name.
func TestClaudeModelsAreListedWithTheirVersions(t *testing.T) {
	agentfake.Setup(t)
	t.Setenv("ANTHROPIC_DEFAULT_SONNET_MODEL", "claude-sonnet-5-5")
	claudeVersions.of, claudeVersions.models = "", nil
	h := startRouterHarness(t, protocol.AgentCodex)
	h.Response(h.Request("initialize", map[string]any{}))
	for range 2 {
		names := map[string]any{}
		answer := h.Response(h.Request("model/list", map[string]any{"limit": 50}))
		for _, entry := range answer["result"].(map[string]any)["data"].([]any) {
			model := entry.(map[string]any)
			names[model["id"].(string)] = model["displayName"]
		}
		for id, want := range map[string]string{"gpt-x": "GPT X", "claude/opus": "Claude Opus 5.6", "claude/sonnet": "Claude Sonnet 5.5",
			"claude/haiku": "Claude Haiku 5.5", "claude/fable": "Claude Fable"} {
			if names[id] != want {
				t.Errorf("%s is listed as %v, want %s", id, names[id], want)
			}
		}
	}
	if asked := len(agentfake.ReadLog(t, "claude-models")); asked != 1 {
		t.Errorf("Claude Code was asked %d times", asked)
	}
}
