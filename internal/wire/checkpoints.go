package wire

import (
	"fmt"
	"io"

	"github.com/klauspost/compress/zstd"
)

// GitHeader opens a git-upload or git-receive stream on a workspace's mirror
// for the lease at Epoch, which the machine must hold.
type GitHeader struct {
	Type      string `json:"type"`
	Workspace string `json:"workspace"`
	Epoch     int64  `json:"epoch"`
}

// CheckpointRefs is the ref namespace a workspace's machine may push to.
func CheckpointRefs(workspace string) string { return "refs/jara/" + workspace + "/" }

// MethodCheckpointCommit records a checkpoint whose commit the machine has
// pushed (machine → CP).
const MethodCheckpointCommit = "checkpoint.commit"

// Checkpoint is a recorded working tree: a commit in the workspace's mirror.
type Checkpoint struct {
	Seq    int64  `json:"seq,omitempty"`
	Kind   string `json:"kind"`
	Ref    string `json:"ref"`
	Commit string `json:"commit"`
	Tree   string `json:"tree"`
	Branch string `json:"branch,omitempty"`
	Head   string `json:"head,omitempty"`
}

// CheckpointParams commits a checkpoint for the lease at Epoch.
type CheckpointParams struct {
	Workspace string `json:"workspace"`
	Epoch     int64  `json:"epoch"`
	Checkpoint
}

// CheckpointResult gives the checkpoint's seq.
type CheckpointResult struct {
	Seq int64 `json:"seq"`
}

// NativeHeader opens a native stream for the lease at Epoch. With Get the
// CP sends the workspace's native files; otherwise the machine uploads.
//
// Both directions carry a NativeBatch line followed by the bodies in order:
// each record's, then each file's. An upload is answered by a NativeAnswer
// line.
//
// A Get may say what the machine has (Have) and that it reads compressed
// bodies (Zstd). A CP that knows them sends a record the machine has as
// Kept, without a body, and of a file the machine has the start of only the
// rest, at the Offset of the machine's copy. An older CP ignores both and
// sends everything whole, uncompressed.
//
// With Pieces the machine also takes a large file as several pieces in a
// row, each at the offset where the one before ends. Without it, a CP
// leaves out a file whose body would pass MaxNativeBody.
type NativeHeader struct {
	Type      string      `json:"type"`
	Workspace string      `json:"workspace"`
	Epoch     int64       `json:"epoch"`
	Get       bool        `json:"get,omitempty"`
	Have      *NativeHave `json:"have,omitempty"`
	Zstd      bool        `json:"zstd,omitempty"`
	Pieces    bool        `json:"pieces,omitempty"`
}

// NativeHave is what a machine has of a workspace's conversations, in
// their canonical form.
type NativeHave struct {
	Records map[string]string `json:"records,omitempty"` // conversation → sha256 of its record
	Files   []NativeHeld      `json:"files,omitempty"`
}

// NativeHeld is the start of a native file a machine has: Length bytes
// whose sha256 is SHA256.
type NativeHeld struct {
	Conversation string `json:"conversation"`
	Agent        string `json:"agent"`
	BackendID    string `json:"backend_id"`
	Length       int64  `json:"length"`
	SHA256       string `json:"sha256"`
}

// FeatureNativeZstd, in a Welcome's Features, says the CP reads uploads
// whose bodies are compressed (NativeBatch.Zstd).
const FeatureNativeZstd = "native-zstd"

// FeatureNativePieces, in a Welcome's Features, says the CP sends large
// native files in pieces (NativeHeader.Pieces), so it can be given files
// of any size.
const FeatureNativePieces = "native-pieces"

// NativeBatch lists conversation records and native file pieces. With Zstd
// the bodies that follow are one zstd stream.
type NativeBatch struct {
	Records []NativeRecord `json:"records,omitempty"`
	Files   []NativePiece  `json:"files,omitempty"`
	Zstd    bool           `json:"zstd,omitempty"`
}

// NativeRecord is a conversation's router record, Size bytes long; Kept,
// it is the record the machine said it has, and has no body.
type NativeRecord struct {
	Conversation string `json:"conversation"`
	Size         int64  `json:"size"`
	Kept         bool   `json:"kept,omitempty"`
}

// NativePiece is Size bytes of a native file at Offset; Tail is the stored
// copy's last bytes before Offset, which the CP checks. From the CP, Offset
// is the length of the start the machine said it has.
type NativePiece struct {
	Conversation string `json:"conversation"`
	Agent        string `json:"agent"`
	BackendID    string `json:"backend_id"`
	RelPath      string `json:"rel_path,omitempty"`
	Offset       int64  `json:"offset"`
	Size         int64  `json:"size"`
	Tail         []byte `json:"tail,omitempty"`
	// More, in an upload: the machine has more of the file, sent next. Until
	// then the stored copy is unfinished.
	More bool `json:"more,omitempty"`
}

// NativeAnswer answers an upload: per file, the stored length, or Repair
// when the piece did not continue the stored copy.
type NativeAnswer struct {
	Files []NativeStored `json:"files"`
	Error string         `json:"error,omitempty"`
}

// NativeStored is one file's answer.
type NativeStored struct {
	Length int64 `json:"length"`
	Repair bool  `json:"repair,omitempty"`
}

// MaxNativeBody bounds one record or file body on a native stream.
const MaxNativeBody = 64 << 20

// NativePieceSize is how much of a native file one piece carries.
const NativePieceSize = 32 << 20

// NativeBodies writes a native stream's bodies, compressed with zstd;
// closing it ends the compressed stream, not w.
func NativeBodies(w io.Writer, compressed bool) io.WriteCloser {
	if !compressed {
		return nopCloser{w}
	}
	z, err := zstd.NewWriter(w, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(1<<20))
	if err != nil {
		return errWriter{err}
	}
	return z
}

// NativeBodyReader reads the bodies that follow a native batch line on r;
// done releases it.
func NativeBodyReader(r io.Reader, compressed bool) (bodies io.Reader, done func(), err error) {
	if !compressed {
		return r, func() {}, nil
	}
	z, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(MaxNativeBody+(1<<20)))
	if err != nil {
		return nil, nil, err
	}
	return z, z.Close, nil
}

// ReadNativeBody reads one body of size bytes.
func ReadNativeBody(r io.Reader, size int64) ([]byte, error) {
	if size < 0 || size > MaxNativeBody {
		return nil, fmt.Errorf("a native body of %d bytes is too large", size)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

// ReadNativeBodies reads the bodies of the sizes given that follow a
// native batch line on r.
func ReadNativeBodies(r io.Reader, compressed bool, sizes []int64) ([][]byte, error) {
	r, done, err := NativeBodyReader(r, compressed)
	if err != nil {
		return nil, err
	}
	defer done()
	bodies := make([][]byte, 0, len(sizes))
	for _, size := range sizes {
		body, err := ReadNativeBody(r, size)
		if err != nil {
			return nil, err
		}
		bodies = append(bodies, body)
	}
	return bodies, nil
}

// Sizes lists the batch's body sizes, in order.
func (b NativeBatch) Sizes() []int64 {
	var sizes []int64
	for _, r := range b.Records {
		sizes = append(sizes, r.Size)
	}
	for _, f := range b.Files {
		sizes = append(sizes, f.Size)
	}
	return sizes
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

type errWriter struct{ err error }

func (e errWriter) Write([]byte) (int, error) { return 0, e.err }
func (e errWriter) Close() error              { return e.err }
