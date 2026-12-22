package agentrouter

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/agentfake"
	"krystof.liskovec/jara/internal/protocol"
)

// The model list names the version each Claude alias stands for; one Claude
// Code says nothing of keeps its plain name. Older versions follow, each with
// the reasoning levels it has.
func TestClaudeModelsAreListedWithTheirVersions(t *testing.T) {
	agentfake.Setup(t)
	t.Setenv("ANTHROPIC_DEFAULT_SONNET_MODEL", "claude-sonnet-5-5")
	claudeModels.of, claudeModels.listed = "", nil
	h := startRouterHarness(t, protocol.AgentCodex)
	h.Response(h.Request("initialize", map[string]any{}))
	for range 2 {
		names, efforts := map[string]any{}, map[string]int{}
		var ids []string
		answer := h.Response(h.Request("model/list", map[string]any{"limit": 50}))
		for _, entry := range answer["result"].(map[string]any)["data"].([]any) {
			model := entry.(map[string]any)
			id := model["id"].(string)
			ids = append(ids, id)
			names[id] = model["displayName"]
			levels, _ := model["supportedReasoningEfforts"].([]any)
			efforts[id] = len(levels)
		}
		for id, want := range map[string]string{"gpt-x": "GPT X", "claude/opus": "Claude Opus 5.6", "claude/sonnet": "Claude Sonnet 5.5",
			"claude/haiku": "Claude Haiku 5.5", "claude/fable": "Claude Fable",
			"claude/claude-opus-5-5": "Claude Opus 5.5", "claude/claude-haiku-4-5-20251001": "Claude Haiku 4.5"} {
			if names[id] != want {
				t.Errorf("%s is listed as %v, want %s", id, names[id], want)
			}
		}
		if len(ids) != 7 { // Opus 5.6 only once, as claude/opus
			t.Errorf("listed %v", ids)
		}
		if efforts["claude/opus"] != 5 || efforts["claude/claude-opus-5-5"] != 4 || efforts["claude/claude-haiku-4-5-20251001"] != 0 {
			t.Errorf("reasoning levels: %v", efforts)
		}
	}
	if asked := len(agentfake.ReadLog(t, "claude-models")); asked != 1 {
		t.Errorf("Claude Code was asked %d times", asked)
	}
	// It learned of more versions.
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	for range 2 {
		if err := os.WriteFile(filepath.Join(config, ".claude.json"), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
		h.Response(h.Request("model/list", map[string]any{"limit": 50}))
	}
	if asked := len(agentfake.ReadLog(t, "claude-models")); asked != 3 {
		t.Errorf("Claude Code was asked %d times, want again after each change", asked)
	}
}
