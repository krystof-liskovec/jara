package jara

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"krystof.liskovec/jara/internal/protocol"
)

func TestChatNearestReasoningAcrossProviders(t *testing.T) {
	options := func(values ...string) *protocol.CodexModel {
		model := &protocol.CodexModel{DefaultReasoningEffort: "medium"}
		for _, value := range values {
			model.SupportedReasoningEfforts = append(model.SupportedReasoningEfforts, protocol.ReasoningEffortOption{Value: value})
		}
		return model
	}
	claude, codex := options("low", "medium", "high", "xhigh", "max"), options("minimal", "low", "medium", "high", "xhigh")
	for _, c := range []struct {
		model        *protocol.CodexModel
		effort, want string
	}{{claude, "minimal", "low"}, {codex, "max", "xhigh"}, {claude, "high", "high"}, {codex, "turbo", "medium"}, {options("low", "high"), "medium", "low"}} {
		if got := chatNearestReasoning(c.model, c.effort); got != c.want {
			t.Errorf("%s: got %s, want %s", c.effort, got, c.want)
		}
	}
}

func TestCrunchContinuesOnTheFallbackModel(t *testing.T) {
	m, err := newChatCrunchManager(filepath.Join(t.TempDir(), "crunch.json"))
	if err != nil {
		t.Fatal(err)
	}
	m.job = &chatCrunchJob{ID: "cr-1", ThreadID: "t1", Mode: "prompt", Prompt: "do it", Status: "running", Started: true, TurnID: "turn-1", Fallback: "claude/opus"}
	var input bytes.Buffer
	var mu sync.Mutex
	idle := func() bool { return false }
	m.handleAppMessage(appMessage{Method: "turn/completed", Params: json.RawMessage(`{"turn":{"id":"turn-1","status":"failed","error":{"message":"limit","codexErrorInfo":"usageLimitExceeded"}}}`)}, &input, &mu, idle)
	if m.job.Status != "pending" || !m.job.FellBack {
		t.Fatalf("crunch must continue on the fallback: %+v", m.job)
	}
	if err = m.tick(&input, &mu, idle); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(input.String(), `"model":"claude/opus"`) {
		t.Fatalf("continuation must use the fallback model: %s", input.String())
	}
	m.job.Status, m.job.TurnID = "running", "turn-2"
	m.handleAppMessage(appMessage{Method: "turn/completed", Params: json.RawMessage(`{"turn":{"id":"turn-2","status":"failed","error":{"message":"limit","codexErrorInfo":"usageLimitExceeded"}}}`)}, &input, &mu, idle)
	if m.job.Status != "waitingUsage" {
		t.Fatalf("a second limit waits for the reset: %+v", m.job)
	}
}

func TestTurnRetriesOnTheFallbackModelOnce(t *testing.T) {
	t.Setenv("TMUX", "")
	var output, sent bytes.Buffer
	u := &chatUI{out: &output, c: &appConnection{encoder: json.NewEncoder(&sent)}, thread: "t1", threadReady: true,
		pending: map[string]chatPending{}, pendingTurnModels: map[string]chatTurnRequest{},
		effectiveModel: "gpt-x", defaults: &protocol.DefaultModels{Fallback: "claude/opus"}}
	if err := u.sendPrompt("fix the bug"); err != nil {
		t.Fatal(err)
	}
	if err := u.response(appMessage{ID: json.RawMessage(`1`), Result: json.RawMessage(`{"turn":{"id":"own-1"}}`)}); err != nil {
		t.Fatal(err)
	}
	u.busy = false
	limit := func(turn string) json.RawMessage {
		return json.RawMessage(`{"turn":{"id":"` + turn + `","status":"failed","error":{"message":"You've hit your usage limit","codexErrorInfo":"usageLimitExceeded"}}}`)
	}
	// A turn another window or the session started is not this window's to retry.
	if retried, _ := u.retryOnFallback(limit("other")); retried || strings.Count(sent.String(), "fix the bug") != 1 {
		t.Fatalf("retried a turn this window did not start: %s", sent.String())
	}
	retried, err := u.retryOnFallback(limit("own-1"))
	if err != nil || !retried || !strings.Contains(sent.String(), `"model":"claude/opus"`) || strings.Count(sent.String(), "fix the bug") != 2 {
		t.Fatalf("retry: %v %v %s", retried, err, sent.String())
	}
	if err := u.response(appMessage{ID: json.RawMessage(`2`), Result: json.RawMessage(`{"turn":{"id":"own-2"}}`)}); err != nil {
		t.Fatal(err)
	}
	u.busy = false
	u.effectiveModel = "gpt-x"
	if again, _ := u.retryOnFallback(limit("own-2")); again {
		t.Fatal("a prompt is retried on the fallback only once")
	}
}
