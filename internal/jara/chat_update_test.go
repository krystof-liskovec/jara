package jara

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/wire"
)

func TestSessionAnswersUpdateThroughItsMachine(t *testing.T) {
	previous := machineUpdateAgents
	t.Cleanup(func() { machineUpdateAgents = previous })
	machineUpdateAgents = func() (wire.AgentsUpdateResult, error) {
		return wire.AgentsUpdateResult{Message: "Codex 0.179.0 → 0.180.0: workers switch once their turns finish"}, nil
	}
	h := startDaemonHarness(t, daemonHarnessOptions{state: chatDaemonState{Conversation: "th-0", ThreadLoaded: true}})
	client, _ := h.attach()
	client.send(map[string]any{"id": 7, "method": chatUpdateMethod, "params": map[string]any{}})
	reply := client.nextMatching("update reply", func(m map[string]any) bool { return m["id"] == float64(7) })
	if message, _ := reply["result"].(map[string]any)["message"].(string); !strings.Contains(message, "0.179.0 → 0.180.0") {
		t.Fatalf("reply %v", reply)
	}

	machineUpdateAgents = func() (wire.AgentsUpdateResult, error) {
		return wire.AgentsUpdateResult{}, errors.New("npm answered 503")
	}
	client.send(map[string]any{"id": 8, "method": chatUpdateMethod, "params": map[string]any{}})
	reply = client.nextMatching("update error", func(m map[string]any) bool { return m["id"] == float64(8) })
	if message, _ := reply["error"].(map[string]any)["message"].(string); !strings.Contains(message, "503") {
		t.Fatalf("error reply %v", reply)
	}
	var printed strings.Builder
	u := &chatUI{out: &printed}
	var failed appMessage
	_ = json.Unmarshal([]byte(`{"error":{"message":"npm answered 503"}}`), &failed)
	u.acceptChatUpdate(failed)
	if !strings.Contains(printed.String(), "The update failed: npm answered 503") {
		t.Fatalf("printed %q", printed.String())
	}
}
