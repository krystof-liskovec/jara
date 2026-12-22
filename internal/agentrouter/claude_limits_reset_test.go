package agentrouter

import (
	"encoding/json"
	"testing"
	"time"
)

// A limit ends when its reset passes, though no turn ran to report it:
// crunch only starts one once the limit ended.
func TestAClaudeLimitEndsAtItsReset(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	now := time.Now()
	reached := func(l *claudeRateLimits) any { return claudeLimitBucket(l)["rateLimitReachedType"] }
	if got := reached(&claudeRateLimits{Status: "rejected", ResetsAt: now.Add(time.Hour).Unix()}); got != "primary" {
		t.Fatalf("before the reset: %v", got)
	}
	past := &claudeRateLimits{Status: "rejected", ResetsAt: now.Add(-time.Minute).Unix(), RateLimitType: "seven_day"}
	if got := reached(past); got != nil {
		t.Fatalf("after the reset: %v", got)
	}

	// Without a known reset, one retry time is set and does not move.
	r := &agentRouter{}
	r.observeClaudeRateLimits(json.RawMessage(`{"status":"rejected"}`))
	until := r.claudeLimits.blockedUntil(now)
	if until < now.Add(claudeLimitRetry-time.Minute).Unix() || r.claudeLimits.blockedUntil(now.Add(time.Minute)) != until {
		t.Fatalf("retry at %d, now %d", until, now.Unix())
	}
	if r.claudeLimits.blockedUntil(time.Unix(until, 0)) != 0 {
		t.Fatal("still blocked at the retry time")
	}
	// An unrelated failure after the reset is not a usage limit.
	r.claudeLimits = past
	if r.claudeUsageLimited("the tool crashed") {
		t.Fatal("an old limit was taken for a new one")
	}
	if !r.claudeUsageLimited("You've hit your limit") || reached(r.claudeLimits) == nil {
		t.Fatal("a new limit was not noticed")
	}
}
