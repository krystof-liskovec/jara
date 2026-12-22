package machine

import (
	"encoding/json"
	"errors"
	"io"

	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/nativestate"
	"krystof.liskovec/jara/internal/wire"
)

// openNative opens a native stream with header h.
func (c *checkpointer) openNative(h wire.NativeHeader) (io.ReadWriteCloser, error) {
	link := c.link.Load()
	if link == nil {
		return nil, errors.New("not linked")
	}
	h.Type = wire.StreamNative
	return link.Open(h)
}

// sendNative uploads what the control plane lacks of the workspace's
// conversations, large files in several rounds, and sends a file whole
// again when it asks for a repair.
func (c *checkpointer) sendNative(workspace string, epoch int64, root string) error {
	path := c.nativePath(workspace)
	state := nativestate.Load(path)
	state.Pieces = c.pieces.Load()
	repaired := false
	for {
		upload, err := nativestate.Collect(state, root, journal.Conversations(journal.Root(), workspace))
		if err == nil && upload.Empty() && state.Changed() {
			err = state.Save(path) // where the rollouts are
		}
		if err != nil || upload.Empty() {
			return err
		}
		stream, err := c.openNative(wire.NativeHeader{Workspace: workspace, Epoch: epoch})
		if err != nil {
			return err
		}
		answer, err := exchangeNative(stream, upload, c.compress.Load())
		stream.Close()
		if err != nil {
			return err
		}
		repair := upload.Stored(state, answer)
		if err = state.Save(path); err != nil || !repair && !upload.More || repair && repaired {
			return err
		}
		repaired = repaired || repair
	}
}

// exchangeNative sends an upload, its bodies compressed when the control
// plane reads them so, and reads the answer.
func exchangeNative(stream io.ReadWriter, upload *nativestate.Upload, compressed bool) (wire.NativeAnswer, error) {
	var answer wire.NativeAnswer
	batch := upload.Batch
	batch.Zstd = compressed
	if err := wire.WriteJSONLine(stream, batch); err != nil {
		return answer, err
	}
	bodies := wire.NativeBodies(stream, compressed)
	for _, body := range upload.Bodies {
		if _, err := bodies.Write(body); err != nil {
			return answer, err
		}
	}
	if err := bodies.Close(); err != nil {
		return answer, err
	}
	line, err := wire.ReadLine(stream)
	if err != nil {
		return answer, err
	}
	if err = json.Unmarshal(line, &answer); err != nil {
		return answer, err
	}
	if answer.Error != "" {
		return answer, errors.New(answer.Error)
	}
	return answer, nil
}

// fetchNative installs the workspace's conversations from the control
// plane, which sends only what this machine lacks of them, compressed.
func (c *checkpointer) fetchNative(workspace string, epoch int64, root string) error {
	path := c.nativePath(workspace)
	state := nativestate.Load(path)
	held := nativestate.Holding(state, root)
	stream, err := c.openNative(wire.NativeHeader{Workspace: workspace, Epoch: epoch, Get: true, Have: &held.Have, Zstd: true, Pieces: true})
	if err != nil {
		return err
	}
	defer stream.Close()
	line, err := wire.ReadLine(stream)
	if err != nil {
		return err
	}
	var batch wire.NativeBatch
	if err = json.Unmarshal(line, &batch); err != nil {
		return err
	}
	bodies, err := wire.ReadNativeBodies(stream, batch.Zstd, batch.Sizes())
	if err != nil {
		return err
	}
	if batch, bodies, err = held.Complete(batch, bodies); err != nil {
		return err
	}
	if err = nativestate.Install(state, root, batch, bodies); err != nil {
		return err
	}
	return state.Save(path)
}
