package jara

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func toolNames() (names []string) {
	for _, tool := range agentTools() {
		names = append(names, tool["name"].(string))
	}
	return names
}

// The agent lands in the middle of its own turn: its tool server asks the
// session, which tests, commits and pushes, and goes on.
func TestAnAgentLandsThroughItsSession(t *testing.T) {
	mine, theirs, origin := landTestClones(t)
	t.Setenv("JARA_DATA", t.TempDir())
	h := startDaemonHarness(t, daemonHarnessOptions{state: chatDaemonState{WorkspaceID: "w0123", Workspace: "project", CWD: mine.cwd, ActiveTurn: true}})
	t.Setenv(sessionSocketEnv, h.paths.socket)
	t.Setenv(workspaceEnv, "project")
	if server, ok := jaraMCPServer(); !ok || server.Env[sessionSocketEnv] != h.paths.socket {
		t.Fatalf("the agent's tool server is not told of the session: %+v", server.Env)
	}
	env := chatWorkflowEnv{paths: h.paths, cwd: mine.cwd}
	_ = setChatTestCommand(env.testFile(), "echo broken; exit 1")
	land := func(arguments string) (string, bool) {
		t.Helper()
		response := mcpExchange(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"land","arguments":`+arguments+`}}`)[0]
		return toolText(response), response["result"].(map[string]any)["isError"] == true
	}
	base := landTestGit(t, origin, "rev-parse", "main")
	writeTestFile(t, mine.cwd, "a.txt", "mine\n", time.Now())

	if text, failed := land(`{}`); !failed || !strings.Contains(text, "commit message") {
		t.Fatalf("no message: %s", text)
	}
	// Options only the user has are not taken for it.
	text, failed := land(`{"message":"m","noTest":true,"target":"other"}`)
	if !failed || !strings.Contains(text, "broken") || !strings.Contains(text, "nothing committed or pushed") || landTestGit(t, origin, "rev-parse", "main") != base {
		t.Fatalf("failing tests: %s", text)
	}

	_ = setChatTestCommand(env.testFile(), "true")
	landTestCommit(t, theirs, "a.txt", "theirs\n", "theirs")
	runTestGit(t, theirs.cwd, "push", "-q", "origin", "main")
	if text, failed = land(`{"message":"m"}`); !failed || !strings.Contains(text, "- a.txt") {
		t.Fatalf("conflict: %s", text)
	}
	writeTestFile(t, mine.cwd, "a.txt", "both\n", time.Now())
	if text, failed = land(`{"message":"feat: both"}`); failed || !strings.Contains(text, "Landed 1 commit(s) on main") {
		t.Fatalf("landed: %s", text)
	}
	if got := landTestGit(t, origin, "log", "--format=%s", "main"); got != "feat: both\ntheirs\nbase" {
		t.Fatalf("history:\n%s", got)
	}
	h.assertRunning()

	// The user turns it off, and it stays off.
	handler := chatWorkflowHandlers[chatLandAgentsMethod]
	for _, params := range []string{`{"set":"off"}`, `{}`} {
		result, err := handler.handle(env, json.RawMessage(params))
		if got, _ := json.Marshal(result); err != nil || string(got) != `{"on":false}` {
			t.Fatalf("%s: %s %v", params, got, err)
		}
	}
	writeTestFile(t, mine.cwd, "a.txt", "more\n", time.Now())
	if text, failed = land(`{"message":"m"}`); !failed || !strings.Contains(text, "turned landing by agents off") {
		t.Fatalf("turned off: %s", text)
	}
	if err := os.WriteFile(env.landFile(), []byte("{"), 0600); err != nil || env.agentsMayLand() {
		t.Fatal("a broken setting lets agents land")
	}
}

// A delegated task has no land tool and is refused when it asks anyway.
// While one edits this checkout, nobody lands from it.
func TestDelegatedTasksDoNotLand(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	t.Setenv("JARA_TASK_ID", "")
	if !slices.Contains(toolNames(), "land") {
		t.Fatal("the session's agent has no land tool")
	}
	t.Setenv("JARA_TASK_ID", "t-00000000000a")
	if slices.Contains(toolNames(), "land") {
		t.Fatal("a delegated task has the land tool")
	}
	if _, err := callAgentTool("land", json.RawMessage(`{"message":"m"}`)); err == nil || !strings.Contains(err.Error(), "delegated task cannot use land") {
		t.Fatalf("a delegated task landed: %v", err)
	}

	mine, _, _ := landTestClones(t)
	mine.workspace, mine.name = "w0123", "project"
	task := delegatedTask{ID: "t-00000000000b", Workspace: "project", Status: taskRunning, Permission: permissionEdit, CWD: mine.cwd, PID: os.Getpid()}
	_ = os.MkdirAll(filepath.Join(tasksRoot(), task.ID), 0700)
	if err := saveTask(task); err != nil {
		t.Fatal(err)
	}
	if _, err := landChat(mine, chatLandRequest{Message: "m"}); err == nil || !strings.Contains(err.Error(), task.ID) {
		t.Fatalf("landed beside a running task: %v", err)
	}
}

func TestOneLandingAtATime(t *testing.T) {
	mine, _, _ := landTestClones(t)
	unlock, err := chatLandLock(func(args ...string) (string, error) { return landTestGit(t, mine.cwd, args...), nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err = landChat(mine, chatLandRequest{}); err == nil || !strings.Contains(err.Error(), "running here already") {
		t.Fatalf("a second landing: %v", err)
	}
	unlock()
	if result := landTest(t, mine, chatLandRequest{}); !result.Nothing {
		t.Fatalf("after the first: %+v", result)
	}
}
