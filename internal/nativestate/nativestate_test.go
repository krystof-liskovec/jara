package nativestate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/wire"
)

const backend = "0000abcd-0000-4000-8000-000000000001"

// machine points Jara and Codex at one machine's directories.
func machine(t *testing.T, home string) {
	t.Setenv("JARA_DATA", filepath.Join(home, "data"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
}

func rolloutPath(home string) string {
	return filepath.Join(home, "codex", "sessions", "2026", "12", "16", "rollout-2026-12-16T00-00-00-"+backend+".jsonl")
}

// cp is a stand-in for the control plane's stored copies.
type cp struct {
	records map[string][]byte
	files   map[string][]byte
}

// store applies an upload as the control plane does.
func (c *cp) store(t *testing.T, u *Upload) wire.NativeAnswer {
	t.Helper()
	var answer wire.NativeAnswer
	for i, r := range u.Batch.Records {
		c.records[r.Conversation] = u.Bodies[i]
	}
	for i, piece := range u.Batch.Files {
		body := u.Bodies[len(u.Batch.Records)+i]
		have := c.files[piece.Agent+piece.BackendID]
		start := max(0, len(have)-tailSize)
		if piece.Offset != 0 && (piece.Offset != int64(len(have)) || !bytes.Equal(have[start:], piece.Tail)) {
			answer.Files = append(answer.Files, wire.NativeStored{Length: int64(len(have)), Repair: true})
			continue
		}
		c.files[piece.Agent+piece.BackendID] = append(append([]byte(nil), have[:piece.Offset]...), body...)
		answer.Files = append(answer.Files, wire.NativeStored{Length: int64(len(c.files[piece.Agent+piece.BackendID]))})
	}
	return answer
}

func TestAConversationMovesToAnotherPath(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	rootA, rootB := filepath.Join(a, "work", "demo"), filepath.Join(b, "elsewhere", "demo")
	machine(t, a)
	if err := agentrouter.StoreThread(&agentrouter.Thread{ID: "th1", CWD: rootA,
		Segments: []agentrouter.ThreadSegment{{Agent: protocol.AgentCodex, BackendID: backend}}}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(rolloutPath(a)), 0700); err != nil {
		t.Fatal(err)
	}
	first := `{"cwd":"` + rootA + `"}` + "\n" + `{"file":"` + rootA + `/main.go"}` + "\n"
	if err := os.WriteFile(rolloutPath(a), []byte(first+`{"partial`), 0600); err != nil {
		t.Fatal(err)
	}

	server := &cp{records: map[string][]byte{}, files: map[string][]byte{}}
	state := Load(filepath.Join(a, "state.json"))
	u, err := Collect(state, rootA, []string{"th1", "unknown"})
	if err != nil || len(u.Batch.Records) != 1 || len(u.Batch.Files) != 1 || u.Batch.Files[0].Offset != 0 {
		t.Fatalf("first upload: %+v %v", u.Batch, err)
	}
	if body := string(u.Bodies[1]); strings.Contains(body, rootA) || !strings.Contains(body, Placeholder+"/main.go") || strings.Contains(body, "partial") {
		t.Fatalf("canonical body: %q", body)
	}
	if u.Stored(state, server.store(t, u)) {
		t.Fatal("a repair on the first upload")
	}
	if u, _ = Collect(state, rootA, []string{"th1"}); !u.Empty() {
		t.Fatalf("nothing new, yet: %+v", u.Batch)
	}

	// The partial line is finished, and another one follows.
	f, _ := os.OpenFile(rolloutPath(a), os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(`":1}` + "\n" + `{"turn":2}` + "\n")
	f.Close()
	u, _ = Collect(state, rootA, []string{"th1"})
	if len(u.Batch.Records) != 0 || len(u.Batch.Files) != 1 || u.Batch.Files[0].Offset == 0 || string(u.Bodies[0]) != `{"partial":1}`+"\n"+`{"turn":2}`+"\n" {
		t.Fatalf("delta: %+v %q", u.Batch, u.Bodies)
	}
	u.Stored(state, server.store(t, u))

	// The control plane's copy changed under this machine: it sends whole.
	server.files[protocol.AgentCodex+backend] = []byte("{}\n")
	_ = os.WriteFile(rolloutPath(a), append(must(os.ReadFile(rolloutPath(a))), `{"turn":3}`+"\n"...), 0600)
	u, _ = Collect(state, rootA, []string{"th1"})
	if !u.Stored(state, server.store(t, u)) {
		t.Fatal("a delta onto a changed copy was not refused")
	}
	u, _ = Collect(state, rootA, []string{"th1"})
	if len(u.Batch.Files) != 1 || u.Batch.Files[0].Offset != 0 {
		t.Fatalf("after a repair: %+v", u.Batch)
	}
	u.Stored(state, server.store(t, u))

	// Machine B installs it at its own path.
	machine(t, b)
	batch := wire.NativeBatch{Records: []wire.NativeRecord{{Conversation: "th1", Size: int64(len(server.records["th1"]))}},
		Files: []wire.NativePiece{{Conversation: "th1", Agent: protocol.AgentCodex, BackendID: backend,
			RelPath: "sessions/2026/12/16/rollout-2026-12-16T00-00-00-" + backend + ".jsonl", Size: int64(len(server.files[protocol.AgentCodex+backend]))}}}
	stateB := Load(filepath.Join(b, "state.json"))
	if err = Install(stateB, rootB, batch, [][]byte{server.records["th1"], server.files[protocol.AgentCodex+backend]}); err != nil {
		t.Fatal(err)
	}
	installed := string(must(os.ReadFile(rolloutPath(b))))
	if !strings.Contains(installed, rootB+"/main.go") || strings.Contains(installed, Placeholder) || !strings.HasSuffix(installed, `{"turn":3}`+"\n") {
		t.Fatalf("installed rollout: %q", installed)
	}
	thread := agentrouter.LoadThread("th1")
	if thread == nil || thread.CWD != rootB || thread.Rebrief {
		t.Fatalf("installed record: %+v", thread)
	}
	if u, _ = Collect(stateB, rootB, []string{"th1"}); len(u.Batch.Files) != 0 {
		t.Fatalf("B sends back what it installed: %+v", u.Batch)
	}

	// Without its native file, the conversation continues from a briefing.
	if err = Install(Load(""), rootB, wire.NativeBatch{Records: batch.Records}, [][]byte{server.records["th1"]}); err != nil {
		t.Fatal(err)
	}
	if thread = agentrouter.LoadThread("th1"); !thread.Rebrief {
		t.Fatal("a conversation without its session is not rebriefed")
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
