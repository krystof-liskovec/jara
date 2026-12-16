package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/usage"
	"krystof.liskovec/jara/internal/wire"
)

// maxUsageReport bounds a Claude Code usage report a machine sends.
const maxUsageReport = 16 << 10

func claudeUsagePath(home string) string { return filepath.Join(home, "claude-usage.json") }

// usage reports the usage limits of the logins this control plane holds; a
// provider without a login is left out.
func (s *Server) usage(ctx context.Context) usage.Report {
	var r usage.Report
	if _, err := os.Stat(filepath.Join(keeperHome(s.home), "auth.json")); err == nil {
		if raw, err := s.codexUsage(ctx); err != nil {
			r.CodexError = err.Error()
		} else {
			r.Codex = raw
		}
	}
	report, readErr := os.ReadFile(claudeUsagePath(s.home))
	_, err := s.store.Credential(ctx, "claude")
	switch {
	case readErr == nil:
		r.Claude = report // shown after the login is removed too: it is still the account's
	case err == nil:
		r.Claude = json.RawMessage(`{"rateLimits":null}`)
	case !errors.Is(err, cpstore.ErrNotFound):
		r.ClaudeError = err.Error()
	}
	return r
}

// codexUsage reads the Codex login's limits live from the token keeper.
func (s *Server) codexUsage(ctx context.Context) (json.RawMessage, error) {
	s.keeperMu.Lock()
	defer s.keeperMu.Unlock()
	var raw json.RawMessage
	err := withKeeper(ctx, s.home, func(ctx context.Context, conn *wire.Conn) error {
		return conn.Call(ctx, "account/rateLimits/read", nil, &raw)
	})
	return raw, err
}

// reportUsage keeps a session's Claude Code usage report when it is the
// newest the control plane has seen.
func (s *Server) reportUsage(params json.RawMessage) (any, error) {
	var p wire.UsageReportParams
	var report struct {
		RateLimits json.RawMessage `json:"rateLimits"`
		ObservedAt int64           `json:"observedAt"`
	}
	if len(params) > maxUsageReport || json.Unmarshal(params, &p) != nil || json.Unmarshal(p.Claude, &report) != nil ||
		report.ObservedAt <= 0 || len(report.RateLimits) == 0 || string(report.RateLimits) == "null" {
		return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid usage report"}
	}
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	var current struct {
		ObservedAt int64 `json:"observedAt"`
	}
	if data, err := os.ReadFile(claudeUsagePath(s.home)); err == nil && json.Unmarshal(data, &current) == nil && current.ObservedAt >= report.ObservedAt {
		return struct{}{}, nil
	}
	return struct{}{}, fsutil.WriteJSON(claudeUsagePath(s.home), report)
}
