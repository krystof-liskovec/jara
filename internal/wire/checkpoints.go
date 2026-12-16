package wire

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
type NativeHeader struct {
	Type      string `json:"type"`
	Workspace string `json:"workspace"`
	Epoch     int64  `json:"epoch"`
	Get       bool   `json:"get,omitempty"`
}

// NativeBatch lists conversation records and native file pieces.
type NativeBatch struct {
	Records []NativeRecord `json:"records,omitempty"`
	Files   []NativePiece  `json:"files,omitempty"`
}

// NativeRecord is a conversation's router record, Size bytes long.
type NativeRecord struct {
	Conversation string `json:"conversation"`
	Size         int64  `json:"size"`
}

// NativePiece is Size bytes of a native file at Offset; Tail is the stored
// copy's last bytes before Offset, which the CP checks.
type NativePiece struct {
	Conversation string `json:"conversation"`
	Agent        string `json:"agent"`
	BackendID    string `json:"backend_id"`
	RelPath      string `json:"rel_path,omitempty"`
	Offset       int64  `json:"offset"`
	Size         int64  `json:"size"`
	Tail         []byte `json:"tail,omitempty"`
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
