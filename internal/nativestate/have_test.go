package nativestate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/wire"
)

const rolloutRel = "sessions/2026/12/16/rollout-2026-12-16T00-00-00-" + backend + ".jsonl"

// get answers a Get as the control plane does: of what the machine has,
// only what it lacks (have nil: an older CP, everything whole).
func (c *cp) get(have *wire.NativeHave) (wire.NativeBatch, [][]byte) {
	var batch wire.NativeBatch
	var bodies [][]byte
	hash := func(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
	for id, record := range c.records {
		if have != nil && have.Records[id] == hash(record) {
			batch.Records = append(batch.Records, wire.NativeRecord{Conversation: id, Kept: true})
			bodies = append(bodies, nil)
			continue
		}
		batch.Records = append(batch.Records, wire.NativeRecord{Conversation: id, Size: int64(len(record))})
		bodies = append(bodies, record)
	}
	data := c.files[protocol.AgentCodex+backend]
	piece := wire.NativePiece{Conversation: "th1", Agent: protocol.AgentCodex, BackendID: backend, RelPath: rolloutRel}
	if have != nil {
		for _, held := range have.Files {
			if held.Length <= int64(len(data)) && hash(data[:held.Length]) == held.SHA256 {
				piece.Offset, data = held.Length, data[held.Length:]
			}
		}
	}
	piece.Size = int64(len(data))
	batch.Files = append(batch.Files, piece)
	return batch, append(bodies, data)
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(line + "\n")
	f.Close()
}

func TestAMachineGetsOnlyWhatItLacksOfItsConversations(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	rootA, rootB := filepath.Join(a, "demo"), filepath.Join(b, "demo")
	server := &cp{records: map[string][]byte{}, files: map[string][]byte{}}
	upload := func(home, root string, state *State) {
		machine(t, home)
		u, err := Collect(state, root, []string{"th1"})
		if err != nil {
			t.Fatal(err)
		}
		u.Stored(state, server.store(t, u))
	}
	// A runs the conversation first, then B continues it.
	machine(t, a)
	if err := agentrouter.StoreThread(&agentrouter.Thread{ID: "th1", CWD: rootA,
		Segments: []agentrouter.ThreadSegment{{Agent: protocol.AgentCodex, BackendID: backend}}}); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Dir(rolloutPath(a)), 0700)
	_ = os.WriteFile(rolloutPath(a), []byte(`{"cwd":"`+rootA+`"}`+"\n"), 0600)
	stateA := Load(filepath.Join(a, "state.json"))
	upload(a, rootA, stateA)
	machine(t, b)
	stateB := Load(filepath.Join(b, "state.json"))
	batch, bodies := server.get(nil)
	if err := Install(stateB, rootB, batch, bodies); err != nil {
		t.Fatal(err)
	}
	appendLine(t, rolloutPath(b), `{"on":"b"}`)
	upload(b, rootB, stateB)

	// Back on A: the record and the start of the rollout A has stay.
	machine(t, a)
	held := Holding(stateA, rootA)
	if len(held.Have.Records) != 1 || len(held.Have.Files) != 1 {
		t.Fatalf("held: %+v", held.Have)
	}
	batch, bodies = server.get(&held.Have)
	if batch.Files[0].Offset == 0 || string(bodies[1]) != `{"on":"b"}`+"\n" {
		t.Fatalf("A got more than it lacks: %+v %q", batch, bodies)
	}
	batch, bodies, err := held.Complete(batch, bodies)
	if err != nil {
		t.Fatal(err)
	}
	if err = Install(stateA, rootA, batch, bodies); err != nil {
		t.Fatal(err)
	}
	want := `{"cwd":"` + rootA + `"}` + "\n" + `{"on":"b"}` + "\n"
	if got := string(must(os.ReadFile(rolloutPath(a)))); got != want {
		t.Fatalf("A's rollout: %q, want %q", got, want)
	}

	// A file that differs from the CP's copy comes whole; an older CP that
	// ignores what A has sends everything whole, which stays as it is.
	_ = os.WriteFile(rolloutPath(a), []byte(`{"cwd":"elsewhere"}`+"\n"+`{"on":"a"}`+"\n"), 0600)
	held = Holding(stateA, rootA)
	batch, _ = server.get(&held.Have)
	if batch.Files[0].Offset != 0 {
		t.Fatalf("a changed file continued: %+v", batch.Files[0])
	}
	old, oldBodies := server.get(nil)
	completed, completedBodies, err := held.Complete(old, oldBodies)
	if err != nil || completed.Records[0].Size != old.Records[0].Size || !bytes.Equal(completedBodies[1], oldBodies[1]) {
		t.Fatalf("an older CP's batch changed: %v", err)
	}
	if _, _, err = (&Held{}).Complete(wire.NativeBatch{Records: []wire.NativeRecord{{Conversation: "th1", Kept: true}}}, [][]byte{nil}); err == nil {
		t.Fatal("a kept record this machine lacks was accepted")
	}
}

func TestRolloutsAreLookedUpWhereTheyWereLast(t *testing.T) {
	home := t.TempDir()
	machine(t, home)
	_ = os.MkdirAll(filepath.Dir(rolloutPath(home)), 0700)
	_ = os.WriteFile(rolloutPath(home), []byte("{}\n"), 0600)
	s := Load(filepath.Join(home, "state.json"))
	if rel, ok := s.rollout(backend); !ok || rel != rolloutRel || !s.Changed() {
		t.Fatalf("first lookup: %q %v", rel, ok)
	}
	// Known: no walk, even when another copy would be found first.
	moved := filepath.Join(home, "codex", "archived_sessions", "rollout-x-"+backend+".jsonl")
	_ = os.MkdirAll(filepath.Dir(moved), 0700)
	_ = os.WriteFile(moved, []byte("{}\n"), 0600)
	s.walked = nil
	if rel, _ := s.rollout(backend); rel != rolloutRel || s.walked != nil {
		t.Fatalf("a known rollout was looked for again: %q", rel)
	}
	// Gone from there: found by a new walk.
	_ = os.Remove(rolloutPath(home))
	if rel, ok := s.rollout(backend); !ok || rel != "archived_sessions/rollout-x-"+backend+".jsonl" {
		t.Fatalf("after Codex archived it: %q %v", rel, ok)
	}
}
