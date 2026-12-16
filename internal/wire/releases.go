package wire

// MethodWorkerUpdate asks a worker to install a release and restart into
// it (CP → worker).
const MethodWorkerUpdate = "worker.update"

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
