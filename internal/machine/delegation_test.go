package machine

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/agentfake"
	"krystof.liskovec/jara/internal/controlplane"
)

// giveKeeperLogin stores the ChatGPT login `jara-cp auth codex` would have
// made for the CP's token keeper (the fake Codex).
func giveKeeperLogin(t *testing.T, cpHome string) {
	t.Helper()
	t.Setenv("JARA_CODEX_BIN", must(os.Executable()))
	t.Setenv("JARA_FAKE_AGENT", "1")
	keeper := filepath.Join(cpHome, "codex-keeper")
	_ = os.MkdirAll(keeper, 0700)
	auth, _ := json.Marshal(map[string]any{"tokens": map[string]any{
		"access_token": agentfake.FakeJWT("keeper", time.Now().Add(240*time.Hour).Unix()), "account_id": "acct"}})
	if err := os.WriteFile(filepath.Join(keeper, "auth.json"), auth, 0600); err != nil {
		t.Fatal(err)
	}
}

// fakeLogEntries reads the fake agents' log entries of kind.
func fakeLogEntries(t *testing.T, path, kind string) []string {
	t.Helper()
	var texts []string
	for _, line := range strings.Split(strings.TrimSpace(readText(t, path)), "\n") {
		var entry map[string]string
		if json.Unmarshal([]byte(line), &entry) == nil && entry["kind"] == kind {
			texts = append(texts, entry["text"])
		}
	}
	return texts
}

var (
	tomlQuoted   = `"(?:[^"\\]|\\.)*"`
	jaraMCPCmdRE = regexp.MustCompile(`mcp_servers\.jara\.command=(` + tomlQuoted + `)`)
	jaraMCPEnvRE = regexp.MustCompile(`mcp_servers\.jara\.env=\{((?:` + tomlQuoted + `=` + tomlQuoted + `,?)*)\}`)
	tomlPairRE   = regexp.MustCompile(`(` + tomlQuoted + `)=(` + tomlQuoted + `)`)
)

// jaraMCPServerOf reads Jara's MCP server from a Codex command line, as
// Codex would start it.
func jaraMCPServerOf(t *testing.T, args string) (string, []string) {
	t.Helper()
	command, envTable := jaraMCPCmdRE.FindStringSubmatch(args), jaraMCPEnvRE.FindStringSubmatch(args)
	if command == nil || envTable == nil {
		t.Fatalf("the session gave Codex no Jara MCP server: %s", args)
	}
	var binary string
	_ = json.Unmarshal([]byte(command[1]), &binary)
	var env []string
	for _, pair := range tomlPairRE.FindAllStringSubmatch(envTable[1], -1) {
		var key, value string
		_ = json.Unmarshal([]byte(pair[1]), &key)
		_ = json.Unmarshal([]byte(pair[2]), &value)
		env = append(env, key+"="+value)
	}
	return binary, env
}

// mcpClient talks to Jara's MCP server as an agent does.
type mcpClient struct {
	t    *testing.T
	in   io.Writer
	out  *bufio.Reader
	next int
}

func (c *mcpClient) call(method string, params any) map[string]any {
	c.t.Helper()
	c.next++
	if err := json.NewEncoder(c.in).Encode(map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params}); err != nil {
		c.t.Fatal(err)
	}
	for {
		line, err := c.out.ReadBytes('\n')
		if err != nil {
			c.t.Fatalf("%s: %v", method, err)
		}
		var response map[string]any
		if json.Unmarshal(line, &response) == nil && response["id"] == float64(c.next) {
			return response
		}
	}
}

func (c *mcpClient) tool(name string, args map[string]any) string {
	c.t.Helper()
	result, _ := c.call("tools/call", map[string]any{"name": name, "arguments": args})["result"].(map[string]any)
	content, _ := result["content"].([]any)
	if len(content) == 0 {
		c.t.Fatalf("%s: no result", name)
	}
	text, _ := content[0].(map[string]any)["text"].(string)
	if result["isError"] == true {
		c.t.Fatalf("%s failed: %s", name, text)
	}
	return text
}

// A worker's session gives its agents Jara's MCP server; through it an
// agent delegates to Codex or Claude Code, which run on the logins the
// control plane lends, like the session itself.
func TestSessionsDelegateThroughJarasMCPServer(t *testing.T) {
	cpHome, _ := setup(t)
	giveKeeperLogin(t, cpHome)
	admin(t, cpHome, controlplane.AdminRequest{Command: "credential-set", Target: "claude", Role: "setup-token", Value: "sk-ant-oat-test"})
	w := startWorker(t, cpHome, "build-1", "JARA_CLAUDE_BIN="+must(os.Executable()))
	origin := originRepo(t)
	originDir := strings.TrimPrefix(origin, "file://")
	if out, err := exec.Command("git", "-C", originDir, "config", "receive.denyCurrentBranch", "ignore").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: origin})
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "hello"}); a.Reply != "codex: hello" {
		t.Fatalf("reply = %q", a.Reply)
	}
	agentLog := filepath.Join(w.home, "fake.log")
	starts := fakeLogEntries(t, agentLog, "codex-start")
	binary, env := jaraMCPServerOf(t, starts[len(starts)-1])
	if !strings.Contains(strings.Join(env, " "), "JARA_WORKSPACE=demo") || !strings.Contains(starts[len(starts)-1], "mcp_servers.jara.tool_timeout_sec=3600") {
		t.Fatalf("Jara's MCP server: %s %v", binary, env)
	}
	root := strings.Split(fakeLogEntries(t, agentLog, "codex-thread-start")[0], "|")[0]

	server := exec.Command(binary, "_mcp")
	server.Env, server.Dir = env, root // only what Codex gives it
	in, out := must(server.StdinPipe()), must(server.StdoutPipe())
	server.Stderr = os.Stderr
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); _ = server.Wait() })
	c := &mcpClient{t: t, in: in, out: bufio.NewReader(out)}
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "t", "version": "1"}})

	text := c.tool("delegate_task", map[string]any{"agent": "codex", "prompt": "count the files", "isolation": "shared", "wait_seconds": 120})
	if !strings.Contains(text, "Codex · succeeded · run 1") || !strings.Contains(text, "codex: count the files") {
		t.Fatalf("delegated to Codex:\n%s", text)
	}
	id := strings.Fields(text)[0]
	if starts := fakeLogEntries(t, agentLog, "codex-thread-start"); !strings.HasSuffix(starts[len(starts)-1], root+"|workspace-write|never") {
		t.Fatalf("the delegated run's sandbox (root %s): %q", root, starts)
	}
	if logins := fakeLogEntries(t, agentLog, "codex-login"); len(logins) < 2 || !strings.HasPrefix(logins[len(logins)-1], "chatgptAuthTokens|") {
		t.Fatalf("the delegated Codex did not run on the lent login: %v", logins)
	}
	// The delegated agent's own Jara server knows the task it runs in, so a
	// task it delegates nests under it.
	starts = fakeLogEntries(t, agentLog, "codex-start")
	if _, nested := jaraMCPServerOf(t, starts[len(starts)-1]); !strings.Contains(strings.Join(nested, " "), "JARA_TASK_ID="+id) {
		t.Fatalf("the delegated agent's server: %v", nested)
	}

	text = c.tool("continue_task", map[string]any{"task_id": id, "prompt": "and the folders", "wait_seconds": 120})
	if !strings.Contains(text, "succeeded · run 2") || !strings.Contains(text, "codex: and the folders") {
		t.Fatalf("continued:\n%s", text)
	}

	text = c.tool("delegate_task", map[string]any{"agent": "claude", "prompt": "review it", "permission": "read-only", "wait_seconds": 120})
	if !strings.Contains(text, "Claude Code · succeeded") || !strings.Contains(text, "claude: review it") || !strings.Contains(text, "· branch jara/t-") {
		t.Fatalf("delegated to Claude Code:\n%s", text)
	}
	if list := c.tool("list_tasks", map[string]any{}); strings.Count(list, "\n") != 1 {
		t.Fatalf("tasks:\n%s", list)
	}

	// A cancelled task stops its run, and the run ends its agents with it.
	text = c.tool("delegate_task", map[string]any{"agent": "codex", "prompt": "think [slow]", "isolation": "shared", "wait_seconds": 0})
	slow := strings.Fields(text)[0]
	if !strings.Contains(text, "· running ·") {
		t.Fatalf("a slow task:\n%s", text)
	}
	var task struct {
		PID int `json:"pid"`
	}
	if err := json.Unmarshal([]byte(readText(t, filepath.Join(w.data, "tasks", slow, "task.json"))), &task); err != nil || task.PID == 0 {
		t.Fatalf("the slow task's process: %v", err)
	}
	if text = c.tool("cancel_task", map[string]any{"task_id": slow}); !strings.Contains(text, "Cancelled") {
		t.Fatal(text)
	}
	if text = c.tool("task_status", map[string]any{"task_id": slow, "wait_seconds": 0}); !strings.Contains(text, "· cancelled ·") {
		t.Fatalf("after cancelling:\n%s", text)
	}
	for deadline := time.Now().Add(30 * time.Second); processAlive(task.PID); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the cancelled run kept running")
		}
	}

	// The agent lands its work through the session that started it.
	for key, value := range map[string]string{"user.name": "t", "user.email": "t@example.com"} {
		if out, err := exec.Command("git", "-C", root, "config", key, value).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "landed.txt"), []byte("work\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if text = c.tool("land", map[string]any{"message": "feat: landed by the agent"}); !strings.Contains(text, "on main") {
		t.Fatalf("landed:\n%s", text)
	}
	if out, err := exec.Command("git", "-C", originDir, "log", "-1", "--format=%s", "main").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "feat: landed by the agent" {
		t.Fatalf("origin's main: %v %s", err, out)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
}

// processAlive reports whether pid runs; a zombie has ended.
func processAlive(pid int) bool {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	end := strings.LastIndexByte(string(stat), ')')
	return end < 0 || !strings.HasPrefix(strings.TrimSpace(string(stat[end+1:])), "Z")
}
