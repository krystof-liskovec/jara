package wire

// Lease and session methods on the control stream; see "Leases and
// sessions" in docs/v2/link-protocol.md.
const (
	MethodLeaseClaim       = "lease.claim"       // client → CP
	MethodLeaseRelease     = "lease.release"     // machine → CP
	MethodWorkspacePrepare = "workspace.prepare" // CP → machine
	MethodSessionStart     = "session.start"     // CP → machine
	MethodSessionStop      = "session.stop"      // CP → machine
	MethodSessionState     = "session.state"     // machine → CP, notification
)

// Session states a machine reports.
const (
	StateIdle    = "idle"
	StateBusy    = "busy"
	StateWaiting = "waiting" // for an approval
	StateEnded   = "ended"
)

// Stop modes.
const (
	StopRelease = "release" // only when idle
	StopDrain   = "drain"   // finish the turn, then release
	StopNow     = "now"
)

// PrepareParams asks a machine to make a workspace ready at an epoch.
type PrepareParams struct {
	Workspace     string `json:"workspace"`
	Epoch         int64  `json:"epoch"`
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	Origin        string `json:"origin,omitempty"`
	Branch        string `json:"branch,omitempty"`
	CheckpointSeq int64  `json:"checkpoint_seq"`
	Path          string `json:"path,omitempty"` // where it was kept before, if known
}

// PrepareResult says where the workspace is and what it has applied.
type PrepareResult struct {
	Path       string `json:"path"`
	AppliedSeq int64  `json:"applied_seq"`
}

// StartParams starts a workspace's session.
type StartParams struct {
	Workspace    string `json:"workspace"`
	Epoch        int64  `json:"epoch"`
	Agent        string `json:"agent,omitempty"`
	Conversation string `json:"conversation,omitempty"`
	Note         string `json:"note,omitempty"` // continues an interrupted turn
}

// StopParams stops a workspace's session.
type StopParams struct {
	Workspace string `json:"workspace"`
	Epoch     int64  `json:"epoch"`
	Mode      string `json:"mode"`
}

// ClaimParams asks for a lease on a workspace a client opened.
type ClaimParams struct {
	Workspace string `json:"workspace"`
	Path      string `json:"path,omitempty"`
}

// ClaimResult grants it.
type ClaimResult struct {
	Epoch int64 `json:"epoch"`
}

// ReleaseParams gives a lease back.
type ReleaseParams struct {
	Workspace     string `json:"workspace"`
	Epoch         int64  `json:"epoch"`
	CheckpointSeq int64  `json:"checkpoint_seq"`
}

// SessionHeader opens a session stream: a window on a workspace's session,
// carrying the session daemon's window protocol unchanged.
type SessionHeader struct {
	Type      string `json:"type"` // StreamSession
	Workspace string `json:"workspace"`
	Epoch     int64  `json:"epoch"`
	Window    string `json:"window"`
}
