package agentrouter

import (
	"fmt"
	"testing"
)

// Claude Code's TodoWrite list becomes the task list Codex reports.
func TestClaudeTodoWriteBecomesAPlanUpdate(t *testing.T) {
	plan := claudeTodoPlan(map[string]any{"todos": []any{
		map[string]any{"content": "Read the code", "activeForm": "Reading the code", "status": "completed"},
		map[string]any{"content": "Run the tests", "activeForm": "Running the tests", "status": "in_progress"},
		map[string]any{"activeForm": "Fixing the bug", "status": "pending"},
		map[string]any{"status": "pending"}, // no text: left out
		"not a todo",
	}})
	if got := fmt.Sprint(plan); got != "[map[status:completed step:Read the code] map[status:inProgress step:Run the tests] map[status:pending step:Fixing the bug]]" {
		t.Fatalf("plan %s", got)
	}
}

func TestClaudeContextBreakdownMatchesCodexTokenUsage(t *testing.T) {
	got := claudeContextBreakdown(1500, claudeUsage{Input: 100, CacheRead: 1000, CacheCreation: 200, Output: 200})
	if fmt.Sprint(got) != "map[cachedInputTokens:1000 inputTokens:1300 outputTokens:200 totalTokens:1500]" {
		t.Fatalf("breakdown %v", got)
	}
}
