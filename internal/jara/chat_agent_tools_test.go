package jara

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/agentrouter"
)

// /review asks the other agent and shows its findings as a block of their
// own; /review send hands them to the conversation's agent.
func TestChatReviewAsksTheOtherAgentAndOffersToSendTheFindings(t *testing.T) {
	t.Setenv("TMUX", "")
	var out, wire bytes.Buffer
	u := newChatCommandTestUI(&out, &wire)
	u.cwd, u.effectiveModel = "/w", "gpt-x"
	if err := u.runChatReviewCommand("error handling"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"method":"jara/review"`, `"agent":"claude"`, `"focus":"error handling"`, `"cwd":"/w"`} {
		if !strings.Contains(wire.String(), want) {
			t.Fatalf("request lacks %s: %s", want, wire.String())
		}
	}
	if err := u.runChatReviewCommand(""); err != nil || !strings.Contains(out.String(), "already running") {
		t.Fatalf("a second review while one runs: %v %q", err, out.String())
	}
	var id string
	for key, pending := range u.pending {
		if pending.method == chatReviewMethod {
			id = key
		}
	}
	m := appMessage{ID: json.RawMessage(id), Result: json.RawMessage(`{"review":"- main.go:3 — broken() does nothing","agent":"claude",` +
		`"scope":"uncommitted changes","files":2,"added":3,"deleted":1}`)}
	if !u.acceptChatExtraResponse(m, u.pending[id]) {
		t.Fatal("the review reply was not handled")
	}
	for _, want := range []string{"main.go:3 — broken() does nothing", "Reviewed the uncommitted changes · 2 files +3 −1", "/review send asks Codex"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("review block lacks %q:\n%s", want, out.String())
		}
	}
	if u.review.running || u.review.last == nil {
		t.Fatalf("review state %+v", u.review)
	}

	u.effectiveModel = "claude/opus"
	wire.Reset()
	if err := u.runChatReviewCommand("codex"); err != nil || !strings.Contains(wire.String(), `"agent":"codex"`) || !strings.Contains(wire.String(), `"focus":""`) {
		t.Fatalf("an explicit reviewer: %v %s", err, wire.String())
	}
	u.review.running = false
	u.effectiveModel = "gpt-x"
	if err := u.runChatReviewCommand(""); err != nil {
		t.Fatal(err)
	}
	lines := expandChatTranscript([]chatViewMessage{{Role: chatReviewRole("claude"), Text: "findings"}}, 80)
	if len(lines) == 0 || !strings.Contains(lines[0].text, "◆ Review by Claude Code") {
		t.Fatalf("review header %+v", lines)
	}
}

func TestChatReviewSendHandsTheFindingsToTheMainAgent(t *testing.T) {
	t.Setenv("TMUX", "")
	var out, wire bytes.Buffer
	u := newChatCommandTestUI(&out, &wire)
	if err := u.runChatReviewCommand("send"); err != nil || !strings.Contains(out.String(), "No review to send") {
		t.Fatalf("nothing to send: %v %q", err, out.String())
	}
	u.connected = true
	u.review.last = chatTestReview()
	if err := u.runChatReviewCommand("send"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(wire.String(), `"method":"turn/start"`) || !strings.Contains(wire.String(), "Claude Code reviewed the uncommitted changes") ||
		!strings.Contains(wire.String(), "main.go:3") || u.review.last != nil {
		t.Fatalf("sent %s", wire.String())
	}
}

func chatTestReview() *agentrouter.ReviewResult {
	return &agentrouter.ReviewResult{Review: "- main.go:3 — broken() does nothing", Agent: "claude", Scope: "uncommitted changes"}
}
