package machine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/agentfake"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/usage"
	"krystof.liskovec/jara/internal/wire"
)

// A session's /usage asks its machine's socket, the machine asks the CP:
// Codex's limits come live from the CP's token keeper, Claude Code's from
// the newest report a session sent.
func TestUsageLimitsComeFromTheControlPlane(t *testing.T) {
	cpHome, _ := setup(t)
	t.Setenv("JARA_CODEX_BIN", must(os.Executable()))
	t.Setenv("JARA_FAKE_AGENT", "1")
	keeper := filepath.Join(cpHome, "codex-keeper")
	_ = os.MkdirAll(keeper, 0700)
	auth, _ := json.Marshal(map[string]any{"tokens": map[string]any{
		"access_token": agentfake.FakeJWT("keeper", time.Now().Add(240*time.Hour).Unix()), "account_id": "acct"}})
	if err := os.WriteFile(filepath.Join(keeper, "auth.json"), auth, 0600); err != nil {
		t.Fatal(err)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "credential-set", Target: "claude", Role: "setup-token", Value: "sk-ant-oat-test"})
	w := startWorker(t, cpHome, "build-1")
	t.Setenv(wire.CredentialSocketEnv, socketPath(w.dir)) // as in the worker's sessions

	read := func() usage.Report {
		t.Helper()
		raw, err := wire.MachineUsage()
		if err != nil {
			t.Fatal(err)
		}
		var r usage.Report
		if err = json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	got := usage.Format(read(), time.Now())
	// The fake keeper's window reset long ago, so it shows as reset.
	if !strings.Contains(got, "Codex\n  5-hour    ░░░░░░░░░░░░░░░░░░░░   0% · reset since") || !strings.Contains(got, "Claude Code · nothing reported yet") {
		t.Fatalf("before a Claude report:\n%s", got)
	}

	report := func(percent int, at time.Time) {
		t.Helper()
		raw := fmt.Sprintf(`{"rateLimits":{"primary":{"usedPercent":%d,"windowDurationMins":300,"resetsAt":%d}},"observedAt":%d}`,
			percent, time.Now().Add(time.Hour).Unix(), at.Unix())
		if err := wire.ReportClaudeUsage(json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	report(42, time.Now().Add(-time.Minute))
	report(7, time.Now().Add(-time.Hour)) // older: kept out
	if err := wire.ReportClaudeUsage(json.RawMessage(`{"rateLimits":null}`)); err == nil {
		t.Fatal("an empty report was accepted")
	}
	a := admin(t, cpHome, controlplane.AdminRequest{Command: "usage"}) // jara cp usage
	got = usage.Format(*a.Usage, time.Now())
	if !strings.Contains(got, "Claude Code · reported 1 min ago") || !strings.Contains(got, "  42%") || strings.Contains(got, "  7%") {
		t.Fatalf("after reports:\n%s", got)
	}
}
