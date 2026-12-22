package nativestate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/portable"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/wire"
)

// codexThread stores a conversation with a rollout of one line, uploaded.
func codexThread(t *testing.T, home string, server *cp) (root string, state *State) {
	t.Helper()
	machine(t, home)
	root = filepath.Join(home, "demo")
	if err := agentrouter.StoreThread(&agentrouter.Thread{ID: "th1", CWD: root,
		Segments: []agentrouter.ThreadSegment{{Agent: protocol.AgentCodex, BackendID: backend}}}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(rolloutPath(home)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rolloutPath(home), []byte(`{"cwd":"`+root+`"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	state = Load(filepath.Join(home, "state.json"))
	u := must(Collect(state, root, []string{"th1"}))
	u.Stored(state, server.store(t, u))
	return root, state
}

// A session file too large for the control plane is not cut back to the
// start it has when the workspace is prepared again.
func TestAFileTooLargeToSendStaysWhole(t *testing.T) {
	home, server := t.TempDir(), &cp{records: map[string][]byte{}, files: map[string][]byte{}}
	root, state := codexThread(t, home, server)
	appendLine(t, rolloutPath(home), strings.Repeat("x", portable.MaxNativeFile))
	before := must(os.Stat(rolloutPath(home))).Size()
	if u := must(Collect(state, root, []string{"th1"})); !u.Empty() {
		t.Fatalf("sent %d files to a control plane that takes no pieces", len(u.Batch.Files))
	}
	held := Holding(state, root)
	batch, bodies := server.get(&held.Have)
	batch, bodies, err := held.Complete(batch, bodies)
	if err != nil {
		t.Fatal(err)
	}
	if err = Install(state, root, batch, bodies); err != nil {
		t.Fatal(err)
	}
	if after := must(os.Stat(rolloutPath(home))).Size(); after != before {
		t.Fatalf("the session went from %d to %d bytes", before, after)
	}
}

func TestALargeFileGoesUpInPieces(t *testing.T) {
	defer func(size int64) { pieceSize = size }(pieceSize)
	pieceSize = 100
	home, server := t.TempDir(), &cp{records: map[string][]byte{}, files: map[string][]byte{}}
	root, state := codexThread(t, home, server)
	for i := 0; i < 20; i++ {
		appendLine(t, rolloutPath(home), `{"cwd":"`+root+`"}`)
	}
	appendLine(t, rolloutPath(home), strings.Repeat("y", 950)) // longer than a piece
	appendLine(t, rolloutPath(home), "end")
	state.Pieces = true
	rounds := 0
	for more := true; more; rounds++ {
		u := must(Collect(state, root, []string{"th1"}))
		if u.Stored(state, server.store(t, u)) {
			t.Fatal("a piece did not continue the last")
		}
		more = u.More
		if u.Batch.Files[0].More != more {
			t.Fatalf("round %d says more %v, with more %v", rounds, u.Batch.Files[0].More, more)
		}
	}
	want := strings.ReplaceAll(string(must(os.ReadFile(rolloutPath(home)))), root, Placeholder)
	if got := string(server.files[protocol.AgentCodex+backend]); got != want || rounds < 3 {
		t.Fatalf("after %d rounds the control plane has %d of %d bytes", rounds, len(got), len(want))
	}
	if u := must(Collect(state, root, []string{"th1"})); !u.Empty() {
		t.Fatal("sent again")
	}
}

func TestPiecesOfAFileBecomeOne(t *testing.T) {
	piece := func(offset, size int64) wire.NativePiece {
		return wire.NativePiece{Conversation: "th1", Agent: protocol.AgentCodex, BackendID: backend, Offset: offset, Size: size}
	}
	for name, c := range map[string]struct {
		held   string
		pieces []wire.NativePiece
		bodies []string
		want   string
	}{
		"whole":     {pieces: []wire.NativePiece{piece(0, 2), piece(2, 2), piece(4, 1)}, bodies: []string{"ab", "cd", "e"}, want: "abcde"},
		"continued": {held: "ab", pieces: []wire.NativePiece{piece(2, 2), piece(4, 1)}, bodies: []string{"cd", "e"}, want: "abcde"},
		"gap":       {pieces: []wire.NativePiece{piece(0, 2), piece(3, 1)}, bodies: []string{"ab", "d"}},
	} {
		h := &Held{files: map[string][]byte{}}
		if c.held != "" {
			h.files[key("th1", protocol.AgentCodex, backend)] = []byte(c.held)
		}
		var bodies [][]byte
		for _, b := range c.bodies {
			bodies = append(bodies, []byte(b))
		}
		batch, whole, err := h.Complete(wire.NativeBatch{Files: c.pieces}, bodies)
		if c.want == "" {
			if err == nil {
				t.Errorf("%s: accepted", name)
			}
			continue
		}
		if err != nil || len(batch.Files) != 1 || string(whole[0]) != c.want || batch.Files[0].Offset != 0 || batch.Files[0].Size != int64(len(c.want)) {
			t.Errorf("%s: %+v %q %v", name, batch.Files, whole, err)
		}
	}
}
