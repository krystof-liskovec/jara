package usage

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFormatUsageShowsEveryWindow(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.Local)
	at := func(d time.Duration) int64 { return now.Add(d).Unix() }
	codex := fmt.Sprintf(`{"rateLimits":{"limitId":"codex","planType":"pro","primary":{"usedPercent":100,"windowDurationMins":300,"resetsAt":%d},
		"secondary":{"usedPercent":8,"windowDurationMins":10080,"resetsAt":%d},"rateLimitReachedType":"primary",
		"credits":{"hasCredits":true,"unlimited":false,"balance":"61428.4375680000"}},
		"rateLimitsByLimitId":{"codex":{"limitId":"codex"},"spark":{"limitName":"Spark","primary":{"usedPercent":40,"windowDurationMins":300,"resetsAt":%d}}}}`,
		at(2*time.Hour), at(6*24*time.Hour), at(-time.Hour))
	claude := fmt.Sprintf(`{"rateLimits":{"primary":{"usedPercent":42,"windowDurationMins":300,"resetsAt":%d},"secondary":null},"observedAt":%d}`,
		at(3*time.Hour), at(-12*time.Minute))
	got := Format(Report{Codex: json.RawMessage(codex), Claude: json.RawMessage(claude)}, now)
	for _, want := range []string{
		"Codex · Pro\n",
		"  5-hour    ████████████████████ 100% · resets 14:00 · limit reached\n",
		"  Weekly    ██░░░░░░░░░░░░░░░░░░   8% · resets Tue 12:00\n",
		"  Spark 5-hour ░░░░░░░░░░░░░░░░░░░░   0% · reset since 11:00\n",
		"  Credits   61428.44\n",
		"Claude Code · reported 12 min ago\n",
		"  5-hour    ████████░░░░░░░░░░░░  42% · resets 15:00\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	if strings.Count(got, "Weekly") != 1 {
		t.Fatalf("the main bucket repeated:\n%s", got)
	}
	if got = Format(Report{CodexError: "unavailable: not logged in", Claude: json.RawMessage(`{"rateLimits":null}`)}, now); got !=
		"Codex · unavailable: not logged in\nClaude Code · nothing reported yet; Claude Code reports usage during a turn\n" {
		t.Fatalf("%q", got)
	}
}

func TestFormatWithoutLogins(t *testing.T) {
	if got := Format(Report{}, time.Now()); got != "The control plane holds no Codex or Claude Code login\n" {
		t.Fatalf("%q", got)
	}
}
