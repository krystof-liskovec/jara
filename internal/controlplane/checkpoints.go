package controlplane

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// commitCheckpoint records a checkpoint the machine pushed to the mirror.
func (s *Server) commitCheckpoint(ctx context.Context, l *link, params json.RawMessage) (any, error) {
	var p wire.CheckpointParams
	if json.Unmarshal(params, &p) != nil {
		return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid parameters"}
	}
	prefix := wire.CheckpointRefs(p.Workspace)
	if !strings.HasPrefix(p.Ref, prefix) {
		return nil, wire.Errorf(wire.ReasonNotPermitted, "%s is outside %s", p.Ref, prefix)
	}
	switch p.Kind {
	case cpstore.CheckpointTurn, cpstore.CheckpointPeriodic, cpstore.CheckpointFiles, cpstore.CheckpointFinal, cpstore.CheckpointAside:
	default:
		return nil, &wire.Error{Code: wire.CodeInvalidParams, Message: "unknown checkpoint kind " + p.Kind}
	}
	dir, err := s.mirror(p.Workspace)
	if err != nil {
		return nil, err
	}
	// The ref must be in the mirror and name the commit.
	if have, err := gitOutput(dir, "rev-parse", "--verify", "--quiet", p.Ref+"^{commit}"); err != nil || have != p.Commit {
		return nil, wire.Errorf(wire.ReasonNotPermitted, "%s is not %s in the mirror", p.Ref, p.Commit)
	}
	c, err := s.store.RecordCheckpoint(ctx, cpstore.Checkpoint{Workspace: p.Workspace, Epoch: p.Epoch, Machine: l.machine.ID,
		Kind: p.Kind, Ref: p.Ref, Commit: p.Commit, Tree: p.Tree, Branch: p.Branch, Head: p.Head})
	if errors.Is(err, cpstore.ErrStaleEpoch) {
		return nil, wire.Errorf(wire.ReasonStaleEpoch, "the lease on %s moved on", p.Workspace)
	}
	if err != nil {
		return nil, err
	}
	return wire.CheckpointResult{Seq: c.Seq}, nil
}

// latestCheckpoint is the checkpoint a workspace continues from, if any.
func (s *Server) latestCheckpoint(ctx context.Context, workspace string) (*wire.Checkpoint, error) {
	c, err := s.store.LatestCheckpoint(ctx, workspace)
	if errors.Is(err, cpstore.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &wire.Checkpoint{Seq: c.Seq, Kind: c.Kind, Ref: c.Ref, Commit: c.Commit, Tree: c.Tree, Branch: c.Branch, Head: c.Head}, nil
}

// serveNative receives a machine's native files, or sends them with Get.
func (s *Server) serveNative(ctx context.Context, l *link, in *wire.Incoming) {
	var h wire.NativeHeader
	if err := in.Decode(&h); err != nil {
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "invalid native header"))
		return
	}
	lease, err := s.store.Lease(ctx, h.Workspace)
	if err != nil || !lease.Active() || lease.Machine != l.machine.ID || lease.Epoch != h.Epoch {
		in.Refuse(wire.Errorf(wire.ReasonStaleEpoch, "%s does not hold %s at epoch %d", l.machine.Name, h.Workspace, h.Epoch))
		return
	}
	if in.Accept() != nil {
		in.Close()
		return
	}
	defer in.Close()
	if h.Get {
		if err = s.sendNative(ctx, in, l.machine.ID, h); err != nil {
			s.log.Printf("%s: send the native files of %s: %v", l.machine.Name, h.Workspace, err)
		}
		return
	}
	answer, err := s.receiveNative(ctx, l, in, h)
	if err != nil {
		answer.Error = err.Error()
		s.log.Printf("%s: native files of %s: %v", l.machine.Name, h.Workspace, err)
	}
	_ = wire.WriteJSONLine(in, answer)
}

func (s *Server) receiveNative(ctx context.Context, l *link, in io.Reader, h wire.NativeHeader) (wire.NativeAnswer, error) {
	var answer wire.NativeAnswer
	line, err := wire.ReadLine(in)
	if err != nil {
		return answer, err
	}
	var batch wire.NativeBatch
	if err = json.Unmarshal(line, &batch); err != nil {
		return answer, fmt.Errorf("invalid native batch")
	}
	bodies, done, err := wire.NativeBodyReader(in, batch.Zstd)
	if err != nil {
		return answer, err
	}
	defer done()
	for _, r := range batch.Records {
		data, err := wire.ReadNativeBody(bodies, r.Size)
		if err != nil {
			return answer, err
		}
		if err = s.store.SetRecord(ctx, l.machine.ID, h.Epoch, h.Workspace, r.Conversation, data); err != nil {
			return answer, err
		}
	}
	for _, piece := range batch.Files {
		data, err := wire.ReadNativeBody(bodies, piece.Size)
		if err != nil {
			return answer, err
		}
		f := cpstore.NativeFile{Workspace: h.Workspace, Conversation: piece.Conversation, Agent: piece.Agent,
			BackendID: piece.BackendID, RelPath: piece.RelPath}
		if piece.More {
			f.Uploading = l.machine.ID
		}
		length, err := s.store.AppendNative(ctx, l.machine.ID, h.Epoch, f, piece.Offset, piece.Tail, data)
		switch {
		case errors.Is(err, cpstore.ErrRepair):
			answer.Files = append(answer.Files, wire.NativeStored{Length: length, Repair: true})
		case err != nil:
			return answer, err
		default:
			answer.Files = append(answer.Files, wire.NativeStored{Length: length})
		}
	}
	return answer, nil
}

// nativePieceSize is how much of a file one piece sends; tests lower it.
var nativePieceSize = wire.NativePieceSize

// sendNative writes the workspace's records and native files: of what the
// machine said it has (h.Have), only what it lacks. A file whose upload was
// cut off goes only to the machine that has the rest of it: another agent
// would go on without what is missing, and nobody would know.
func (s *Server) sendNative(ctx context.Context, w io.Writer, machine string, h wire.NativeHeader) error {
	workspace := h.Workspace
	files, err := s.store.NativeFiles(ctx, workspace)
	if err != nil {
		return err
	}
	conversations, err := s.store.Conversations(ctx, workspace)
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, c := range conversations {
		ids[c.ID] = true
	}
	for _, f := range files {
		ids[f.Conversation] = true
	}
	var have wire.NativeHave
	if h.Have != nil {
		have = *h.Have
	}
	held := map[string]wire.NativeHeld{}
	for _, f := range have.Files {
		held[f.Conversation+"/"+f.Agent+"/"+f.BackendID] = f
	}
	batch := wire.NativeBatch{Zstd: h.Zstd}
	var bodies [][]byte
	for id := range ids {
		record, err := os.ReadFile(s.store.RecordPath(id))
		if err != nil {
			continue
		}
		if hash, ok := have.Records[id]; ok && hash == sha256Hex(record) {
			batch.Records = append(batch.Records, wire.NativeRecord{Conversation: id, Kept: true})
			bodies = append(bodies, nil)
			continue
		}
		batch.Records = append(batch.Records, wire.NativeRecord{Conversation: id, Size: int64(len(record))})
		bodies = append(bodies, record)
	}
	for _, f := range files {
		data, err := os.ReadFile(s.store.NativePath(f))
		if err != nil {
			return err
		}
		data = data[:min(int64(len(data)), f.Length)]
		var offset int64
		if start, ok := held[f.Conversation+"/"+f.Agent+"/"+f.BackendID]; ok && start.Length > 0 &&
			start.Length <= int64(len(data)) && sha256Hex(data[:start.Length]) == start.SHA256 {
			offset, data = start.Length, data[start.Length:]
		}
		if f.Uploading != "" && (f.Uploading != machine || offset == 0) {
			s.log.Printf("workspace %s: the upload of the %s session %s was cut off; the agent is briefed on the transcript instead", workspace, f.Agent, f.BackendID)
			continue
		}
		if !h.Pieces && len(data) > wire.MaxNativeBody {
			// An older machine would refuse the whole batch. Without the
			// file it briefs the agent on the transcript instead.
			s.log.Printf("workspace %s: the %s session %s is too large for a machine of this version", workspace, f.Agent, f.BackendID)
			continue
		}
		for first := true; first || len(data) > 0; first = false {
			size := len(data)
			if h.Pieces {
				size = min(size, nativePieceSize)
			}
			batch.Files = append(batch.Files, wire.NativePiece{Conversation: f.Conversation, Agent: f.Agent,
				BackendID: f.BackendID, RelPath: f.RelPath, Offset: offset, Size: int64(size)})
			bodies = append(bodies, data[:size])
			offset, data = offset+int64(size), data[size:]
		}
	}
	if err = wire.WriteJSONLine(w, batch); err != nil {
		return err
	}
	out := wire.NativeBodies(w, batch.Zstd)
	for _, b := range bodies {
		if _, err = out.Write(b); err != nil {
			return err
		}
	}
	return out.Close()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
