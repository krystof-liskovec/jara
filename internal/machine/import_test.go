package machine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/wire"
)

// writeRollout writes a Codex session file as Codex 0.17x does.
func writeRollout(t *testing.T, id, cwd string, lines ...map[string]any) {
	t.Helper()
	path := filepath.Join(os.Getenv("CODEX_HOME"), "sessions", "2026", "11", "02", "rollout-2026-11-02T10-00-00-"+id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	all := append([]map[string]any{{"timestamp": "2026-11-02T10:00:00.000Z", "type": "session_meta", "payload": map[string]any{"id": id, "cwd": cwd}}}, lines...)
	var text strings.Builder
	for _, line := range all {
		data, _ := json.Marshal(line)
		text.Write(append(data, '\n'))
	}
	if err := os.WriteFile(path, []byte(text.String()), 0600); err != nil {
		t.Fatal(err)
	}
}

func message(at, kind, phase, text string) map[string]any {
	item := map[string]any{"type": kind, "content": []any{map[string]any{"type": "text", "text": text}}}
	if phase != "" {
		item["phase"] = phase
	}
	return map[string]any{"timestamp": at, "type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}}
}

func TestAddingAFolderBringsItsJara1Conversations(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	cpHome, dir := setup(t)
	linkClient(t, cpHome, dir, "laptop")
	checkout := filepath.Join(t.TempDir(), "app")
	gitIn(t, filepath.Dir(checkout), "clone", "-q", originRepo(t), checkout)

	// A conversation Jara 1 recorded (it ran on Claude Code)...
	recorded := &agentrouter.Thread{ID: "0f1e2d3c-0000-4000-8000-000000000001", CWD: filepath.Join(checkout, "sub"), Created: 1761000000,
		Segments: []agentrouter.ThreadSegment{{Agent: protocol.AgentClaude, BackendID: "0f1e2d3c-0000-4000-8000-000000000001"}},
		Turns:    []agentrouter.TranscriptTurn{{User: "plan the release", Reply: "here is the plan", At: 1761000100}}}
	if err := agentrouter.StoreThread(recorded); err != nil {
		t.Fatal(err)
	}
	// ...a Codex session it never recorded, and one in another folder.
	codexID := "019a0000-0000-7000-8000-00000000c0de"
	writeRollout(t, codexID, checkout,
		message("2026-11-02T10:01:00.000Z", "UserMessage", "", "fix the login bug"),
		message("2026-11-02T10:02:00.000Z", "AgentMessage", "commentary", "looking at auth.go"),
		message("2026-11-02T10:03:00.000Z", "AgentMessage", "final_answer", "fixed: the token check was inverted"),
		message("2026-11-02T10:04:00.000Z", "AgentMessage", "commentary", "anything else?"))
	writeRollout(t, "019a0000-0000-7000-8000-0000000000ff", t.TempDir(),
		message("2026-11-02T11:00:00.000Z", "UserMessage", "", "elsewhere"))

	added, err := Add(dir, AddOptions{Path: checkout})
	if err != nil {
		t.Fatal(err)
	}
	if added.Imported != 2 {
		t.Fatalf("imported %d conversations", added.Imported)
	}
	var conversations []string
	waitFor(t, "the control plane has both conversations", func() bool {
		a := admin(t, cpHome, controlplane.AdminRequest{Command: "conversations", Target: added.Name})
		conversations = conversations[:0]
		for _, c := range a.Conversations {
			conversations = append(conversations, c.ID)
		}
		return len(conversations) == 2
	})
	a := admin(t, cpHome, controlplane.AdminRequest{Command: "events", Target: codexID})
	var text []string
	for _, e := range a.Events {
		text = append(text, e.Kind+":"+string(e.Data))
		if e.At != time.Date(2026, 11, 2, 10, 1, 0, 0, time.UTC).Unix() {
			t.Fatalf("event %s lost its time: %d", e.Kind, e.At)
		}
	}
	joined := strings.Join(text, "\n")
	if !strings.Contains(joined, "fix the login bug") || !strings.Contains(joined, "the token check was inverted") || strings.Contains(joined, "anything else") {
		t.Fatalf("the Codex conversation's events:\n%s", joined)
	}
	// The conversations' records and native files reached the CP.
	var state struct {
		Records map[string]any `json:"records"`
		Files   map[string]any `json:"files"`
	}
	data, _ := os.ReadFile(filepath.Join(dir, "native", added.Workspace+".json"))
	_ = json.Unmarshal(data, &state)
	if len(state.Records) != 2 || len(state.Files) != 1 {
		t.Fatalf("native upload state: %s", data)
	}
}

func TestImportBringsJara1SettingsAndFolders(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	cpHome, dir := setup(t)
	linkClient(t, cpHome, dir, "laptop")
	checkout := filepath.Join(t.TempDir(), "service")
	gitIn(t, filepath.Dir(checkout), "clone", "-q", originRepo(t), checkout)
	admin(t, cpHome, controlplane.AdminRequest{Command: "mcp-set", Name: "search", MCP: &wire.MCPServer{Command: "cp-search"}})

	saved := Jara1
	t.Cleanup(func() { Jara1 = saved })
	Jara1.Settings = func() (wire.SessionConfig, []string, error) {
		return wire.SessionConfig{MCPServers: map[string]wire.MCPServer{"docs": {Command: "docs-server"}, "search": {Command: "v1-search"}},
			GitName: "Krystof", GitEmail: "k@example.test"}, []string{"laptop-only"}, nil
	}
	Jara1.Folders = func() []string { return []string{filepath.Join(checkout, "nested")} }
	_ = os.MkdirAll(filepath.Join(checkout, "nested"), 0755)

	if err := importCommand(dir, []string{"--dry-run"}); err != nil {
		t.Fatal(err)
	}
	if n := len(admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces); n != 0 {
		t.Fatalf("a dry run added %d workspaces", n)
	}
	if err := importCommand(dir, nil); err != nil {
		t.Fatal(err)
	}
	ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces
	if len(ws) != 1 || ws[0].Name != "service" {
		t.Fatalf("workspaces after import: %+v", ws)
	}
	servers := map[string]string{}
	for _, e := range admin(t, cpHome, controlplane.AdminRequest{Command: "mcp-list"}).MCP {
		servers[e.Name] = e.Kind
	}
	if len(servers) != 2 || servers["docs"] == "" {
		t.Fatalf("mcp servers: %v", servers)
	}
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "config-get", Key: "git-name"}); a.Value != "Krystof" {
		t.Fatalf("git name: %q", a.Value)
	}
	// Importing again changes nothing and fails nothing.
	if err := importCommand(dir, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces); n != 1 {
		t.Fatalf("a second import made %d workspaces", n)
	}
}
