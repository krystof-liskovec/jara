package wire

import "encoding/json"

// Lease and session methods on the control stream; see "Leases and
// sessions" in docs/v2/link-protocol.md.
const (
	MethodLeaseClaim       = "lease.claim"       // client → CP
	MethodLeaseRelease     = "lease.release"     // machine → CP
	MethodWorkspacePrepare = "workspace.prepare" // CP → machine
	MethodSessionStart     = "session.start"     // CP → machine
	MethodSessionStop      = "session.stop"      // CP → machine
	MethodSessionState     = "session.state"     // machine → CP, notification
	MethodSessionNotice    = "session.notice"    // CP → machine, notification
)

// NoticeParams is something the windows on a workspace's session are told.
type NoticeParams struct {
	Workspace string `json:"workspace"`
	Message   string `json:"message"`
}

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
	// Checkpoint is the one to continue from, when the workspace has one.
	Checkpoint *Checkpoint `json:"checkpoint,omitempty"`
	// Work is the waiting work the session starts with.
	Work WorkFiles `json:"work"`
	// Proof is what the machine shows for this lease in later hellos.
	Proof string `json:"proof,omitempty"`
}

// PrepareResult says where the workspace is and what it has applied.
type PrepareResult struct {
	Path       string `json:"path"`
	AppliedSeq int64  `json:"applied_seq"`
	// Folder: a client runs it in its own folder, so the client is its
	// home; a serving client that took it like a worker leaves it false.
	Folder bool `json:"folder,omitempty"`
}

// StartParams starts a workspace's session.
type StartParams struct {
	Workspace    string `json:"workspace"`
	Epoch        int64  `json:"epoch"`
	Agent        string `json:"agent,omitempty"`
	Conversation string `json:"conversation,omitempty"`
	Note         string `json:"note,omitempty"` // continues an interrupted turn
	// Conversations maps the workspace's conversations to the last seq the
	// CP stored, so a conversation continued here keeps counting.
	Conversations map[string]int64 `json:"conversations,omitempty"`
	// Session is the CP's central settings for the session.
	Session *SessionConfig `json:"session,omitempty"`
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
	// Drain says the machine is shutting down: the CP places nothing more
	// on it. Busy says a turn was running, which continues on a worker.
	Drain bool `json:"drain,omitempty"`
	Busy  bool `json:"busy,omitempty"`
}

// SessionHeader opens a session stream: a window on a workspace's session,
// carrying the session daemon's window protocol unchanged.
type SessionHeader struct {
	Type      string `json:"type"` // StreamSession
	Workspace string `json:"workspace"`
	Epoch     int64  `json:"epoch"`
	Window    string `json:"window"`
}

// MethodEventsAppend sends a conversation's events: machine → CP.
const MethodEventsAppend = "events.append"

// Event is one entry of a conversation's log.
type Event struct {
	Seq   int64           `json:"seq"`
	At    int64           `json:"at"`
	Epoch int64           `json:"epoch"`
	Kind  string          `json:"kind"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// AppendParams carries events of one conversation, all at one epoch.
type AppendParams struct {
	Workspace    string  `json:"workspace"`
	Epoch        int64   `json:"epoch"`
	Conversation string  `json:"conversation"`
	FirstSeq     int64   `json:"first_seq"`
	Events       []Event `json:"events"`
}

// AppendResult acknowledges every event up to AckedSeq.
type AppendResult struct {
	AckedSeq int64 `json:"acked_seq"`
}

// UI actions a client asks for on a ui stream.
const (
	UIWindow     = "window"     // a window on a workspace's session
	UIWorkspaces = "workspaces" // the workspaces, as JSON, then the stream closes
	UIServe      = "serve"      // the client's serve setting changed: the daemon tells the control plane
	// UIAdmin runs one of the owner commands a launcher uses (Admin), and
	// answers it in one JSON line.
	UIAdmin = "admin"
	// Adding a workspace from a client: UIAdd creates it and lends the client
	// its lease (answer: AddResult), the client pushes its first checkpoint,
	// and UICommit records it and ends the lease; UIRelease ends the lease
	// after a failed upload. Each answers one JSON line and closes.
	UIAdd     = "add"
	UICommit  = "commit"
	UIRelease = "release"
)

// UIHeader opens a ui stream: a client's interface using the control plane.
type UIHeader struct {
	Type      string `json:"type"` // StreamUI
	Action    string `json:"action"`
	Workspace string `json:"workspace,omitempty"`
	Open      bool   `json:"open,omitempty"` // start the workspace when it is not running
	// On says where to start it: a worker's name, or OnHere for the client
	// asking, which runs it in its own folder. With Prefer it applies only
	// when the workspace is not running; otherwise it must run there.
	On     string `json:"on,omitempty"`
	Prefer bool   `json:"prefer,omitempty"`
	// Add describes the workspace to add (UIAdd).
	Add *AddParams `json:"add,omitempty"`
	// Checkpoint is the first checkpoint, already pushed (UICommit); with
	// UIRelease only Workspace and Epoch are used.
	Checkpoint *CheckpointParams `json:"checkpoint,omitempty"`
	// Admin is the owner command to run (UIAdmin).
	Admin json.RawMessage `json:"admin,omitempty"`
}

// OnHere in UIHeader.On is the client asking.
const OnHere = "."

// AddParams is a workspace a client adds.
type AddParams struct {
	// ID is set by a client that added the folder while offline: the ID it
	// gave the workspace then, which its sessions and journal already use.
	ID     string   `json:"id,omitempty"`
	Name   string   `json:"name"`
	Kind   string   `json:"kind"` // "git" or "copy"
	Origin string   `json:"origin,omitempty"`
	Branch string   `json:"branch,omitempty"`
	Labels []string `json:"labels,omitempty"`
	// AutoName: Name came from the folder, so the control plane may choose
	// another when a clone of the same repository has it.
	AutoName bool `json:"auto_name,omitempty"`
}

// AddResult is the added workspace and the lease the client holds on it.
type AddResult struct {
	Workspace string `json:"workspace"`
	Name      string `json:"name"`
	Epoch     int64  `json:"epoch"`
	// Offline: the client added it without the control plane, which it
	// tells at its next link (AddParams.ID).
	Offline bool `json:"offline,omitempty"`
	// Siblings are the other workspaces of the same repository.
	Siblings []string `json:"siblings,omitempty"`
}

// WorkspaceInfo is a workspace as a client's interface lists it.
type WorkspaceInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Machine string `json:"machine,omitempty"` // where it runs now
	Session string `json:"session,omitempty"`
}
