package wire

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
type UpdateParams struct {
	Version string `json:"version"`
	Name    string `json:"name"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}
