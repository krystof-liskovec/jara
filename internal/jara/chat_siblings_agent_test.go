package jara

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/wire"
)

// The session's agent sees what changed in the other clone and here, and
// merges it in the middle of its own turn.
func TestAnAgentBringsASiblingsChanges(t *testing.T) {
	mine, theirs, _ := landTestClones(t)
	t.Setenv("JARA_DATA", t.TempDir())
	t.Setenv("JARA_TASK_ID", "")
	h := startDaemonHarness(t, daemonHarnessOptions{state: chatDaemonState{WorkspaceID: "w0123", Workspace: "app", CWD: mine.cwd, ActiveTurn: true}})
	t.Setenv(sessionSocketEnv, h.paths.socket)
	base := landTestGit(t, mine.cwd, "rev-parse", "HEAD")
	landTestCommit(t, theirs, "a.txt", "theirs\n", "theirs")
	landTestCommit(t, theirs, "new.txt", "new\n", "new")
	patch := landTestGit(t, theirs.cwd, "diff-tree", "-r", "-p", "--binary", base, "HEAD") + "\n"
	writeTestFile(t, mine.cwd, "a.txt", "mine\n", time.Now())

	pc := controlplane.Sibling{ID: "w2", Name: "app-pc", Machine: "pc", Branch: "main", Ahead: 2}
	at, refuse := time.Now().Add(-3*time.Hour).Unix(), error(nil)
	saved := askSiblings
	t.Cleanup(func() { askSiblings = saved })
	askSiblings = func(method string, p wire.SiblingsParams, result any) error {
		if p.Workspace != "w0123" {
			t.Errorf("asked for %q", p.Workspace)
		}
		var answer any = []controlplane.SiblingFiles{
			{Sibling: pc, Base: base, Files: []string{"a.txt", "new.txt"}, At: at, Working: true},
			{Sibling: controlplane.Sibling{Name: "app-old"}, Problem: "app and app-old share no commit"},
		}
		if method == wire.MethodSiblingChanges {
			if p.Name != "pc" {
				t.Errorf("asked for the changes of %q", p.Name)
			}
			answer = controlplane.SiblingChanges{Sibling: pc, Base: base, Patch: []byte(patch), At: at}
		}
		data, _ := json.Marshal(answer)
		_ = json.Unmarshal(data, result)
		return refuse
	}
	call := func(name, arguments string) (string, bool) {
		t.Helper()
		response := mcpExchange(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":`+arguments+`}}`)[0]
		return toolText(response), response["result"].(map[string]any)["isError"] == true
	}

	text, failed := call("workspace_status", `{}`)
	for _, want := range []string{"This workspace is app.", "app-pc · pc · main · 2 commits ahead", "3 hours ago; an agent is working there",
		"both share: a.txt, new.txt\n", "may conflict: a.txt\n", "share no commit"} {
		if failed || !strings.Contains(text, want) {
			t.Fatalf("no %q in:\n%s", want, text)
		}
	}
	if text, failed = call("bring", `{}`); !failed || !strings.Contains(text, "workspace_status") {
		t.Fatalf("no name: %s", text)
	}
	if text, failed = call("bring", `{"from":"pc"}`); failed || !strings.Contains(text, "- a.txt\n") || strings.Contains(text, "- new.txt") {
		t.Fatalf("brought: %s", text)
	}
	if data, _ := os.ReadFile(filepath.Join(mine.cwd, "new.txt")); string(data) != "new\n" {
		t.Fatalf("new.txt: %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(mine.cwd, "a.txt")); !strings.Contains(string(data), "<<<<<<<") || landTestGit(t, mine.cwd, "rev-parse", "HEAD") != base {
		t.Fatalf("a.txt: %q", data)
	}

	refuse = errors.New("not linked")
	if text, failed = call("bring", `{"from":"pc"}`); !failed || !strings.Contains(text, "not linked") {
		t.Fatalf("offline: %s", text)
	}
	t.Setenv("JARA_TASK_ID", "t-00000000000a")
	if text, failed = call("workspace_status", `{}`); !failed || !strings.Contains(text, "delegated task cannot use") {
		t.Fatalf("a delegated task: %s", text)
	}
	h.assertRunning()
}

func TestBringWaitsForALanding(t *testing.T) {
	mine, _, _ := landTestClones(t)
	unlock, err := chatLandLock(func(args ...string) (string, error) { return landTestGit(t, mine.cwd, args...), nil })
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err = bringChanges(mine, chatBringRequest{Base: "HEAD", Patch: []byte("x")}); err == nil || !strings.Contains(err.Error(), "running here already") {
		t.Fatalf("merged during a landing: %v", err)
	}
}

func TestLongSiblingFileListsAreCut(t *testing.T) {
	files := make([]string, siblingFilesShown+3)
	for i := range files {
		files[i] = "f"
	}
	if got := siblingFileList(files); !strings.HasSuffix(got, "f and 3 more") || strings.Count(got, ",") != siblingFilesShown-1 {
		t.Fatal(got)
	}
}
