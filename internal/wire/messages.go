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
}

// Release names the newest release (the control plane's own version when
// none is published), and its artifact for the machine's platform.
type Release struct {
	Version        string        `json:"version"`
	MinLinkVersion int           `json:"min_link_version"`
	Artifact       *UpdateParams `json:"artifact,omitempty"`
	// Agents are the agent CLI versions the control plane pins: workers
	// install them, clients are told when theirs are older.
	Agents map[string]string `json:"agents,omitempty"`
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
}

// SessionState is one session in a heartbeat.
type SessionState struct {
	Workspace  string `json:"workspace"`
	Epoch      int64  `json:"epoch"`
	State      string `json:"state,omitempty"` // StateIdle, StateBusy, …
	Busy       bool   `json:"busy"`
	Pending    int    `json:"pending"`
	JournalSeq int64  `json:"journal_seq"`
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
// [low, high]: the highest version both sides speak.
func Negotiate(low, high int) (int, error) {
	if low > high || low < 1 {
		return 0, Errorf(ReasonNotPermitted, "invalid link versions %d–%d", low, high)
	}
	version := min(high, LinkVersion)
	if version < max(low, MinLinkVersion) {
		if high < MinLinkVersion {
			return 0, Errorf(ReasonUpgradeRequired, "this machine's Jara is too old for the control plane (link %d, needs %d); update it", high, MinLinkVersion)
		}
		return 0, Errorf(ReasonNotPermitted, "the control plane is older than this machine (link %d, machine needs %d); upgrade the control plane", LinkVersion, low)
	}
	return version, nil
}

// String describes a version range.
func (h Hello) String() string {
	return fmt.Sprintf("%s (%s, Jara %s, link %d–%d)", h.Machine.Name, h.Machine.Role, h.JaraVersion, h.LinkVersions[0], h.LinkVersions[1])
}
