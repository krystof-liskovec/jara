package agentrouter

import (
	"encoding/json"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

func TestClaudeUsageReportsGoToTheControlPlane(t *testing.T) {
	sent := make(chan json.RawMessage, 1)
	previous := reportClaudeUsage
	reportClaudeUsage = func(report json.RawMessage) { sent <- report }
	t.Cleanup(func() { reportClaudeUsage = previous })
	event := json.RawMessage(`{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":0.42,"resetsAt":1900000000}}}`)

	t.Setenv(wire.CredentialSocketEnv, "")
	(&agentRouter{}).observeClaudeRateLimits(event)
	select {
	case report := <-sent:
		t.Fatalf("a report on this machine's own login was sent: %s", report)
	case <-time.After(50 * time.Millisecond):
	}

	t.Setenv(wire.CredentialSocketEnv, "/nonexistent.sock")
	(&agentRouter{}).observeClaudeRateLimits(event)
	var report struct {
		RateLimits json.RawMessage `json:"rateLimits"`
		ObservedAt int64           `json:"observedAt"`
	}
	select {
	case raw := <-sent:
		if json.Unmarshal(raw, &report) != nil || report.ObservedAt < time.Now().Add(-time.Minute).Unix() {
			t.Fatalf("report %s", raw)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no report sent")
	}
	if string(report.RateLimits) != `{"primary":{"resetsAt":1900000000,"usedPercent":42,"windowDurationMins":300},"rateLimitReachedType":null,"secondary":null}` {
		t.Fatalf("%s", report.RateLimits)
	}
}
