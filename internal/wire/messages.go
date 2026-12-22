package wire

import "fmt"

// Link versions: this build speaks LinkVersion, and as the control plane it
// also accepts MinLinkVersion and up (the N−1 window).
const (
	LinkVersion    = 1
	MinLinkVersion = 1
)

// Control channel methods.
const (
	MethodHello     = "hello"
	MethodHeartbeat = "heartbeat"
	MethodRevoked   = "revoked"
)

// MachineInfo describes the machine in a hello.
type MachineInfo struct {
	Name string `json:"name"`
	Role string `json:"role"`
	OS   string `json:"os"`
	Arch string `json:"arch"`
}

// Journal says whether a client has offline work to upload.
type Journal struct {
	Pending bool `json:"pending"`
}

// Hello is a machine's first request on the control stream.
type Hello struct {
	LinkVersions [2]int            `json:"link_versions"` // lowest and highest spoken
	Machine      MachineInfo       `json:"machine"`
	JaraVersion  string            `json:"jara_version"`
	Agents       map[string]string `json:"agents,omitempty"`
	Capabilities map[string]any    `json:"capabilities,omitempty"`
	Journal      Journal           `json:"journal"`
	// UpdateFailure says why the last update did not hold: its version was
	// rolled back.
	UpdateFailure string `json:"update_failure,omitempty"`
	// Had are the leases the machine had last, held now or not: the
	// control plane may have lost them (its store restored from a backup).
	Had []HadLease `json:"had,omitempty"`
}

// HadLease is a lease a machine was granted, with the control plane's
// proof of it (PrepareParams).
type HadLease struct {
	Workspace string `json:"workspace"`
	Epoch     int64  `json:"epoch"`
	Proof     string `json:"proof"`
	Running   bool   `json:"running,omitempty"` // the machine still holds it
}

// Release names the newest release (the control plane's own version when
// none is published), and its artifact for the machine's platform.
type Release struct {
	Version        string        `json:"version"`
	MinLinkVersion int           `json:"min_link_version"`
	Artifact       *UpdateParams `json:"artifact,omitempty"`
	// Agents are the agent CLI versions every machine runs, and
	// AgentArtifacts their packages for the machine's platform.
	Agents         map[string]string `json:"agents,omitempty"`
	AgentArtifacts []AgentArtifact   `json:"agent_artifacts,omitempty"`
}

// Lease is a lease the control plane believes a machine holds.
type Lease struct {
	Workspace string `json:"workspace"`
	Epoch     int64  `json:"epoch"`
}

// Welcome answers a hello.
type Welcome struct {
	LinkVersion         int     `json:"link_version"`
	CPVersion           string  `json:"cp_version"`
	MachineID           string  `json:"machine_id"`
	ServerTime          int64   `json:"server_time"`
	HeartbeatSeconds    int     `json:"heartbeat_seconds"`
	OfflineAfterSeconds int     `json:"offline_after_seconds"`
	Release             Release `json:"release"`
	Leases              []Lease `json:"leases"`
	// Resend are leases from Hello.Had the control plane had lost: the
	// machine checkpoints them anew, and releases the ones it does not hold.
	Resend []Lease `json:"resend,omitempty"`
	// Stored is the last seq the control plane has of each conversation of
	// the workspaces in Hello.Had.
	Stored map[string]map[string]int64 `json:"stored,omitempty"`
	// Limited: this machine's Jara is too old for the control plane. It
	// may upload its offline work and fetch the release, nothing else.
	Limited bool `json:"limited,omitempty"`
	// Features name what this CP reads beyond link version 1 (Feature…).
	Features []string `json:"features,omitempty"`
	// Addresses are the ones the owner set (MethodCPAddresses).
	Addresses []string `json:"addresses,omitempty"`
}

// SessionState is one session in a heartbeat.
type SessionState struct {
	Workspace  string `json:"workspace"`
	Epoch      int64  `json:"epoch"`
	State      string `json:"state,omitempty"` // StateIdle, StateBusy, …
	Busy       bool   `json:"busy"`
	Pending    int    `json:"pending"`
	JournalSeq int64  `json:"journal_seq"`
	// Interrupted, with StateEnded: the session was cut off in a turn or
	// with waiting work, by a reboot say. The CP continues it.
	Interrupted bool `json:"interrupted,omitempty"`
}

// Heartbeat is a machine's periodic notification.
type Heartbeat struct {
	Load     float64        `json:"load"`
	Sessions []SessionState `json:"sessions"`
}

// ControlHeader opens the control stream.
type ControlHeader struct {
	Type string `json:"type"`
}

// Negotiate picks the link version for a machine that speaks the range
// [low, high], for a control plane that accepts minimum and up: the highest
// version both sides speak. A machine too old for it links in limited mode
// at its own version.
//
// A limited link carries only what lets an old machine catch up, and every
// later control plane must keep serving it as link version 1 defines it:
// hello and its welcome (with Limited), heartbeat, session.state,
// lease.resume, events.append and events.fork (uploading offline work),
// git-receive and native streams (its checkpoints), the release stream,
// release.available, session.stop and worker.update.
func Negotiate(low, high, minimum int) (version int, limited bool, err error) {
	if low > high || low < 1 {
		return 0, false, Errorf(ReasonNotPermitted, "invalid link versions %d–%d", low, high)
	}
	version = min(high, LinkVersion)
	if version < low {
		return 0, false, Errorf(ReasonNotPermitted, "the control plane is older than this machine (link %d, machine needs %d); upgrade the control plane", LinkVersion, low)
	}
	if version < minimum {
		return high, true, nil
	}
	return version, false, nil
}

// String describes a version range.
func (h Hello) String() string {
	return fmt.Sprintf("%s (%s, Jara %s, link %d–%d)", h.Machine.Name, h.Machine.Role, h.JaraVersion, h.LinkVersions[0], h.LinkVersions[1])
}
