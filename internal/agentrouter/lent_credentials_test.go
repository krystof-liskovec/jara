package agentrouter

import (
	"bufio"
	"encoding/json"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"krystof.liskovec/jara/internal/agentfake"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/wire"
)

// fakeLender stands in for the machine's socket: it lends what its fields
// hold and counts the refreshes asked for.
type fakeLender struct {
	mu        sync.Mutex
	codex     string
	claude    string
	refreshes int
}

func (f *fakeLender) serve(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "machine.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	t.Setenv(wire.CredentialSocketEnv, socket)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			var r struct {
				Credential wire.CredentialParams `json:"credential"`
			}
			line, _ := bufio.NewReader(conn).ReadBytes('\n')
			_ = json.Unmarshal(line, &r)
			f.mu.Lock()
			c := wire.Credential{Token: f.claude}
			if r.Credential.Provider == wire.ProviderCodex {
				if r.Credential.Refresh {
					f.refreshes++
					f.codex = "codex-access-2"
				}
				c = wire.Credential{AccessToken: f.codex, AccountID: "acct-1"}
			}
			f.mu.Unlock()
			_ = wire.WriteJSONLine(conn, map[string]any{"credential": c})
			conn.Close()
		}
	}()
}

func (f *fakeLender) set(claude string) {
	f.mu.Lock()
	f.claude = claude
	f.mu.Unlock()
}

func TestAgentsRunOnLoginsTheControlPlaneLends(t *testing.T) {
	agentfake.Setup(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-machine-own")
	lender := &fakeLender{codex: "codex-access-1", claude: "sk-ant-oat01-lent-1"}
	lender.serve(t)
	cwd := t.TempDir()
	h := startRouterHarness(t, protocol.AgentCodex)
	h.Response(h.Request("initialize", map[string]any{}))
	h.Send(map[string]any{"method": "initialized"})
	agentfake.WaitForLog(t, "codex-login", "chatgptAuthTokens|codex-access-1|acct-1")

	// Codex asks for a new token when the provider refuses its own; the
	// router asks the CP and the turn carries on.
	started := h.Response(h.Request("thread/start", map[string]any{"cwd": cwd}))
	thread := started["result"].(map[string]any)["thread"].(map[string]any)["id"].(string)
	h.Request("turn/start", map[string]any{"threadId": thread, "input": []any{map[string]any{"type": "text", "text": "go [expired]"}}})
	h.WaitFor(agentfake.IsMethod("turn/completed"))
	if got := agentfake.ReadLog(t, "codex-refreshed"); !slices.Equal(got, []string{"codex-access-2|false"}) {
		t.Fatalf("refresh: %q", got)
	}
	if lender.refreshes != 1 {
		t.Fatalf("refreshes asked for: %d", lender.refreshes)
	}

	// Claude Code reads the lent token from a pipe, never the machine's own.
	turn := func(text string) {
		h.Request("turn/start", map[string]any{"threadId": thread, "model": "claude/sonnet", "input": []any{map[string]any{"type": "text", "text": text}}})
		h.WaitFor(agentfake.IsMethod("turn/completed"))
	}
	turn("one")
	turn("two")
	if got := agentfake.ReadLog(t, "claude-login"); !slices.Equal(got, []string{"fd|sk-ant-oat01-lent-1"}) {
		t.Fatalf("claude login: %q", got)
	}
	// A token rotated on the CP reaches the running session at its next turn.
	lender.set("sk-ant-oat01-lent-2")
	turn("three")
	if got := agentfake.ReadLog(t, "claude-login"); len(got) != 2 || got[1] != "fd|sk-ant-oat01-lent-2" {
		t.Fatalf("after rotation: %q", got)
	}
	if got := agentfake.ReadLog(t, "claude-socket"); len(got) != 0 {
		t.Fatalf("the agent saw the lending socket: %q", got)
	}
}

func TestAgentsKeepTheirOwnLoginWhenNothingIsLent(t *testing.T) {
	agentfake.Setup(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-machine-own")
	t.Setenv(wire.CredentialSocketEnv, filepath.Join(t.TempDir(), "gone.sock"))
	h := startRouterHarness(t, protocol.AgentClaude)
	h.Response(h.Request("initialize", map[string]any{}))
	h.Send(map[string]any{"method": "initialized"})
	started := h.Response(h.Request("thread/start", map[string]any{"cwd": t.TempDir()}))
	thread := started["result"].(map[string]any)["thread"].(map[string]any)["id"].(string)
	h.Request("turn/start", map[string]any{"threadId": thread, "input": []any{map[string]any{"type": "text", "text": "hi"}}})
	_, seen := h.WaitFor(agentfake.IsMethod("turn/completed"))
	if !strings.Contains(agentfake.AgentMessages(seen), "claude: hi") {
		t.Fatalf("turn: %v", seen)
	}
	if got := agentfake.ReadLog(t, "claude-login"); !slices.Equal(got, []string{"env|sk-ant-oat01-machine-own"}) {
		t.Fatalf("own login: %q", got)
	}
	if got := agentfake.ReadLog(t, "codex-login"); len(got) != 0 {
		t.Fatalf("codex was signed in: %q", got)
	}
}
