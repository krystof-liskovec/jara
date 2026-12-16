package machine

import (
	"context"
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
