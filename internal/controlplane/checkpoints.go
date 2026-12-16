package controlplane

import (
	"context"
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
		if err = s.sendNative(ctx, in, h.Workspace); err != nil {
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
	body := func(size int64) ([]byte, error) {
		if size < 0 || size > wire.MaxNativeBody {
			return nil, fmt.Errorf("a native body of %d bytes is too large", size)
		}
		data := make([]byte, size)
		_, err := io.ReadFull(in, data)
		return data, err
	}
	for _, r := range batch.Records {
		data, err := body(r.Size)
		if err != nil {
			return answer, err
		}
		if err = s.store.SetRecord(ctx, l.machine.ID, h.Epoch, h.Workspace, r.Conversation, data); err != nil {
			return answer, err
		}
	}
	for _, piece := range batch.Files {
		data, err := body(piece.Size)
		if err != nil {
			return answer, err
		}
		f := cpstore.NativeFile{Workspace: h.Workspace, Conversation: piece.Conversation, Agent: piece.Agent,
			BackendID: piece.BackendID, RelPath: piece.RelPath}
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

// sendNative writes the workspace's records and native files.
func (s *Server) sendNative(ctx context.Context, w io.Writer, workspace string) error {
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
	var batch wire.NativeBatch
	var bodies [][]byte
	for id := range ids {
		record, err := os.ReadFile(s.store.RecordPath(id))
		if err != nil {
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
		batch.Files = append(batch.Files, wire.NativePiece{Conversation: f.Conversation, Agent: f.Agent,
			BackendID: f.BackendID, RelPath: f.RelPath, Size: int64(len(data))})
		bodies = append(bodies, data)
	}
	if err = wire.WriteJSONLine(w, batch); err != nil {
		return err
	}
	for _, b := range bodies {
		if _, err = w.Write(b); err != nil {
			return err
		}
	}
	return nil
}
