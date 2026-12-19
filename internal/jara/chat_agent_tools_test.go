package jara

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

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

// The task list sits above the input: all steps on a large screen, one
// row on a phone; a tap or Ctrl+T flips it, and it leaves after the turn.
func TestChatTaskPlanPinsTheStepsAboveTheInput(t *testing.T) {
	u := &chatUI{thread: "t1"}
	u.acceptChatTaskPlan(json.RawMessage(`{"threadId":"t1","turnId":"x","plan":[{"step":"Read the code","status":"completed"},` +
		`{"step":"Run the tests","status":"inProgress"},{"step":"Fix the bug","status":"pending"}]}`))
	u.acceptChatTaskPlan(json.RawMessage(`{"threadId":"other","plan":[]}`)) // another conversation's
	phone := u.taskPlan.viewLines(true)
	if len(phone) != 1 || phone[0].text != "◐ 2/3 · Run the tests  ▸" || phone[0].kind != "queued-prompt-edit" {
		t.Fatalf("phone row %+v", phone)
	}
	open := u.taskPlan.viewLines(false)
	want := []string{"Tasks 1/3 done  ▾", "  ✓ Read the code", "  ◐ Run the tests", "  ☐ Fix the bug"}
	if len(open) != len(want) {
		t.Fatalf("open list %+v", open)
	}
	for i, line := range open {
		if line.text != want[i] {
			t.Fatalf("row %d = %q, want %q", i, line.text, want[i])
		}
	}
	if again := u.taskPlan.viewLines(false); &again[0] != &open[0] {
		t.Fatal("an unchanged list was built again")
	}
	u.toggleTaskPlan()
	if lines := u.taskPlan.viewLines(false); len(lines) != 1 {
		t.Fatalf("closed on a large screen: %+v", lines)
	}
	if lines := u.taskPlan.viewLines(true); len(lines) != 4 {
		t.Fatalf("opened on a phone: %+v", lines)
	}

	frame := renderChatView(chatViewModel{Plan: u.taskPlan.viewLines(true), Composer: ""}, 60, 24, menuPalette{}, false)
	row := -1
	for i, line := range frame.Lines {
		if strings.Contains(line, "◐ Run the tests") {
			row = i
		}
	}
	if row < 0 || frame.target(row, 3) != "tasks" {
		t.Fatalf("the list is not shown or not tappable:\n%s", strings.Join(frame.Lines, "\n"))
	}

	ended := time.Now()
	u.taskPlan.turnEnded(ended)
	if u.taskPlan.settle(ended.Add(time.Second)) || u.taskPlan.viewLines(true) == nil {
		t.Fatal("the list left right after the turn")
	}
	if !u.taskPlan.settle(ended.Add(chatTaskPlanLinger)) || u.taskPlan.viewLines(true) != nil {
		t.Fatal("the list stayed after the turn")
	}
}

func TestChatTaskPlanWindowsLongListsAndSaysWhenDone(t *testing.T) {
	var p chatTaskPlan
	u := &chatUI{thread: "t"}
	var steps []string
	for i := range 12 {
		status := "completed"
		if i == 9 {
			status = "inProgress"
		} else if i > 9 {
			status = "pending"
		}
		steps = append(steps, `{"step":"step `+string(rune('a'+i))+`","status":"`+status+`"}`)
	}
	u.acceptChatTaskPlan(json.RawMessage(`{"threadId":"t","plan":[` + strings.Join(steps, ",") + `]}`))
	p = u.taskPlan
	lines := p.viewLines(false)
	if len(lines) != chatTaskPlanRows || !strings.Contains(strings.Join(chatViewLineTexts(lines), "|"), "◐ step j") ||
		!strings.HasPrefix(lines[len(lines)-1].text, "  … ") {
		t.Fatalf("long list %q", chatViewLineTexts(lines))
	}
	u.acceptChatTaskPlan(json.RawMessage(`{"threadId":"t","plan":[{"step":"one","status":"completed"},{"step":"two","status":"completed"}]}`))
	if lines := u.taskPlan.viewLines(true); lines[0].text != "✓ 2/2 · all done  ▸" {
		t.Fatalf("finished list %q", lines[0].text)
	}
}

func chatTestReview() *agentrouter.ReviewResult {
	return &agentrouter.ReviewResult{Review: "- main.go:3 — broken() does nothing", Agent: "claude", Scope: "uncommitted changes"}
}

func chatViewLineTexts(lines []chatViewLine) []string {
	var out []string
	for _, line := range lines {
		out = append(out, line.text)
	}
	return out
}

// /context reports the window's fill and what the agent says fills it.
func TestChatContextReportsTheBreakdownAndSuggestsCompacting(t *testing.T) {
	u := &chatUI{thread: "t1", effectiveModel: "gpt-x"}
	if report := u.contextReport(); !strings.Contains(report, "Not reported yet") {
		t.Fatalf("before any call: %s", report)
	}
	u.acceptChatTokenUsage(json.RawMessage(`{"threadId":"t1","tokenUsage":{"modelContextWindow":200000,` +
		`"last":{"totalTokens":150000,"inputTokens":146000,"cachedInputTokens":120000,"outputTokens":4000,"reasoningOutputTokens":2500},` +
		`"total":{"totalTokens":900000,"inputTokens":880000,"cachedInputTokens":700000,"outputTokens":20000}}}`))
	report := u.contextReport()
	for _, want := range []string{"Codex · gpt-x", "150k of 200k tokens · 75% used, 25% left", "Prompt         146k", "120k  82% reused",
		"Answer           4k", "reasoning      2k", "All calls in this conversation: 900k", "Unknown: how the prompt splits", "/compact summarizes"} {
		if !strings.Contains(report, want) {
			t.Fatalf("report lacks %q:\n%s", want, report)
		}
	}
	u.effectiveModel = "claude/opus"
	u.acceptChatTokenUsage(json.RawMessage(`{"threadId":"t1","tokenUsage":{"modelContextWindow":200000,` +
		`"last":{"totalTokens":20000,"inputTokens":19000,"cachedInputTokens":0,"outputTokens":1000}}}`))
	report = u.contextReport()
	if !strings.Contains(report, "not reported apart from the answer") || strings.Contains(report, "summarizes") || strings.Contains(report, "All calls") {
		t.Fatalf("Claude Code report:\n%s", report)
	}
}

func TestCtrlTOpensTheTaskList(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	term.u.thread = "thread-test"
	term.u.acceptChatTaskPlan(json.RawMessage(`{"plan":[{"step":"a","status":"pending"},{"step":"b","status":"pending"}]}`))
	typeChatKeys(t, term, "\x14")
	if !term.u.taskPlan.toggled {
		t.Fatal("Ctrl+T did not flip the task list")
	}
	typeChatKeys(t, term, "\x06")
	if term.u.taskPlan.toggled != true || !term.search.active {
		t.Fatal("Ctrl+F no longer searches")
	}
}
