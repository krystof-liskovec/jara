package wire

// Offline work of a client (see docs/v2/link-protocol.md).
const (
	MethodLeaseResume = "lease.resume" // client → CP, after relinking
	MethodEventsFork  = "events.fork"  // machine → CP, for refused events
)

// ResumeParams names a session a client kept or started while it was not
// linked, at the epoch it ran at.
type ResumeParams struct {
	Workspace string `json:"workspace"`
	Epoch     int64  `json:"epoch"`
}

// ResumeResult says whether the session continues under its lease, which
// nobody took since; otherwise the client stops it, and its events become
// forks.
type ResumeResult struct {
	Continue bool  `json:"continue"`
	Epoch    int64 `json:"epoch"` // the lease's epoch now
}

// ForkResult names the fork conversation and acknowledges its events.
type ForkResult struct {
	Conversation string `json:"conversation"`
	AckedSeq     int64  `json:"acked_seq"`
}
