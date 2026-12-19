package wire

import (
	"encoding/json"
	"time"
)

// MethodLinkLatency asks a machine's daemon, over its local socket, for its
// link's round trip to the control plane.
const MethodLinkLatency = "link/latency"

// linkLatencyWait bounds a measurement, so a dead link answers too.
const linkLatencyWait = 2 * time.Second

// LinkLatencyResult is a machine's answer to MethodLinkLatency.
type LinkLatencyResult struct {
	Millis float64 `json:"ms"`
}

// Ping is the link's round trip to the other side.
func (s *Session) Ping() (time.Duration, error) { return s.mux.Ping() }

// LinkLatency is the round trip to the control plane of the machine whose
// session this process belongs to.
func LinkLatency() (time.Duration, error) {
	return readLinkLatency(askMachine(map[string]string{"action": MethodLinkLatency}, "result", linkLatencyWait))
}

// LinkLatencyAt is LinkLatency of the machine whose socket is socket.
func LinkLatencyAt(socket string) (time.Duration, error) {
	return readLinkLatency(askSocket(socket, map[string]string{"action": MethodLinkLatency}, "result", linkLatencyWait))
}

func readLinkLatency(raw json.RawMessage, err error) (time.Duration, error) {
	if err != nil {
		return 0, err
	}
	var result LinkLatencyResult
	if err = json.Unmarshal(raw, &result); err != nil {
		return 0, err
	}
	return time.Duration(result.Millis * float64(time.Millisecond)), nil
}
