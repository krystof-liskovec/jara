package jara

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestScheduleTimesAsPeopleSayThem(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.Local)
	for _, test := range []struct {
		rest, want, prompt string
	}{
		{"9:00 check it", "2026-12-21 09:00", "check it"},
		{"16:30 check it", "2026-12-20 16:30", "check it"},
		{"2pm check it", "2026-12-21 14:00", "check it"},
		{"12am go", "2026-12-21 00:00", "go"},
		{"tomorrow 9am check it", "2026-12-21 09:00", "check it"},
		{"2027-01-05 08:15 check it", "2027-01-05 08:15", "check it"},
	} {
		at, prompt, ok := parseChatScheduleAt(test.rest, now)
		if !ok || at.Format("2006-01-02 15:04") != test.want || prompt != test.prompt {
			t.Errorf("at %s = %v %q %v, want %s %q", test.rest, at, prompt, ok, test.want, test.prompt)
		}
	}
	for _, bad := range []string{"9 check", "13pm x", "tomorrow check", "9:5 x"} {
		if _, _, ok := parseChatScheduleAt(bad, now); ok {
			t.Errorf("at %s was accepted", bad)
		}
	}
	if d, ok := parseChatScheduleIn("2d"); !ok || d != 48*time.Hour {
		t.Errorf("in 2d = %v %v", d, ok)
	}
	if _, ok := parseChatScheduleIn("-5m"); ok {
		t.Error("a negative duration was accepted")
	}
}

func TestScheduleMenuListsAndCancels(t *testing.T) {
	term, wire := newTestChatTerminal(t)
	u := term.u
	u.persistentSession = true
	typeChatKeys(t, term, "/schedule\r")
	if !strings.Contains(wire.String(), `"jara/schedule/list"`) {
		t.Fatalf("/schedule asks for the list: %s", wire.String())
	}
	list, _ := json.Marshal(map[string]any{"schedules": []chatSchedule{
		{ID: "s-1", Prompt: "check the deployment", Status: "pending", RunAt: time.Now().Add(time.Hour)},
	}})
	if err := u.acceptChatScheduleResponse(appMessage{Result: list}, "menu"); err != nil {
		t.Fatal(err)
	}
	term.picker.sync(u)
	if got := pickerRows(term); !strings.HasPrefix(got, "Scheduled prompts|>check the deployment") {
		t.Fatalf("the menu: %s", got)
	}
	wire.Reset()
	typeChatKeys(t, term, "\x1b[3~")
	if !strings.Contains(wire.String(), `"jara/schedule/cancel"`) || !strings.Contains(wire.String(), `"s-1"`) || !term.picker.active() {
		t.Fatalf("Delete cancels it and the menu stays: %s", wire.String())
	}
}
