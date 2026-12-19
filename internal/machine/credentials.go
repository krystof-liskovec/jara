package machine

import (
	"context"
	"encoding/json"
	"net"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

// lendCredential asks the control plane for a login on behalf of one of
// this worker's sessions; nothing is written to disk.
func (s *sessions) lendCredential(ctx context.Context, conn net.Conn, p wire.CredentialParams) {
	answer := func(c wire.Credential, err error) {
		if err != nil {
			_ = wire.WriteJSONLine(conn, map[string]string{"error": err.Error()})
			return
		}
		_ = wire.WriteJSONLine(conn, map[string]wire.Credential{"credential": c})
	}
	control := s.cp.control.Load()
	if control == nil {
		answer(wire.Credential{}, wire.Errorf(wire.ReasonUnavailable, "this worker is not linked to the control plane now"))
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var c wire.Credential
	err := control.Call(ctx, wire.MethodCredentialLease, p, &c)
	answer(c, err)
}

// forwardControl passes a request of this machine's interfaces or sessions
// to the control plane: {"result":…} or {"error":…}.
func (s *sessions) forwardControl(ctx context.Context, conn net.Conn, method string, params any, timeout time.Duration) {
	control := s.cp.control.Load()
	if control == nil {
		_ = wire.WriteJSONLine(conn, map[string]string{"error": "this machine is not linked to the control plane now"})
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var result json.RawMessage
	if err := control.Call(ctx, method, params, &result); err != nil {
		_ = wire.WriteJSONLine(conn, map[string]string{"error": err.Error()})
		return
	}
	_ = wire.WriteJSONLine(conn, map[string]json.RawMessage{"result": result})
}

// forwardUsage asks the control plane for its logins' usage limits, or
// passes on a session's Claude Code usage report: {"usage":…} or {"error":…}.
func (s *sessions) forwardUsage(ctx context.Context, conn net.Conn, r localRequest) {
	control := s.cp.control.Load()
	if control == nil {
		_ = wire.WriteJSONLine(conn, map[string]string{"error": "this machine is not linked to the control plane now"})
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second) // a live read starts Codex on the CP
	defer cancel()
	var params any
	if r.Action == wire.MethodUsageReport {
		params = wire.UsageReportParams{Claude: r.Usage}
	}
	var result json.RawMessage
	if err := control.Call(ctx, r.Action, params, &result); err != nil {
		_ = wire.WriteJSONLine(conn, map[string]string{"error": err.Error()})
		return
	}
	_ = wire.WriteJSONLine(conn, map[string]json.RawMessage{"usage": result})
}
