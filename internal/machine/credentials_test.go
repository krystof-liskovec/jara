package machine

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/agentfake"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/wire"
)

// askForLogin asks a machine's socket for a login, as a session would.
func askForLogin(t *testing.T, w *worker, provider string) (wire.Credential, string) {
	t.Helper()
	conn, err := net.Dial("unix", socketPath(w.dir))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = wire.WriteJSONLine(conn, map[string]any{"action": wire.MethodCredentialLease, "credential": wire.CredentialParams{Provider: provider}})
	line, _ := bufio.NewReader(conn).ReadBytes('\n')
	var answer struct {
		Credential wire.Credential `json:"credential"`
		Error      string          `json:"error"`
	}
	_ = json.Unmarshal(line, &answer)
	return answer.Credential, answer.Error
}

func TestWorkersRunCodexOnTheControlPlanesLogin(t *testing.T) {
	cpHome, _ := setup(t)
	// The CP's token keeper is the fake Codex too; its login is a ChatGPT
	// login that `jara-cp auth codex` would have made.
	self := must(os.Executable())
	t.Setenv("JARA_CODEX_BIN", self)
	t.Setenv("JARA_FAKE_AGENT", "1")
	cpLog := filepath.Join(t.TempDir(), "keeper.log")
	t.Setenv("JARA_FAKE_LOG", cpLog)
	keeper := filepath.Join(cpHome, "codex-keeper")
	first := agentfake.FakeJWT("keeper-1", time.Now().Add(240*time.Hour).Unix())
	_ = os.MkdirAll(keeper, 0700)
	auth, _ := json.Marshal(map[string]any{"tokens": map[string]any{"access_token": first, "account_id": "acct-keeper"}})
	if err := os.WriteFile(filepath.Join(keeper, "auth.json"), auth, 0600); err != nil {
		t.Fatal(err)
	}

	w := startWorker(t, cpHome, "build-1")
	if _, failure := askForLogin(t, w, wire.ProviderCodex); !strings.Contains(failure, "runs no session") {
		t.Fatalf("a worker without a session was lent a login: %q", failure)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "hello"}); a.Reply != "codex: hello" {
		t.Fatalf("reply = %q", a.Reply)
	}
	agentLog := filepath.Join(w.home, "fake.log")
	if log := readText(t, agentLog); !strings.Contains(log, "chatgptAuthTokens|"+first+"|acct-keeper") {
		t.Fatalf("codex was not signed in on the keeper's token:\n%s", log)
	}

	// The provider refuses the token: Codex asks, the worker asks the CP,
	// the keeper refreshes, and the turn finishes on the new token.
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "again [expired]"}); a.Reply != "codex: again [expired]" {
		t.Fatalf("reply after refresh = %q", a.Reply)
	}
	refreshed := readText(t, cpLog)
	if !strings.Contains(refreshed, "codex-keeper-refresh") {
		t.Fatalf("the keeper did not refresh:\n%s", refreshed)
	}
	var second string
	for _, line := range strings.Split(strings.TrimSpace(refreshed), "\n") {
		var entry map[string]string
		if json.Unmarshal([]byte(line), &entry) == nil && entry["kind"] == "codex-keeper-refresh" {
			second = entry["text"]
		}
	}
	if log := readText(t, agentLog); second == "" || !strings.Contains(log, second+"|false") {
		t.Fatalf("codex did not get the refreshed token %q:\n%s", second, log)
	}

	// Nothing lent was written to the worker's disk.
	for _, root := range []string{w.dir, w.data, w.home} {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || path == agentLog {
				return nil
			}
			if data, _ := os.ReadFile(path); strings.Contains(string(data), first) || second != "" && strings.Contains(string(data), second) {
				t.Errorf("a lent token is on the worker's disk: %s", path)
			}
			return nil
		})
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})

	// Revoking it names the login it may still hold.
	a := admin(t, cpHome, controlplane.AdminRequest{Command: "revoke", Target: "build-1"})
	if len(a.Lent) != 1 || a.Lent[0].Provider != wire.ProviderCodex {
		t.Fatalf("lent logins on revoke: %+v", a.Lent)
	}
}

func TestSessionsGetTheControlPlanesMCPServersAndGitIdentity(t *testing.T) {
	cpHome, _ := setup(t)
	one := startWorker(t, cpHome, "build-1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	admin(t, cpHome, controlplane.AdminRequest{Command: "config-set", Key: "git-name", Value: "Jara Bot"})
	admin(t, cpHome, controlplane.AdminRequest{Command: "config-set", Key: "git-email", Value: "bot@example.test"})
	admin(t, cpHome, controlplane.AdminRequest{Command: "mcp-set", Name: "docs", MCP: &wire.MCPServer{Command: "docs-server", Env: map[string]string{"TOKEN": "s3cret"}}})
	// The workspace's own server of the same name replaces the global one.
	admin(t, cpHome, controlplane.AdminRequest{Command: "mcp-set", Name: "tracker", MCP: &wire.MCPServer{URL: "https://global.example/mcp"}})
	admin(t, cpHome, controlplane.AdminRequest{Command: "mcp-set", Name: "tracker", Target: "demo", MCP: &wire.MCPServer{URL: "https://demo.example/mcp"}})

	codexStarts := func(w *worker) string {
		var starts []string
		for _, line := range strings.Split(readText(t, filepath.Join(w.home, "fake.log")), "\n") {
			var entry map[string]string
			if json.Unmarshal([]byte(line), &entry) == nil && entry["kind"] == "codex-start" {
				starts = append(starts, entry["text"])
			}
		}
		if len(starts) == 0 {
			t.Fatalf("%s started no Codex", w.name)
		}
		return starts[len(starts)-1]
	}
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "hello"}); a.Reply != "codex: hello" {
		t.Fatalf("reply = %q", a.Reply)
	}
	start := codexStarts(one)
	for _, want := range []string{`mcp_servers.docs.command="docs-server"`, `s3cret`, `demo.example`, "git=Jara Bot <bot@example.test>"} {
		if !strings.Contains(start, want) {
			t.Fatalf("codex started without %s: %s", want, start)
		}
	}
	if strings.Contains(start, "global.example") {
		t.Fatalf("the workspace's tracker did not replace the global one: %s", start)
	}

	// A server added on the CP is there in the next session, on any worker.
	admin(t, cpHome, controlplane.AdminRequest{Command: "mcp-set", Name: "search", MCP: &wire.MCPServer{Command: "search-server"}})
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
	two := startWorker(t, cpHome, "build-2")
	one.kill()
	waitFor(t, "build-1 is offline", func() bool { return !linked(t, cpHome, "build-1") })
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "again"}); a.Reply != "codex: again" {
		t.Fatalf("reply on build-2 = %q", a.Reply)
	}
	if start = codexStarts(two); !strings.Contains(start, `mcp_servers.search.command="search-server"`) || !strings.Contains(start, "docs-server") {
		t.Fatalf("build-2's session lacks the servers: %s", start)
	}
	list := admin(t, cpHome, controlplane.AdminRequest{Command: "mcp-list"}).MCP
	if len(list) != 4 || list[3].Scope != "demo" || list[3].Name != "tracker" {
		t.Fatalf("mcp list: %+v", list)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
}

func TestSessionsGitBorrowsHostTokensFromTheControlPlane(t *testing.T) {
	cpHome, _ := setup(t)
	w := startWorker(t, cpHome, "build-1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "credential-set", Target: wire.GitCredentialName("git.example.test"),
		Role: "https-token", Name: "jara-bot", Value: "glpat-lent"})
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "hello"}); a.Reply != "codex: hello" {
		t.Fatalf("reply = %q", a.Reply)
	}
	// The agent inherited a credential helper from the worker; run Git's
	// own credential lookup through it, as git push would.
	var helper string
	for _, line := range strings.Split(readText(t, filepath.Join(w.home, "fake.log")), "\n") {
		var entry map[string]string
		if json.Unmarshal([]byte(line), &entry) == nil && entry["kind"] == "codex-git-config" {
			helper, _ = strings.CutPrefix(entry["text"], "credential.helper=")
		}
	}
	if !strings.Contains(helper, "_git-credential") {
		t.Fatalf("the session has no credential helper: %q", helper)
	}
	fill := func(host string) string {
		cmd := exec.Command("git", "credential", "fill")
		cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "XDG_CONFIG_HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1",
			"GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=",
			"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0="+helper)
		cmd.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\n\n")
		out, _ := cmd.Output()
		return string(out)
	}
	if got := fill("git.example.test"); !strings.Contains(got, "username=jara-bot\n") || !strings.Contains(got, "password=glpat-lent\n") {
		t.Fatalf("git credential fill: %q", got)
	}
	if got := fill("other.example.test"); strings.Contains(got, "password=") {
		t.Fatalf("a host without a token got one: %q", got)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
	// Without a lease, the worker is lent nothing.
	if got := fill("git.example.test"); strings.Contains(got, "glpat-lent") {
		t.Fatalf("a worker without a session borrowed a token: %q", got)
	}
}
