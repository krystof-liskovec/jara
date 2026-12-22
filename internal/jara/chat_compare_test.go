package jara

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/cpstore"
)

// fakeCompareBackend plays the control plane and the worktrees' sessions.
type fakeCompareBackend struct {
	mu      sync.Mutex
	admin   []string
	turns   []string // workspace|model|prompt
	active  map[string]bool
	created int
}

func (f *fakeCompareBackend) Admin(r controlplane.AdminRequest) (controlplane.AdminAnswer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.admin = append(f.admin, r.Command+" "+r.Target)
	if r.Command != "workspace-branch" {
		return controlplane.AdminAnswer{}, nil
	}
	f.created++
	name := fmt.Sprintf("%s-%d", r.Target, f.created+1)
	return controlplane.AdminAnswer{Workspaces: []controlplane.WorkspaceStatus{{Workspace: cpstore.Workspace{Name: name}}}}, nil
}

func (f *fakeCompareBackend) Window(workspace string, open bool) (net.Conn, error) {
	server, client := net.Pipe()
	f.mu.Lock()
	active := f.active[workspace]
	f.mu.Unlock()
	go f.serve(server, workspace, active)
	return client, nil
}

func (f *fakeCompareBackend) serve(conn net.Conn, workspace string, active bool) {
	defer conn.Close()
	out := json.NewEncoder(conn)
	_ = out.Encode(map[string]any{"method": "jara/ready", "params": map[string]any{"cwd": "/w/" + workspace, "workspace": workspace,
		"initialized": true, "active_turn": active}})
	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &m) != nil || len(m.ID) == 0 {
			continue
		}
		_ = out.Encode(map[string]any{"method": "item/completed", "params": map[string]any{}}) // not for this window
		var result any = map[string]any{}
		switch m.Method {
		case chatCompareBaseMethod:
			result = map[string]string{"tree": "base-" + workspace}
		case "jara/defaultModel/get":
			result = map[string]string{"agent": "codex", "codex": "gpt-x", "claude": "claude/opus"}
		case "thread/start":
			result = map[string]any{"thread": map[string]string{"id": "thread-" + workspace}}
		case "turn/start":
			input := m.Params["input"].([]any)[0].(map[string]any)
			f.mu.Lock()
			f.turns = append(f.turns, fmt.Sprint(workspace, "|", m.Params["model"], "|", input["text"]))
			f.mu.Unlock()
		case chatComparePatchMethod:
			if m.Params["base"] != "base-"+workspace {
				result = nil
				_ = out.Encode(map[string]any{"id": m.ID, "error": map[string]any{"message": "wrong base"}})
				continue
			}
			result = map[string]any{"patch": "diff --git a/x b/x\n+from " + workspace + "\n", "stat": map[string]int{"files": 1, "added": 2, "deleted": 1}}
		}
		_ = out.Encode(map[string]any{"id": m.ID, "result": result})
	}
}

func drainChatBackground(t *testing.T, u *chatUI) {
	t.Helper()
	(<-u.background)()
}

func TestChatCompareCreatesBothWorktreesFollowsThemAndKeepsOne(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("JARA_DATA", t.TempDir())
	var out, wire bytes.Buffer
	u := newChatCommandTestUI(&out, &wire)
	u.workspaceLabel = "demo"
	saved := chatCompareBackendFor
	t.Cleanup(func() { chatCompareBackendFor = saved })
	chatCompareBackendFor = func() chatCompareBackend { return nil }
	if err := u.runChatCompareCommand("fix it"); err != nil || !strings.Contains(out.String(), "needs a window opened through the control plane") {
		t.Fatalf("without a control plane: %v %q", err, out.String())
	}
	f := &fakeCompareBackend{active: map[string]bool{}}
	chatCompareBackendFor = func() chatCompareBackend { return f }

	out.Reset()
	if err := u.runChatCompareCommand("fix the bug"); err != nil {
		t.Fatal(err)
	}
	drainChatBackground(t, u)
	for _, want := range []string{"A · Codex (gpt-x) · demo-2 — working on the prompt", "B · Claude Code (opus) · demo-3 — working on the prompt"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("create lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Join(f.admin, ",") != "workspace-branch demo,workspace-branch demo" {
		t.Fatalf("admin %q", f.admin)
	}
	turns := strings.Join(f.turns, ",")
	if !strings.Contains(turns, "demo-2|gpt-x|fix the bug") || !strings.Contains(turns, "demo-3|claude/opus|fix the bug") {
		t.Fatalf("turns %q", f.turns)
	}
	if run, ok := loadChatCompareRun("demo"); !ok || run.Sides[0].Base != "base-demo-2" || run.Sides[1].Thread != "thread-demo-3" {
		t.Fatalf("recorded run %+v", run)
	}
	out.Reset()
	if err := u.runChatCompareCommand("another"); err != nil || !strings.Contains(out.String(), "A comparison of demo is open") {
		t.Fatalf("a second run: %v %q", err, out.String())
	}

	f.active["demo-2"] = true
	out.Reset()
	if err := u.runChatCompareCommand("status"); err != nil {
		t.Fatal(err)
	}
	drainChatBackground(t, u)
	for _, want := range []string{"fix the bug", "A · Codex (gpt-x) · demo-2 — working · 1 file +2 −1", "B · Claude Code (opus) · demo-3 — done · 1 file"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("status lacks %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := u.runChatCompareCommand("pick b"); err != nil || !strings.Contains(out.String(), "stops and deletes A (demo-2)") || strings.Contains(wire.String(), chatCompareApplyMethod) {
		t.Fatalf("pick asks first: %v %q", err, out.String())
	}
	if err := u.runChatCompareCommand("pick B yes"); err != nil {
		t.Fatal(err)
	}
	drainChatBackground(t, u)
	if !strings.Contains(wire.String(), `"method":"jara/compare/apply"`) || !strings.Contains(wire.String(), "from demo-3") {
		t.Fatalf("apply request %s", wire.String())
	}
	var id string
	for key, pending := range u.pending {
		if pending.method == chatCompareApplyMethod {
			id = key
		}
	}
	out.Reset()
	if !u.acceptChatExtraResponse(appMessage{ID: json.RawMessage(id), Result: json.RawMessage(`{"how":"applied"}`)}, u.pending[id]) {
		t.Fatal("the apply reply was not handled")
	}
	drainChatBackground(t, u)
	for _, want := range []string{"Brought B · Claude Code (opus) · demo-3's changes here, uncommitted: 1 file +2 −1", "Deleted demo-2 (A, Codex's worktree)"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("pick lacks %q:\n%s", want, out.String())
		}
	}
	if admin := strings.Join(f.admin, ","); !strings.HasSuffix(admin, "stop demo-2,workspace-delete demo-2") {
		t.Fatalf("admin %q", admin)
	}
	if _, ok := loadChatCompareRun("demo"); ok || u.compare.busy {
		t.Fatal("the run stayed open after the pick")
	}
}

// The session records where a worktree started, gives its changes since as
// a patch, and applies a patch to its own checkout.
func TestChatCompareCarriesAWorktreesChangesAsAPatch(t *testing.T) {
	git := func(dir string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(out)
	}
	worktree := t.TempDir()
	git(worktree, "init", "-q")
	write := func(dir, name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(worktree, "a.txt", "one\n")
	git(worktree, "add", ".")
	git(worktree, "commit", "-qm", "first")
	original := filepath.Join(t.TempDir(), "original")
	git(filepath.Dir(original), "clone", "-q", worktree, original)

	base, err := handleChatCompare(chatCompareBaseMethod, nil, worktree)
	if err != nil {
		t.Fatal(err)
	}
	tree := base.(map[string]string)["tree"]
	write(worktree, "a.txt", "one\ntwo\n")
	git(worktree, "commit", "-qam", "agent commit") // committed work counts too
	write(worktree, "b.txt", "new\n")
	params, _ := json.Marshal(map[string]any{"base": tree})
	got, err := handleChatCompare(chatComparePatchMethod, params, worktree)
	if err != nil {
		t.Fatal(err)
	}
	changes := got.(chatComparePatch)
	if changes.Stat.Files != 2 || changes.Stat.Added != 2 || !strings.Contains(changes.Patch, "+two") {
		t.Fatalf("changes %+v", changes)
	}
	params, _ = json.Marshal(map[string]any{"patch": changes.Patch})
	if _, err = handleChatCompare(chatCompareApplyMethod, params, original); err != nil {
		t.Fatal(err)
	}
	if text, _ := os.ReadFile(filepath.Join(original, "a.txt")); string(text) != "one\ntwo\n" {
		t.Fatalf("a.txt = %q", text)
	}
	if status := git(original, "status", "--porcelain"); !strings.Contains(status, " M a.txt") || !strings.Contains(status, "?? b.txt") {
		t.Fatalf("the changes are not uncommitted: %q", status)
	}
	if _, err = handleChatCompare(chatCompareApplyMethod, params, original); err == nil {
		t.Fatal("a patch applied twice")
	}

	// Where this checkout changed the same lines, the conflicts are named.
	write(original, "a.txt", "one\nmine\n")
	if err = os.Remove(filepath.Join(original, "b.txt")); err != nil {
		t.Fatal(err)
	}
	git(original, "commit", "-qam", "mine")
	got, err = handleChatCompare(chatCompareApplyMethod, params, original)
	if err != nil {
		t.Fatal(err)
	}
	if applied := got.(chatComparePatch); len(applied.Conflicts) != 1 || applied.Conflicts[0] != "a.txt" {
		t.Fatalf("conflicts %+v", applied)
	}
	if text, _ := os.ReadFile(filepath.Join(original, "a.txt")); !strings.Contains(string(text), "<<<<<<<") {
		t.Fatalf("a.txt = %q", text)
	}
}
