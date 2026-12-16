package jara

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestSessionAnswersUsageFromItsMachine(t *testing.T) {
	previous := machineUsage
	t.Cleanup(func() { machineUsage = previous })
	machineUsage = func() (json.RawMessage, error) {
		return json.RawMessage(`{"claude":{"rateLimits":null}}`), nil
	}
	h := startDaemonHarness(t, daemonHarnessOptions{state: chatDaemonState{Conversation: "th-0", ThreadLoaded: true}})
	client, _ := h.attach()
	client.send(map[string]any{"id": 7, "method": chatUsageMethod, "params": map[string]any{}})
	reply := client.nextMatching("usage reply", func(m map[string]any) bool { return m["id"] == float64(7) })
	raw, _ := json.Marshal(reply["result"])
	var answer appMessage
	answer.Result = raw
	var printed strings.Builder
	u := &chatUI{out: &printed}
	u.acceptChatUsage(answer)
	if !strings.Contains(printed.String(), "Claude Code · nothing reported yet") {
		t.Fatalf("printed %q from %s", printed.String(), raw)
	}

	machineUsage = func() (json.RawMessage, error) {
		return nil, errors.New("this machine is not linked to the control plane now")
	}
	client.send(map[string]any{"id": 8, "method": chatUsageMethod, "params": map[string]any{}})
	reply = client.nextMatching("usage error", func(m map[string]any) bool { return m["id"] == float64(8) })
	if message, _ := reply["error"].(map[string]any)["message"].(string); !strings.Contains(message, "not linked") {
		t.Fatalf("error reply %v", reply)
	}
}
