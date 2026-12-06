package agentrouter

import (
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/protocol"
)

// A goal continuation that cannot start Claude Code blocks the goal and says
// why, instead of leaving it active with nothing driving it.
func TestGoalContinuationThatCannotStartBlocksTheGoal(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	t.Setenv("JARA_CLAUDE_BIN", filepath.Join(t.TempDir(), "missing-claude"))
	thread := &Thread{ID: "th", CWD: t.TempDir(), Goal: &protocol.ThreadGoal{Objective: "ship it", Status: "active"},
		Segments: []ThreadSegment{{Agent: protocol.AgentClaude, BackendID: "b1"}}}
	out := &lockedBuffer{}
	r := &agentRouter{out: out, threads: map[string]*Thread{"th": thread}}
	r.continueGoal("th")
	if thread.Goal.Status != "blocked" || thread.claude.goalTurn || len(thread.Turns) != 0 {
		t.Fatalf("goal %+v, goal turn %v, transcript %+v", thread.Goal, thread.claude.goalTurn, thread.Turns)
	}
	failure := out.waitFor(t, func(m map[string]any) bool { return m["method"] == "error" })
	if params := failure["params"].(map[string]any); params["threadId"] != "th" ||
		!strings.Contains(params["error"].(map[string]any)["message"].(string), "continuing toward the goal") {
		t.Fatalf("failure %v", failure)
	}
}
