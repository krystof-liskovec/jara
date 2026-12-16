package agentrouter

import (
	"encoding/json"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

// Claude Code only reports usage while it runs a turn, so the router passes
// each report on to the control plane, which keeps the newest for
// jara cp usage and /usage. Only a report made on the control plane's lent
// token is its account's; one made on this machine's own login is not sent.

// reportClaudeUsage sends a report to the control plane; tests replace it.
var reportClaudeUsage = func(report json.RawMessage) {
	if claudeLentStamp() != "" {
		_ = wire.ReportClaudeUsage(report)
	}
}

func saveClaudeUsage(info *claudeRateLimits) {
	if !lentCredentials() {
		return
	}
	report, err := json.Marshal(map[string]any{"rateLimits": claudeLimitBucket(info), "observedAt": time.Now().Unix()})
	if err == nil {
		go reportClaudeUsage(report)
	}
}
