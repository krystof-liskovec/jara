package jara

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// limitFailure is a turn of thread ended by the usage limit.
func limitFailure(t *testing.T, thread, turn string) appMessage {
	t.Helper()
	return appMessage{Method: "turn/completed", Params: json.RawMessage(jsonString(t, map[string]any{"threadId": thread, "turn": map[string]any{
		"id": turn, "status": "failed", "error": map[string]any{"message": "stopped", "codexErrorInfo": "usageLimitExceeded"}}}))}
}

func limitsUntil(reset time.Time) map[string]any {
	return map[string]any{"rateLimits": map[string]any{"rateLimitReachedType": "primary", "primary": map[string]any{"usedPercent": 100, "resetsAt": reset.Unix()}}}
}

var limitsFree = map[string]any{"rateLimits": map[string]any{"primary": map[string]any{"usedPercent": 1, "resetsAt": 1}}}

type limitQueue struct {
	t  *testing.T
	m  *chatScheduleManager
	in bytes.Buffer
	mu sync.Mutex
}

// tick is the session's tick; it returns what was sent to the agent.
func (q *limitQueue) tick() []map[string]any {
	q.t.Helper()
	q.in.Reset()
	idle := func() bool { return false }
	if err := q.m.startDue(&q.in, &q.mu, idle); err != nil {
		q.t.Fatal(err)
	}
	if err := q.m.checkLimits(&q.in, &q.mu, idle); err != nil {
		q.t.Fatal(err)
	}
	var sent []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(q.in.String()), "\n") {
		var message map[string]any
		if json.Unmarshal([]byte(line), &message) == nil {
			sent = append(sent, message)
		}
	}
	return sent
}

// one is a tick that sends one request of method; it returns its ID and text.
func (q *limitQueue) one(method string) (id, text string) {
	q.t.Helper()
	sent := q.tick()
	if len(sent) != 1 || sent[0]["method"] != method {
		q.t.Fatalf("sent %v, want one %s", sent, method)
	}
	if input, ok := sent[0]["params"].(map[string]any)["input"].([]any); ok {
		text, _ = input[0].(map[string]any)["text"].(string)
	}
	return sent[0]["id"].(string), text
}

func (q *limitQueue) quiet() {
	q.t.Helper()
	if sent := q.tick(); len(sent) != 0 {
		q.t.Fatalf("sent while the limit lasts: %v", sent)
	}
}

func (q *limitQueue) fail(turn string) {
	q.t.Helper()
	id, _ := q.one("turn/start")
	q.m.handleAppMessage(appResponse(q.t, id, map[string]any{"turn": map[string]string{"id": turn}}, ""))
	q.m.handleAppMessage(limitFailure(q.t, "th", turn))
}

func newLimitQueue(t *testing.T, prompts ...string) *limitQueue {
	t.Helper()
	q := &limitQueue{t: t, m: newTestScheduleManager(t)}
	for _, prompt := range prompts {
		if err := q.m.enqueue("th", prompt, nil); err != nil {
			t.Fatal(err)
		}
	}
	return q
}

func TestAUsageLimitHoldsTheQueueUntilItsReset(t *testing.T) {
	q := newLimitQueue(t, "first", "second", "third")
	var notices []string
	q.m.limits.onWait = func(message string) { notices = append(notices, message) }
	q.fail("T1")
	if queued := q.m.queuedPrompts(); len(queued) != 3 || queued[0].Prompt != "first" || queued[2].WaitUntil.IsZero() {
		t.Fatalf("queue %+v", queued)
	}
	id, _ := q.one("account/rateLimits/read")
	q.quiet() // no second question while the first is out
	reset := time.Now().Add(2 * time.Hour)
	q.m.handleAppMessage(appResponse(t, id, limitsUntil(reset), ""))
	q.quiet()
	if len(notices) != 1 || !strings.Contains(notices[0], "in about 2h 0m") {
		t.Fatalf("notices %q", notices)
	}

	// The hold moves with the jobs to another session.
	moved, err := newChatScheduleManager(q.m.path)
	if err != nil {
		t.Fatal(err)
	}
	q.m = moved
	q.quiet()
	if queued := q.m.queuedPrompts(); queued[1].WaitUntil.Unix() != reset.Unix() {
		t.Fatalf("queue after a move %+v", queued)
	}

	// Past the reset the agent is asked again, then the prompt is finished
	// and the others follow as they are.
	q.m.heldLocked("th").WaitUntil = time.Now().Add(-time.Second)
	id, _ = q.one("account/rateLimits/read")
	q.m.handleAppMessage(appResponse(t, id, limitsFree, ""))
	id, text := q.one("turn/start")
	if !strings.Contains(text, "Continue the task from where you stopped") || !strings.HasSuffix(text, "first") {
		t.Fatalf("the interrupted prompt was sent as %q", text)
	}
	q.m.handleAppMessage(appResponse(t, id, map[string]any{"turn": map[string]string{"id": "T2"}}, ""))
	q.m.handleAppMessage(turnCompleted(t, "T2", "completed"))
	if _, text = q.one("turn/start"); text != "second" {
		t.Fatalf("then %q", text)
	}
}

// An agent that sees no limit while the turns still meet one is not tried
// in a tight loop.
func TestALimitTheAgentDoesNotSeeIsTriedLessAndLess(t *testing.T) {
	q := newLimitQueue(t, "first")
	q.fail("T1")
	id, _ := q.one("account/rateLimits/read")
	q.m.handleAppMessage(appResponse(t, id, limitsFree, ""))
	q.fail("T2")
	if wait := time.Until(q.m.queuedPrompts()[0].WaitUntil); wait < 50*time.Second || wait > chatLimitUnknown {
		t.Fatalf("waits %s", wait)
	}
	q.quiet()
}

func TestTheHoldFollowsTheUsersTurns(t *testing.T) {
	q := newLimitQueue(t, "queued")
	q.m.handleAppMessage(limitFailure(t, "other", "T0")) // another conversation
	if !q.m.queuedPrompts()[0].WaitUntil.IsZero() {
		t.Fatal("another conversation's limit holds this one")
	}
	q.m.handleAppMessage(limitFailure(t, "th", "T1")) // the user's own turn
	id, _ := q.one("account/rateLimits/read")
	q.m.handleAppMessage(appResponse(t, id, limitsUntil(time.Now().Add(time.Hour)), ""))
	q.quiet()
	// A turn that works, on another model say, shows the limit may be over.
	q.m.handleAppMessage(appMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"th","turn":{"id":"T2","status":"completed"}}`)})
	id, _ = q.one("account/rateLimits/read")
	q.m.handleAppMessage(appResponse(t, id, limitsFree, ""))
	if _, text := q.one("turn/start"); text != "queued" {
		t.Fatalf("a prompt that never started was sent as %q", text)
	}
}

func TestRemovingTheHeldPromptKeepsTheOthersWaiting(t *testing.T) {
	q := newLimitQueue(t, "first", "second")
	q.fail("T1")
	id, _ := q.one("account/rateLimits/read")
	q.m.handleAppMessage(appResponse(t, id, limitsUntil(time.Now().Add(time.Hour)), ""))
	if _, err := q.m.handleClientRequest("jara/queue/remove", json.RawMessage(`{"id":"`+q.m.queuedPrompts()[0].ID+`"}`), "th"); err != nil {
		t.Fatal(err)
	}
	q.quiet()
	q.m.heldLocked("th").WaitUntil = time.Now()
	id, _ = q.one("account/rateLimits/read")
	q.m.handleAppMessage(appResponse(t, id, limitsFree, ""))
	if _, text := q.one("turn/start"); text != "second" {
		t.Fatalf("sent %q", text)
	}
}

// Through the session: one failed turn, then a question, and the window's
// queue says what it waits for.
func TestTheSessionStopsItsQueueAtAUsageLimit(t *testing.T) {
	h := startDaemonHarness(t, daemonHarnessOptions{state: chatDaemonState{Conversation: "th", ThreadLoaded: true}})
	reset := time.Now().Add(time.Hour)
	h.server.setHandler(func(f *fakeAppServer, message map[string]any) {
		switch message["method"] {
		case "turn/start":
			f.emit(map[string]any{"id": message["id"], "result": map[string]any{"turn": map[string]any{"id": "T"}}})
			f.emit(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": "th", "turn": map[string]any{"id": "T"}}})
			f.emit(limitFailureLine)
		case "account/rateLimits/read":
			f.emit(map[string]any{"id": message["id"], "result": limitsUntil(reset)})
		}
	})
	client, _ := h.attach()
	for i, prompt := range []string{"one", "two"} {
		client.send(map[string]any{"id": i + 1, "method": "jara/queue/add", "params": map[string]any{"threadId": "th", "prompt": prompt}})
	}
	h.server.nextMethod("turn/start")
	h.server.nextMethod("account/rateLimits/read")
	ui := newChatCommandTestUI(&bytes.Buffer{}, &bytes.Buffer{})
	ui.thread = "th"
	want := "Queued · 2 · usage limit until " + reset.Local().Format("15:04")
	for lines := ui.queueViewLines(0); len(lines) != 3 || !strings.HasPrefix(lines[0].text, want); lines = ui.queueViewLines(0) {
		if message := client.next(); message["method"] == "jara/queue/updated" {
			ui.acceptQueueUpdate(json.RawMessage(jsonString(t, message["params"])))
		}
	}
	time.Sleep(2500 * time.Millisecond) // two more ticks
	select {
	case message := <-h.server.received:
		t.Fatalf("sent during the limit: %v", message)
	default:
	}
}

var limitFailureLine = map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "th", "turn": map[string]any{
	"id": "T", "status": "failed", "error": map[string]any{"message": "stopped", "codexErrorInfo": "usageLimitExceeded"}}}}
