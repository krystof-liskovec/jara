package agentrouter

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/agentfake"
	"krystof.liskovec/jara/internal/protocol"
)

// reviewRepo is a Git checkout with one committed file, changed since.
func reviewRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-qm", "first")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc broken() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("untracked\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func startedThread(t *testing.T, h *agentfake.Harness, cwd string) string {
	t.Helper()
	h.Response(h.Request("initialize", map[string]any{}))
	started := h.Response(h.Request("thread/start", map[string]any{"cwd": cwd}))
	return started["result"].(map[string]any)["thread"].(map[string]any)["id"].(string)
}

// A Codex conversation gets its second opinion from Claude Code, which may
// only read files and saves nothing.
func TestAgentRouterReviewsCodexWorkWithClaude(t *testing.T) {
	agentfake.Setup(t)
	repo := reviewRepo(t)
	h := startRouterHarness(t, protocol.AgentCodex)
	thread := startedThread(t, h, repo)
	reply := h.Response(h.Request("jara/review", map[string]any{"threadId": thread, "focus": "error handling"}))
	result, _ := reply["result"].(map[string]any)
	if result == nil {
		t.Fatalf("review reply %v", reply)
	}
	review, _ := result["review"].(string)
	if result["agent"] != protocol.AgentClaude || result["scope"] != "uncommitted changes" || result["files"] != 2.0 {
		t.Fatalf("review result %v", result)
	}
	for _, want := range []string{"claude btw: ", "diff --git a/main.go", "func broken", "new.txt", "focus on: error handling", "Correctness bugs"} {
		if !strings.Contains(review, want) {
			t.Fatalf("review prompt lacks %q:\n%s", want, review)
		}
	}
	args := agentfake.ReadLog(t, "claude-btw")
	if len(args) != 1 || !strings.Contains(args[0], "--tools Read,Grep,Glob") || strings.Contains(args[0], "--resume") {
		t.Fatalf("Claude review must run read-only in a fresh unsaved session: %q", args)
	}
	if staged, _ := exec.Command("git", "-C", repo, "diff", "--cached", "--name-only").Output(); len(staged) != 0 {
		t.Fatalf("the review staged files: %s", staged)
	}
}

// A Claude Code conversation gets its second opinion from Codex, in a
// read-only thread whose messages stay out of the conversation.
func TestAgentRouterReviewsClaudeWorkWithCodex(t *testing.T) {
	agentfake.Setup(t)
	repo := reviewRepo(t)
	h := startRouterHarness(t, protocol.AgentClaude)
	thread := startedThread(t, h, repo)
	id := h.Request("jara/review", map[string]any{"threadId": thread})
	reply, seen := h.WaitFor(func(m map[string]any) bool { v, ok := m["id"].(float64); return ok && v == id })
	result, _ := reply["result"].(map[string]any)
	if result == nil || result["agent"] != protocol.AgentCodex || !strings.HasPrefix(result["review"].(string), "codex: ") {
		t.Fatalf("review reply %v", reply)
	}
	for _, m := range seen {
		if m["method"] != nil {
			t.Fatalf("the review's messages leaked into the conversation: %v", m)
		}
	}
	if started := agentfake.ReadLog(t, "codex-thread-start"); len(started) != 1 || started[0] != repo+"|read-only|never" {
		t.Fatalf("Codex review thread %q", started)
	}
}

func TestAgentRouterReviewExplainsWhatIsMissing(t *testing.T) {
	agentfake.Setup(t)
	h := startRouterHarness(t, protocol.AgentCodex)
	clean := t.TempDir()
	if out, err := exec.Command("git", "-C", clean, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	thread := startedThread(t, h, clean)
	reply := h.Response(h.Request("jara/review", map[string]any{"threadId": thread}))
	if failure, _ := reply["error"].(map[string]any); failure == nil || failure["message"] != reviewNothingText {
		t.Fatalf("a clean checkout: %v", reply)
	}
	reply = h.Response(h.Request("jara/review", map[string]any{"threadId": thread, "agent": "gemini"}))
	if failure, _ := reply["error"].(map[string]any); failure == nil || !strings.Contains(failure["message"].(string), "codex or claude") {
		t.Fatalf("an unknown reviewer: %v", reply)
	}
	t.Setenv("JARA_CLAUDE_BIN", filepath.Join(t.TempDir(), "missing"))
	reply = h.Response(h.Request("jara/review", map[string]any{"threadId": thread, "agent": "claude"}))
	if failure, _ := reply["error"].(map[string]any); failure == nil || !strings.Contains(failure["message"].(string), "not installed") {
		t.Fatalf("Claude Code missing: %v", reply)
	}
}

func TestTrimReviewDiffKeepsWholeFilesAndNamesTheRest(t *testing.T) {
	diff := "diff --git a/one.go b/one.go\n+one\n" + "diff --git a/two.go b/two.go\n+" + strings.Repeat("x", 200) + "\n"
	trimmed, cut := trimReviewDiff(diff, 60)
	if !cut || !strings.Contains(trimmed, "+one") || strings.Contains(trimmed, "xxxx") || !strings.Contains(trimmed, "in two.go") {
		t.Fatalf("trimmed diff:\n%s", trimmed)
	}
	if same, cut := trimReviewDiff(diff, len(diff)); cut || same != diff {
		t.Fatal("a diff within the limit was changed")
	}
}
