package wire

import (
	"bufio"
	"bytes"
	"io"
	"regexp"

	"github.com/klauspost/compress/zstd"
)

// MethodWorkerUpdate asks a worker to install a release and restart into
// it (CP → worker). MethodReleaseAvailable tells a client of a newly
// published release for its platform (CP → client, a notification with
// UpdateParams); a client installs it when its owner says so.
const (
	MethodWorkerUpdate     = "worker.update"
	MethodReleaseAvailable = "release.available"
)

// ReleaseHeader opens a release stream: the CP answers with the artifact's
// bytes, then closes the stream. With Encoding EncodingZstd it may send
// them zstd-compressed; a CP from before it sends them as they are, so the
// reader tells by the first bytes (ReleaseReader).
type ReleaseHeader struct {
	Type     string `json:"type"` // StreamRelease
	Version  string `json:"version"`
	Name     string `json:"name"`
	Encoding string `json:"encoding,omitempty"`
}

// EncodingZstd asks for a zstd-compressed artifact.
const EncodingZstd = "zstd"

// zstdMagic begins every zstd frame; an artifact (an ELF binary) never does.
var zstdMagic = []byte{0x28, 0xb5, 0x2f, 0xfd}

// ReleaseReader reads an artifact from a release stream, decompressing it
// when the CP sent it compressed. Close releases the decoder.
func ReleaseReader(r io.Reader) (io.ReadCloser, error) {
	buffered := bufio.NewReader(r)
	head, err := buffered.Peek(len(zstdMagic))
	if err != nil && err != io.EOF {
		return nil, err
	}
	if !bytes.Equal(head, zstdMagic) {
		return io.NopCloser(buffered), nil
	}
	decoder, err := zstd.NewReader(buffered, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	return decoder.IOReadCloser(), nil
}

// UpdateParams names the release and the artifact the worker installs.
// To a worker, an empty Version keeps its binary, Agents names the agent
// CLI versions it is to run, and AgentArtifacts their packages for its
// platform, which it fetches on agent streams.
type UpdateParams struct {
	Version        string            `json:"version"`
	Name           string            `json:"name"`
	SHA256         string            `json:"sha256"`
	Size           int64             `json:"size"`
	Agents         map[string]string `json:"agents,omitempty"`
	AgentArtifacts []AgentArtifact   `json:"agent_artifacts,omitempty"`
}

// Agent CLIs the control plane distributes, and their npm packages.
var AgentPackages = map[string]string{
	"codex":  "@openai/codex",
	"claude": "@anthropic-ai/claude-code",
}

// AgentVersionRE is what a pinned agent version looks like: an exact
// version, as npm publishes it.
var AgentVersionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
