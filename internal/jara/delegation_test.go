package jara

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

func mcpExchange(t *testing.T, requests ...string) []map[string]any {
	t.Helper()
	var out strings.Builder
	if err := serveMCP(strings.NewReader(strings.Join(requests, "\n")+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	var responses []map[string]any
	scanner := bufio.NewScanner(strings.NewReader(out.String()))
	for scanner.Scan() {
		var response map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &response); err != nil {
			t.Fatalf("invalid response %q", scanner.Text())
		}
		responses = append(responses, response)
	}
	return responses
}

func TestMCPHandshakeAndTools(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	responses := mcpExchange(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_tasks","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"delegate_task","arguments":{"agent":"gemini","prompt":"x"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"nope"}`,
	)
	if len(responses) != 5 {
		t.Fatalf("expected 5 responses (notification unanswered), got %d", len(responses))
	}
	byID := map[float64]map[string]any{}
	for _, r := range responses {
		byID[r["id"].(float64)] = r
	}
	if byID[1]["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatalf("protocol not negotiated: %v", byID[1])
	}
	var names []string
	for _, tool := range byID[2]["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	for _, want := range []string{"delegate_task", "task_status", "continue_task", "list_tasks", "merge_task", "cancel_task"} {
		if !slices.Contains(names, want) {
			t.Fatalf("missing tool %s in %v", want, names)
		}
	}
	if !strings.Contains(toolText(byID[3]), "No delegated tasks") {
		t.Fatalf("list_tasks: %v", byID[3])
	}
	if byID[4]["result"].(map[string]any)["isError"] != true {
		t.Fatalf("bad agent should be a tool error: %v", byID[4])
	}
	if byID[5]["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("unknown method: %v", byID[5])
	}
}

func toolText(response map[string]any) string {
	content := response["result"].(map[string]any)["content"].([]any)
	return content[0].(map[string]any)["text"].(string)
}

func gitFixture(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "T"}} {
		if _, err := gitIn(repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := gitIn(repo, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitIn(repo, "commit", "-qm", "init"); err != nil {
		t.Fatal(err)
	}
	return repo
}

func TestTaskWorktreeMerge(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	repo := gitFixture(t)
	task := delegatedTask{ID: "t-00000000000a", Agent: protocol.AgentClaude, Title: "add b", OriginCWD: repo, Status: taskSucceeded}
	if err := prepareTaskWorktree(&task); err != nil {
		t.Fatal(err)
	}
	if task.CWD != task.Worktree || task.Branch != "jara/t-00000000000a" {
		t.Fatalf("worktree task: %+v", task)
	}
	if err := os.WriteFile(filepath.Join(task.Worktree, "b.txt"), []byte("two\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, "b.txt")); err == nil {
		t.Fatal("worktree changes leaked into the caller checkout")
	}
	report, err := mergeTask(task, true)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(repo, "b.txt")); string(data) != "two\n" {
		t.Fatalf("merge did not bring changes: %s", report)
	}
	if _, err := os.Stat(task.Worktree); !os.IsNotExist(err) {
		t.Fatal("cleanup should remove the worktree")
	}
	task.Status = taskRunning
	if _, err = mergeTask(task, false); err == nil {
		t.Fatal("running tasks cannot be merged")
	}
}

func TestTaskStateAndLimits(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	if _, err := taskDir("../escape"); err == nil {
		t.Fatal("task IDs must be validated")
	}
	task := delegatedTask{ID: "t-00000000000b", Agent: protocol.AgentCodex, Status: taskSucceeded, Runs: 1, Title: "x"}
	_ = os.MkdirAll(filepath.Join(tasksRoot(), task.ID), 0700)
	if err := saveTask(task); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(taskFile(task, "log", 1), []byte(strings.Repeat("x", 100)+"END"), 0600)
	if got := taskResult(task, 10); !strings.HasSuffix(got, "xxxxxxxEND") || !strings.Contains(got, "omitted") {
		t.Fatalf("result tail %q", got)
	}
	if _, err := continueDelegatedTask(task.ID, "more"); err == nil || !strings.Contains(err.Error(), "no agent conversation") {
		t.Fatalf("continue without session: %v", err)
	}
	t.Setenv("JARA_MAX_DELEGATED_TASKS", "0")
	if _, err := startDelegatedTask(delegateArguments{Agent: "codex", Prompt: "hi", CWD: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("task cap not enforced: %v", err)
	}
	if got := envLimit("JARA_MAX_DELEGATED_TASKS", 4, 50); got != 0 {
		t.Fatalf("env limit %d", got)
	}
	t.Setenv(workspaceEnv, "demo")
	other := delegatedTask{ID: "t-00000000000c", Agent: protocol.AgentCodex, Status: taskSucceeded, Runs: 1, Title: "y", Workspace: "other"}
	_ = os.MkdirAll(filepath.Join(tasksRoot(), other.ID), 0700)
	if err := saveTask(other); err != nil {
		t.Fatal(err)
	}
	if tasks, _ := listTasks("other"); len(tasks) != 1 || tasks[0].ID != other.ID {
		t.Fatalf("tasks of one workspace: %+v", tasks)
	}
	// A running task whose process is gone failed.
	gone := delegatedTask{ID: "t-00000000000d", Agent: protocol.AgentCodex, Status: taskRunning, Runs: 1, Title: "z", PID: 1 << 30}
	_ = os.MkdirAll(filepath.Join(tasksRoot(), gone.ID), 0700)
	if err := saveTask(gone); err != nil {
		t.Fatal(err)
	}
	if got := reconcileTask(gone); got.Status != taskFailed {
		t.Fatalf("a task without its process: %+v", got)
	}
}

func TestDelegatedRunsAnswerApprovalsFromTheirLevel(t *testing.T) {
	const files, commands = "item/fileChange/requestApproval", "item/commandExecution/requestApproval"
	for _, c := range []struct{ permission, method, want string }{
		{permissionReadOnly, files, "decline"}, {permissionReadOnly, commands, "decline"},
		{permissionEdit, files, "accept"}, {permissionEdit, commands, "decline"},
		{permissionFull, files, "accept"}, {permissionFull, commands, "accept"},
	} {
		if got := approvalDecision(c.permission, c.method); got != c.want {
			t.Errorf("%s %s = %s", c.permission, c.method, got)
		}
	}
	if delegatedSandbox(permissionReadOnly) != "read-only" || delegatedSandbox(permissionEdit) != "workspace-write" || delegatedSandbox(permissionFull) != "danger-full-access" {
		t.Fatal("sandboxes")
	}
}

func TestEverySessionGetsJarasMCPServer(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	t.Setenv(workspaceEnv, "demo")
	t.Setenv("JARA_JOIN_CODE", "jara2.secret") // not passed on
	args, err := mcpLaunchArgs(protocol.AgentCodex)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{`mcp_servers.jara.args=["_mcp"]`, `"JARA_WORKSPACE"="demo"`, "mcp_servers.jara.tool_timeout_sec=3600"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in %s", want, joined)
		}
	}
	if strings.Contains(joined, "JARA_JOIN_CODE") {
		t.Fatalf("an unrelated variable was passed on: %s", joined)
	}
	if args, _ = mcpLaunchArgs(protocol.AgentClaude); len(args) != 1 {
		t.Fatalf("claude args %v", args)
	}
	data, _ := os.ReadFile(mcpClaudeConfigPath())
	if !strings.Contains(string(data), `"_mcp"`) {
		t.Fatalf("claude config %s", data)
	}
	t.Setenv("JARA_DELEGATION", "off")
	if args, _ = mcpLaunchArgs(protocol.AgentCodex); len(args) != 0 {
		t.Fatalf("delegation off: %v", args)
	}
}

func TestAnEndingSessionStopsItsWorkspacesTasks(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	// A run looks like Jara: a task's PID that doesn't is taken as reused.
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep unavailable")
	}
	run := filepath.Join(t.TempDir(), "jara-task")
	if err = os.Symlink(sleep, run); err != nil {
		t.Fatal(err)
	}
	sleeper := exec.Command(run, "60")
	sleeper.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = sleeper.Wait(); close(ended) }()
	t.Cleanup(func() { _ = sleeper.Process.Kill() })
	for _, task := range []delegatedTask{
		{ID: "t-0000000000e1", Agent: protocol.AgentCodex, Status: taskRunning, Runs: 1, Title: "mine", Workspace: "demo", PID: sleeper.Process.Pid},
		{ID: "t-0000000000e2", Agent: protocol.AgentCodex, Status: taskRunning, Runs: 1, Title: "theirs", Workspace: "other", PID: os.Getpid()},
	} {
		_ = os.MkdirAll(filepath.Join(tasksRoot(), task.ID), 0700)
		if err := saveTask(task); err != nil {
			t.Fatal(err)
		}
	}
	stopWorkspaceTasks("demo")
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the workspace's task kept running")
	}
	if task, _ := loadTask("t-0000000000e1"); task.Status != taskCancelled {
		t.Fatalf("the workspace's task: %+v", task)
	}
	if task, _ := loadTask("t-0000000000e2"); task.Status != taskRunning {
		t.Fatalf("another workspace's task: %+v", task)
	}
}
