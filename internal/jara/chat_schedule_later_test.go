package jara

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func laterPending(m *chatScheduleManager) (jobs []chatSchedule) {
	for _, job := range m.list("") {
		if job.Agent && job.Status == "pending" {
			jobs = append(jobs, job)
		}
	}
	return jobs
}

func TestFollowUpsAreBounded(t *testing.T) {
	m := newTestScheduleManager(t)
	for _, bad := range []struct {
		thread, prompt string
		minutes        int
	}{{"", "x", 5}, {"th", " ", 5}, {"th", "x", 0}, {"th", "x", -5}, {"th", "x", chatLaterMinutes + 1}, {"th", strings.Repeat("x", maxBackgroundPrompt+1), 5}} {
		if _, err := m.later(bad.thread, bad.prompt, bad.minutes); err == nil {
			t.Errorf("took %q in %d minutes", bad.thread, bad.minutes)
		}
	}
	if _, err := m.add("th", "the user's", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	// A new one takes the place of the waiting one and does not count twice.
	for _, prompt := range []string{"first", "second"} {
		if job, err := m.later("th", prompt, 5); err != nil || job.Chain != 1 {
			t.Fatalf("%s: %+v %v", prompt, job, err)
		}
	}
	if jobs := laterPending(m); len(jobs) != 1 || jobs[0].Prompt != "second" {
		t.Fatalf("waiting: %+v", jobs)
	}

	run := func(m *chatScheduleManager) (sent string) {
		t.Helper()
		job := laterPending(m)[0]
		makeDue(m, job.ID, time.Second)
		var out bytes.Buffer
		if err := m.startDue(&out, &sync.Mutex{}, func() bool { return false }); err != nil {
			t.Fatal(err)
		}
		m.handleAppMessage(appResponse(t, "jara-schedule-start-"+job.ID, map[string]any{"turn": map[string]string{"id": "turn"}}, ""))
		m.handleAppMessage(turnCompleted(t, "turn", "completed"))
		return out.String()
	}
	if sent := run(m); !strings.Contains(sent, "follow-up you set yourself") || !strings.Contains(sent, "The user did not write it") || !strings.Contains(sent, `\nsecond`) {
		t.Fatalf("sent %s", sent)
	}
	for chain := 2; chain <= chatLaterChain; chain++ {
		if job, err := m.later("th", "again", 5); err != nil || job.Chain != chain {
			t.Fatalf("%d: %+v %v", chain, job, err)
		}
		run(m)
	}
	// The count outlives the session's process.
	m, err := newChatScheduleManager(m.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.later("th", "again", 5); err == nil || !strings.Contains(err.Error(), "10 times without a word") {
		t.Fatalf("the 11th: %v", err)
	}
	if job, err := m.later("other", "x", 5); err != nil || job.Chain != 1 {
		t.Fatalf("another conversation: %+v %v", job, err)
	}
	// What Jara itself schedules, to continue after a failover, is no word
	// from the user; what the user schedules is.
	if _, err = m.add("th", "continue", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err = m.later("th", "again", 5); err == nil {
		t.Fatal("a continued turn counts as the user's word")
	}
	create, _ := json.Marshal(map[string]any{"threadId": "th", "prompt": "mine", "runAt": time.Now().Add(time.Hour)})
	if _, err = m.handleClientRequest("jara/schedule/create", create, "th"); err != nil {
		t.Fatal(err)
	}
	if job, err := m.later("th", "again", 5); err != nil || job.Chain != 1 {
		t.Fatalf("after the user's word: %+v %v", job, err)
	}
}

func TestTheUserTurnsFollowUpsOff(t *testing.T) {
	m := newTestScheduleManager(t)
	if _, err := m.later("th", "check", 5); err != nil {
		t.Fatal(err)
	}
	if _, err := m.add("th", "the user's", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ set, on string }{{"", "true"}, {"off", "false"}, {"", "false"}} {
		result, err := m.handleClientRequest(chatLaterAgentsMethod, json.RawMessage(`{"set":"`+step.set+`"}`), "th")
		if got, _ := json.Marshal(result); err != nil || string(got) != `{"on":`+step.on+`}` {
			t.Fatalf("set %q: %s %v", step.set, got, err)
		}
	}
	if len(laterPending(m)) != 0 || !m.hasPending() {
		t.Fatal("off leaves the agent's follow-up, or cancels the user's prompt")
	}
	ask := json.RawMessage(`{"prompt":"check","minutes":5}`)
	if _, err := m.handleClientRequest(chatLaterMethod, ask, "th"); err == nil || !strings.Contains(err.Error(), "turned follow-ups by agents off") {
		t.Fatalf("off: %v", err)
	}
	_, _ = m.handleClientRequest(chatLaterAgentsMethod, json.RawMessage(`{"set":"on"}`), "th")
	if _, err := m.handleClientRequest(chatLaterMethod, ask, "th"); err != nil {
		t.Fatal(err)
	}
}

// The agent sets a follow-up in its own turn; it starts once the turn has
// ended, the windows show whose it is, and the user's prompt resets the count.
func TestAnAgentContinuesLater(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	t.Setenv("JARA_TASK_ID", "")
	h := startDaemonHarness(t, daemonHarnessOptions{state: chatDaemonState{Conversation: "th-1", ThreadLoaded: true}})
	t.Setenv(sessionSocketEnv, h.paths.socket)
	window, _ := h.attach()
	h.server.setHandler(func(f *fakeAppServer, message map[string]any) {
		if message["method"] == "turn/start" {
			f.emit(map[string]any{"id": message["id"], "result": map[string]any{"turn": map[string]any{"id": "turn"}}})
			f.emit(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": "th-1", "turn": map[string]any{"id": "turn"}}})
		}
	})
	finish := func() {
		h.server.emit(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "th-1", "turn": map[string]any{"id": "turn", "status": "completed"}}})
		h.waitState("the turn ends", func(s chatDaemonState) bool { return !s.ActiveTurn })
	}
	prompt := func(id int) {
		window.send(map[string]any{"id": id, "method": "turn/start", "params": map[string]any{"threadId": "th-1", "input": []any{map[string]any{"type": "text", "text": "deploy it"}}}})
		h.server.nextMethod("turn/start")
		h.waitState("the turn runs", func(s chatDaemonState) bool { return s.ActiveTurn })
	}
	later := func() string {
		t.Helper()
		response := mcpExchange(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"continue_later","arguments":{"in_minutes":20,"prompt":"check the deploy"}}}`)[0]
		if response["result"].(map[string]any)["isError"] == true {
			t.Fatal(toolText(response))
		}
		return toolText(response)
	}
	prompt(1)
	if text := later(); !strings.Contains(text, "Follow-up 1 of at most 10") {
		t.Fatal(text)
	}
	makeDue(h.schedules, laterPending(h.schedules)[0].ID, time.Second)
	finish()
	started := h.server.nextMethod("turn/start")
	if text := fmt.Sprint(started["params"]); !strings.Contains(text, "The user did not write it") || !strings.Contains(text, "check the deploy") {
		t.Fatalf("the follow-up: %s", text)
	}
	for {
		message := window.next()
		if message["method"] == "jara/prompt/started" {
			if !strings.Contains(fmt.Sprint(message["params"]), "The user did not write it") {
				t.Fatalf("the window shows it as the user's: %v", message)
			}
			break
		}
	}
	if text := later(); !strings.Contains(text, "Follow-up 2 of") {
		t.Fatal(text)
	}
	finish()
	h.waitState("the follow-up ends", func(chatDaemonState) bool { return !h.schedules.running() })
	prompt(2)
	if text := later(); !strings.Contains(text, "Follow-up 1 of") {
		t.Fatalf("after the user's prompt: %s", text)
	}
}

func TestTheWindowShowsTheAgentsFollowUps(t *testing.T) {
	var out, sent bytes.Buffer
	u := newChatCommandTestUI(&out, &sent)
	u.persistentSession = true
	if err := u.runChatScheduleCommand("/schedule agents off"); err != nil || !strings.Contains(sent.String(), chatLaterAgentsMethod) || !strings.Contains(sent.String(), `"off"`) {
		t.Fatalf("sent %s: %v", sent.String(), err)
	}
	if err := u.acceptChatScheduleResponse(appMessage{Result: json.RawMessage(`{"on":false}`)}, "agents"); err != nil || !strings.Contains(out.String(), "may not set follow-ups") {
		t.Fatalf("%s %v", out.String(), err)
	}
	list, _ := json.Marshal(map[string]any{"schedules": []chatSchedule{{ID: "sc-1", Prompt: "check", Status: "pending", Agent: true, RunAt: time.Now()}}})
	if err := u.acceptChatScheduleResponse(appMessage{Result: list}, "list"); err != nil || !strings.Contains(out.String(), "By the agent: check") {
		t.Fatalf("%s %v", out.String(), err)
	}
}
