package jara

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// /status waits for the round trip, the session machine's link and this
// device's link, then shows all three.
func TestChatStatusShowsTheLatency(t *testing.T) {
	var out, sent bytes.Buffer
	u := newChatCommandTestUI(&out, &sent)
	u.connected, u.persistentSession, u.machine = true, true, "jellyfish"
	u.windowLinkLatency = func() (time.Duration, error) { return 28 * time.Millisecond, nil }
	if _, err := u.line("/status"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent.String(), chatPingMethod) || !strings.Contains(sent.String(), chatLinkLatencyMethod) {
		t.Fatalf("sent %s", sent.String())
	}
	if strings.Contains(out.String(), "Status") {
		t.Fatalf("printed before the measurement: %s", out.String())
	}
	for _, m := range []appMessage{{ID: json.RawMessage(`1`), Result: json.RawMessage(`{}`)}, {ID: json.RawMessage(`2`), Result: json.RawMessage(`{"ms":31.4}`)}} {
		if err := u.response(m); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(out.String(), "Status") {
		t.Fatalf("printed before this device's link answered: %s", out.String())
	}
	select {
	case apply := <-u.background:
		apply()
	case <-time.After(5 * time.Second):
		t.Fatal("this device's link was not measured")
	}
	for _, want := range []string{"Runs on jellyfish", "Latency: ", " ms round trip", "this device ↔ control plane 28 ms", "control plane ↔ jellyfish 31 ms", "You> "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
	if u.latency != nil || len(u.pending) != 0 {
		t.Fatalf("the measurement was left behind: %+v %v", u.latency, u.pending)
	}
}

// Replies that never come do not hold the status back past the deadline,
// and an unanswered window says so.
func TestChatStatusWithoutAnswers(t *testing.T) {
	var out, sent bytes.Buffer
	u := newChatCommandTestUI(&out, &sent)
	u.connected, u.persistentSession = true, true
	if _, err := u.line("/status"); err != nil {
		t.Fatal(err)
	}
	for id, p := range u.pending {
		if err := u.expireChatRequest(id, p); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(out.String(), "Latency: no answer within 3s\n") {
		t.Fatalf("status: %s", out.String())
	}
}

// The session answers a ping at once and its machine's link from the
// machine; a link that fails is reported as an error.
func TestTheSessionAnswersLatencyRequests(t *testing.T) {
	old := sessionLinkLatency
	defer func() { sessionLinkLatency = old }()
	client, ui, reader := pipeDaemonClient(t)
	_ = ui.SetReadDeadline(time.Now().Add(5 * time.Second))
	read := func() string {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		return line
	}
	if !answerChatLatency(appMessage{ID: json.RawMessage(`7`), Method: chatPingMethod}, client) {
		t.Fatal("the ping was not answered")
	}
	if got := read(); got != `{"id":7,"result":{}}`+"\n" {
		t.Fatalf("ping: %s", got)
	}
	sessionLinkLatency = func() (time.Duration, error) { return 0, errors.New("not linked") }
	answerChatLatency(appMessage{ID: json.RawMessage(`8`), Method: chatLinkLatencyMethod}, client)
	if got := read(); !strings.Contains(got, `"id":8`) || !strings.Contains(got, "not linked") {
		t.Fatalf("a failed link: %s", got)
	}
	sessionLinkLatency = func() (time.Duration, error) { return 12 * time.Millisecond, nil }
	answerChatLatency(appMessage{ID: json.RawMessage(`9`), Method: chatLinkLatencyMethod}, client)
	if got := read(); got != `{"id":9,"result":{"ms":12}}`+"\n" {
		t.Fatalf("link: %s", got)
	}
	if answerChatLatency(appMessage{ID: json.RawMessage(`10`), Method: "turn/start"}, client) {
		t.Fatal("answered another request")
	}
}

// Going back to the launcher is told apart from leaving the window.
func TestAWindowSaysItWentBackToTheLauncher(t *testing.T) {
	var out, sent bytes.Buffer
	u := newChatCommandTestUI(&out, &sent)
	u.persistentSession = true
	WentBack()
	if quit, err := u.backToMenu("You> "); err != nil || quit || WentBack() {
		t.Fatalf("without a launcher: %v %v", quit, err)
	}
	SetLauncherBehind(true)
	defer SetLauncherBehind(false)
	if quit, err := u.backToMenu("You> "); err != nil || !quit || !WentBack() {
		t.Fatalf("with a launcher: %v %v", quit, err)
	}
	if WentBack() {
		t.Fatal("it was not forgotten")
	}
}
