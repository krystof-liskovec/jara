package controlplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/wire"
)

const nativeBackend = "0000abcd-0000-4000-8000-000000000001"

// upload is a native upload stream, its bodies compressed or not.
func upload(t *testing.T, batch wire.NativeBatch, bodies [][]byte) *bytes.Buffer {
	t.Helper()
	var stream bytes.Buffer
	if err := wire.WriteJSONLine(&stream, batch); err != nil {
		t.Fatal(err)
	}
	w := wire.NativeBodies(&stream, batch.Zstd)
	for _, body := range bodies {
		_, _ = w.Write(body)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &stream
}

// get reads what sendNative wrote for h.
func get(t *testing.T, s *Server, h wire.NativeHeader) (wire.NativeBatch, [][]byte, int) {
	t.Helper()
	var out bytes.Buffer
	if err := s.sendNative(context.Background(), &out, "", h); err != nil {
		t.Fatal(err)
	}
	size := out.Len()
	line, err := wire.ReadLine(&out)
	if err != nil {
		t.Fatal(err)
	}
	var batch wire.NativeBatch
	if err = json.Unmarshal(line, &batch); err != nil {
		t.Fatal(err)
	}
	bodies, err := wire.ReadNativeBodies(&out, batch.Zstd, batch.Sizes())
	if err != nil {
		t.Fatal(err)
	}
	return batch, bodies, size
}

func TestNativeFilesTravelCompressedAndOnlyWhatIsMissing(t *testing.T) {
	s, one, _, w := checkpointServer(t)
	ctx := context.Background()
	record := []byte(`{"id":"th1","cwd":"/jara-workspace","segments":[]}`)
	start := []byte(strings.Repeat(`{"line":"the same line again"}`+"\n", 200))
	more := []byte(`{"turn":2}` + "\n")
	piece := wire.NativePiece{Conversation: "th1", Agent: "codex", BackendID: nativeBackend, RelPath: "sessions/rollout-" + nativeBackend + ".jsonl"}

	// An older machine's upload, uncompressed; then a compressed one.
	first := piece
	first.Size = int64(len(start))
	batch := wire.NativeBatch{Records: []wire.NativeRecord{{Conversation: "th1", Size: int64(len(record))}}, Files: []wire.NativePiece{first}}
	h := wire.NativeHeader{Workspace: w.ID, Epoch: 1}
	if answer, err := s.receiveNative(ctx, one, upload(t, batch, [][]byte{record, start}), h); err != nil || answer.Files[0].Length != int64(len(start)) {
		t.Fatalf("plain upload: %+v %v", answer, err)
	}
	next := piece
	next.Offset, next.Size, next.Tail = int64(len(start)), int64(len(more)), start[len(start)-64:]
	batch = wire.NativeBatch{Files: []wire.NativePiece{next}, Zstd: true}
	if answer, err := s.receiveNative(ctx, one, upload(t, batch, [][]byte{more}), h); err != nil || answer.Files[0].Length != int64(len(start)+len(more)) {
		t.Fatalf("compressed upload: %+v %v", answer, err)
	}
	whole := append(append([]byte(nil), start...), more...)

	// An older machine gets everything whole and plain.
	batch, bodies, plainSize := get(t, s, wire.NativeHeader{Workspace: w.ID, Epoch: 1, Get: true})
	if batch.Zstd || batch.Records[0].Kept || batch.Files[0].Offset != 0 || !bytes.Equal(bodies[0], record) || !bytes.Equal(bodies[1], whole) {
		t.Fatalf("an older machine's get: %+v", batch)
	}
	// Compressed, it is smaller.
	batch, bodies, zstdSize := get(t, s, wire.NativeHeader{Workspace: w.ID, Epoch: 1, Get: true, Zstd: true})
	if !batch.Zstd || !bytes.Equal(bodies[1], whole) || zstdSize >= plainSize {
		t.Fatalf("compressed get: %d bytes, plain %d", zstdSize, plainSize)
	}
	// A machine that has the record and the start gets the rest.
	hash := func(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
	have := &wire.NativeHave{Records: map[string]string{"th1": hash(record)},
		Files: []wire.NativeHeld{{Conversation: "th1", Agent: "codex", BackendID: nativeBackend, Length: int64(len(start)), SHA256: hash(start)}}}
	batch, bodies, _ = get(t, s, wire.NativeHeader{Workspace: w.ID, Epoch: 1, Get: true, Zstd: true, Have: have})
	if !batch.Records[0].Kept || len(bodies[0]) != 0 || batch.Files[0].Offset != int64(len(start)) || !bytes.Equal(bodies[1], more) {
		t.Fatalf("a get with what the machine has: %+v %q", batch, bodies)
	}
	// What does not match is sent whole.
	have.Records["th1"], have.Files[0].SHA256 = hash([]byte("other")), hash([]byte("other"))
	batch, bodies, _ = get(t, s, wire.NativeHeader{Workspace: w.ID, Epoch: 1, Get: true, Have: have})
	if batch.Records[0].Kept || batch.Files[0].Offset != 0 || !bytes.Equal(bodies[1], whole) {
		t.Fatalf("a get with what differs: %+v", batch)
	}
}

func TestALargeNativeFileIsSentInPieces(t *testing.T) {
	defer func(size int) { nativePieceSize = size }(nativePieceSize)
	nativePieceSize = 100
	s, one, _, w := checkpointServer(t)
	whole := []byte(strings.Repeat(`{"line":"text"}`+"\n", 20)) // 320 bytes
	batch := wire.NativeBatch{Files: []wire.NativePiece{{Conversation: "th1", Agent: "codex", BackendID: nativeBackend,
		RelPath: "sessions/rollout-" + nativeBackend + ".jsonl", Size: int64(len(whole))}}}
	if _, err := s.receiveNative(context.Background(), one, upload(t, batch, [][]byte{whole}), wire.NativeHeader{Workspace: w.ID, Epoch: 1}); err != nil {
		t.Fatal(err)
	}
	batch, bodies, _ := get(t, s, wire.NativeHeader{Workspace: w.ID, Epoch: 1, Get: true, Zstd: true, Pieces: true})
	if len(batch.Files) != 4 || batch.Files[3].Offset != 300 || batch.Files[3].Size != 20 {
		t.Fatalf("pieces: %+v", batch.Files)
	}
	if got := bytes.Join(bodies[len(batch.Records):], nil); !bytes.Equal(got, whole) {
		t.Fatalf("the pieces make %d bytes of %d", len(got), len(whole))
	}
	batch, _, _ = get(t, s, wire.NativeHeader{Workspace: w.ID, Epoch: 1, Get: true})
	if len(batch.Files) != 1 {
		t.Fatalf("an older machine got %d pieces", len(batch.Files))
	}
}

// The start of a file whose upload was cut off is only sent back to the
// machine that has the rest of it.
func TestAnUnfinishedUploadGoesToNoOtherMachine(t *testing.T) {
	s, one, two, w := checkpointServer(t)
	line := []byte(`{"line":"text"}` + "\n")
	piece := wire.NativePiece{Conversation: "th1", Agent: "codex", BackendID: nativeBackend,
		RelPath: "sessions/rollout-" + nativeBackend + ".jsonl", Size: int64(len(line)), More: true}
	send := func(p wire.NativePiece) {
		t.Helper()
		if _, err := s.receiveNative(context.Background(), one, upload(t, wire.NativeBatch{Files: []wire.NativePiece{p}}, [][]byte{line}),
			wire.NativeHeader{Workspace: w.ID, Epoch: 1}); err != nil {
			t.Fatal(err)
		}
	}
	files := func(l *link, have *wire.NativeHave) int {
		t.Helper()
		var out bytes.Buffer
		if err := s.sendNative(context.Background(), &out, l.machine.ID, wire.NativeHeader{Workspace: w.ID, Get: true, Pieces: true, Have: have}); err != nil {
			t.Fatal(err)
		}
		var batch wire.NativeBatch
		first, err := wire.ReadLine(&out)
		if err == nil {
			err = json.Unmarshal(first, &batch)
		}
		if err != nil {
			t.Fatal(err)
		}
		return len(batch.Files)
	}
	sum := sha256.Sum256(line)
	have := &wire.NativeHave{Files: []wire.NativeHeld{{Conversation: "th1", Agent: "codex", BackendID: nativeBackend,
		Length: int64(len(line)), SHA256: hex.EncodeToString(sum[:])}}}
	send(piece)
	if got := []int{files(two, nil), files(two, have), files(one, nil), files(one, have)}; got[0]+got[1]+got[2] != 0 || got[3] != 1 {
		t.Fatalf("sent to another, to another with the start, to its own without the file, to its own: %v", got)
	}
	piece.Offset, piece.Tail, piece.More = int64(len(line)), line, false
	send(piece)
	if files(two, nil) != 1 {
		t.Fatal("a finished upload is not sent")
	}
}
