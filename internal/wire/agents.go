package wire

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The control plane keeps the agent CLIs (Codex, Claude Code) machines run:
// it fetches each version's native Linux packages from npm and hands them to
// every linked worker and client in agents.install, which installs them in
// its machine folder beside the versions its running sessions use. New
// sessions start on the newest; a running session keeps its version until it
// restarts. A conversation moves only by restarting its session, so an older
// agent never resumes session files a newer one wrote.
const (
	// StreamAgent sends one agent package (AgentHeader): the CP answers with
	// its bytes, a gzip'd npm tarball, then closes the stream.
	StreamAgent = "agent"
	// MethodAgentsUpdate asks the CP to look for newer agent versions now,
	// or to take the versions named (machine → CP: AgentsUpdateParams;
	// answers AgentsUpdateResult).
	MethodAgentsUpdate = "agents.update"
	// MethodAgentsAvailable tells a client the agent packages for its
	// platform after the CP's versions changed (CP → client, a notification
	// with AgentsAvailableParams).
	MethodAgentsAvailable = "agents.available"
	// MethodAgentsInstall has a machine install the agent packages for its
	// platform now, busy or not, without restarting (CP → machine:
	// AgentsInstallParams; answers AgentsInstallResult). The machine checks
	// that each new version runs before its new sessions start on it.
	MethodAgentsInstall = "agents.install"
	// MethodUpdateStatus asks the CP whether an update is in progress
	// (machine → CP; answers UpdateStatus).
	MethodUpdateStatus = "update.status"
	// MethodCPUpgrading tells clients that the CP stops now to upgrade
	// itself (CP → client, a notification without params).
	MethodCPUpgrading = "cp.upgrading"
)

// AgentArtifact is one agent version's package for a platform.
type AgentArtifact struct {
	Agent   string `json:"agent"` // a key of AgentPackages
	Version string `json:"version"`
	Arch    string `json:"arch"` // amd64 or arm64; always linux
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	// Entry is the executable inside the tarball, such as package/claude.
	Entry string `json:"entry"`
}

// AgentHeader opens an agent stream.
type AgentHeader struct {
	Type    string `json:"type"` // StreamAgent
	Agent   string `json:"agent"`
	Version string `json:"version"`
	Arch    string `json:"arch"`
}

// AgentsUpdateParams names exact versions to take; empty: the newest
// versions npm has.
type AgentsUpdateParams struct {
	Versions map[string]string `json:"versions,omitempty"`
}

// AgentsUpdateResult says what the CP runs now, and the packages for the
// asking machine's platform.
type AgentsUpdateResult struct {
	Message   string            `json:"message"`
	Versions  map[string]string `json:"versions,omitempty"`
	Artifacts []AgentArtifact   `json:"artifacts,omitempty"`
}

// AgentsAvailableParams are the agent versions every machine runs, and
// their packages for the client's platform.
type AgentsAvailableParams struct {
	Versions  map[string]string `json:"versions,omitempty"`
	Artifacts []AgentArtifact   `json:"artifacts"`
}

// AgentsInstallParams are the agent versions every machine runs and their
// packages for the machine's platform.
type AgentsInstallParams struct {
	Versions  map[string]string `json:"versions,omitempty"`
	Artifacts []AgentArtifact   `json:"artifacts"`
}

// AgentsInstallResult names the agent versions the machine's new sessions
// start on now.
type AgentsInstallResult struct {
	Agents map[string]string `json:"agents"`
}

// UpdateStatus says whether the swarm is being updated: Installing names
// the workers restarting into new versions now, Draining those waiting for
// their turns to finish first.
type UpdateStatus struct {
	Label      string   `json:"label,omitempty"`
	Installing []string `json:"installing,omitempty"`
	Draining   []string `json:"draining,omitempty"`
}

// Busy reports whether a window should wait: workers are restarting.
func (s UpdateStatus) Busy() bool { return len(s.Installing) > 0 }

// AskMachine sends request to this machine's socket (CredentialSocketEnv),
// which passes it to the CP, and returns the answer's "result".
func AskMachine(request any, timeout time.Duration) (json.RawMessage, error) {
	return askMachine(request, "result", timeout)
}

// AskSocket is AskMachine on the machine socket at socket.
func AskSocket(socket string, request any, timeout time.Duration) (json.RawMessage, error) {
	return askSocket(socket, request, "result", timeout)
}

// UpdateAgents asks the CP, through this machine, to look for newer agent
// versions now.
func UpdateAgents() (AgentsUpdateResult, error) {
	var result AgentsUpdateResult
	raw, err := AskMachine(map[string]string{"action": MethodAgentsUpdate}, 30*time.Minute)
	if err == nil {
		err = json.Unmarshal(raw, &result)
	}
	return result, err
}

// OlderVersion says whether version a is older than b, comparing their
// numbers; a version it cannot read is not older.
func OlderVersion(a, b string) bool {
	numbers := func(v string) []int {
		v, _, _ = strings.Cut(v, "-")
		var out []int
		for _, part := range strings.Split(v, ".") {
			n, err := strconv.Atoi(part)
			if err != nil {
				return nil
			}
			out = append(out, n)
		}
		return out
	}
	x, y := numbers(a), numbers(b)
	if x == nil || y == nil {
		return false
	}
	return slices.Compare(x, y) < 0
}
