package wire

import "regexp"

// MethodWorkerUpdate asks a worker to install a release and restart into
// it (CP → worker). MethodReleaseAvailable tells a client of a newly
// published release for its platform (CP → client, a notification with
// UpdateParams); a client installs it when its owner says so.
const (
	MethodWorkerUpdate     = "worker.update"
	MethodReleaseAvailable = "release.available"
)

// ReleaseHeader opens a release stream: the CP answers with the artifact's
// bytes, then closes the stream.
type ReleaseHeader struct {
	Type    string `json:"type"` // StreamRelease
	Version string `json:"version"`
	Name    string `json:"name"`
}

// UpdateParams names the release and the artifact the worker installs.
// To a worker, an empty Version keeps its binary, and Agents names the agent
// CLI versions it installs (the control plane's pins).
type UpdateParams struct {
	Version string            `json:"version"`
	Name    string            `json:"name"`
	SHA256  string            `json:"sha256"`
	Size    int64             `json:"size"`
	Agents  map[string]string `json:"agents,omitempty"`
}

// Agent CLIs the control plane may pin, and their npm packages.
var AgentPackages = map[string]string{
	"codex":  "@openai/codex",
	"claude": "@anthropic-ai/claude-code",
}

// AgentVersionRE is what a pinned agent version looks like: an exact
// version, as npm publishes it.
var AgentVersionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
