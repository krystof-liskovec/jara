package agentrouter

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

// On a machine linked to a control plane, the CP holds the provider logins
// and lends a session what it needs over the machine's socket
// (wire.CredentialSocketEnv). Nothing lent is written to disk: Claude Code
// reads its token from a pipe, Codex gets its access token over its
// app-server protocol and asks again when the provider refuses it. Without
// the socket, or when the CP cannot lend, the agents use this host's own
// logins as before.

// lentCredentials reports whether this router runs on lent logins.
func lentCredentials() bool { return os.Getenv(wire.CredentialSocketEnv) != "" }

// leaseCredential asks the machine, and through it the CP, for a login.
func leaseCredential(provider string, refresh bool) (wire.Credential, error) {
	socket := os.Getenv(wire.CredentialSocketEnv)
	if socket == "" {
		return wire.Credential{}, errors.New("no control plane lends logins here")
	}
	conn, err := net.DialTimeout("unix", socket, 5*time.Second)
	if err != nil {
		return wire.Credential{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute)) // a refresh runs Codex on the CP
	request := map[string]any{"action": wire.MethodCredentialLease, "credential": wire.CredentialParams{Provider: provider, Refresh: refresh}}
	if err = wire.WriteJSONLine(conn, request); err != nil {
		return wire.Credential{}, err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return wire.Credential{}, err
	}
	var answer struct {
		Credential *wire.Credential `json:"credential"`
		Error      string           `json:"error"`
	}
	if err = json.Unmarshal(line, &answer); err != nil {
		return wire.Credential{}, err
	}
	if answer.Credential == nil {
		return wire.Credential{}, fmt.Errorf("the control plane lent no %s login: %s", provider, answer.Error)
	}
	return *answer.Credential, nil
}

// claudeLentStamp names the lent Claude token without revealing it, or ""
// when none is lent.
func claudeLentStamp() string {
	if !lentCredentials() {
		return ""
	}
	c, err := leaseCredential(wire.ProviderClaude, false)
	if err != nil || c.Token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(c.Token))
	return "lent:" + hex.EncodeToString(sum[:8])
}

// lendClaude gives cmd the CP's Claude Code token, replacing any in env:
// an OAuth token on an inherited pipe, an API key in the environment. It
// returns the stamp of what cmd got and a function to call once cmd has
// started; ok is false when nothing was lent and cmd keeps env.
func lendClaude(cmd *exec.Cmd, env []string) (stamp string, started func(), ok bool) {
	if !lentCredentials() {
		return "", nil, false
	}
	c, err := leaseCredential(wire.ProviderClaude, false)
	if err != nil || c.Token == "" {
		fmt.Fprintln(os.Stderr, "Claude Code uses this machine's own login:", err)
		return "", nil, false
	}
	kept := env[:0:0]
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR", wire.CredentialSocketEnv:
			continue
		}
		kept = append(kept, entry)
	}
	sum := sha256.Sum256([]byte(c.Token))
	stamp = "lent:" + hex.EncodeToString(sum[:8])
	if claudeEnvToken(c.Token) == "ANTHROPIC_API_KEY" {
		cmd.Env = append(kept, "ANTHROPIC_API_KEY="+c.Token)
		return stamp, func() {}, true
	}
	read, write, err := os.Pipe()
	if err != nil {
		return "", nil, false
	}
	_, err = write.WriteString(c.Token) // a token fits in the pipe's buffer
	write.Close()
	if err != nil {
		read.Close()
		return "", nil, false
	}
	fd := 3 + len(cmd.ExtraFiles)
	cmd.ExtraFiles = append(cmd.ExtraFiles, read)
	cmd.Env = append(kept, fmt.Sprintf("CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR=%d", fd))
	return stamp, func() { read.Close() }, true
}

// agentEnv is env without the lending socket: the agents' own commands
// have no business asking for logins.
func agentEnv(env []string) []string {
	kept := env[:0:0]
	for _, entry := range env {
		if !strings.HasPrefix(entry, wire.CredentialSocketEnv+"=") {
			kept = append(kept, entry)
		}
	}
	return kept
}

// codexRefreshMethod is Codex's request for a new access token when the
// provider refused the one it has.
const codexRefreshMethod = "account/chatgptAuthTokens/refresh"

// loginCodexLent signs Codex in on the CP's access token, once the
// interface has initialized it. Without one Codex keeps its own login.
func (r *agentRouter) loginCodexLent() error {
	if !lentCredentials() {
		return nil
	}
	c, err := leaseCredential(wire.ProviderCodex, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Codex uses this machine's own login:", err)
		return nil
	}
	r.codexLent = true
	params, _ := json.Marshal(map[string]any{"type": "chatgptAuthTokens", "accessToken": c.AccessToken, "chatgptAccountId": c.AccountID})
	return r.callCodex(codexCall{method: "account/login/start", callback: func(_ json.RawMessage, failure json.RawMessage) {
		if failure != nil {
			fmt.Fprintln(os.Stderr, "Codex refused the control plane's login:", string(failure))
		}
	}}, params)
}

// refreshCodexLent answers Codex's refresh request from the CP, off the
// event loop: a refresh may run Codex on the CP for a while.
func (r *agentRouter) refreshCodexLent(m rpcMessage) bool {
	if m.Method != codexRefreshMethod || len(m.ID) == 0 || !lentCredentials() {
		return false
	}
	go func() {
		reply := rpcMessage{ID: m.ID}
		c, err := leaseCredential(wire.ProviderCodex, true)
		if err != nil {
			reply.Error, _ = json.Marshal(map[string]any{"code": -32000, "message": err.Error()})
		} else {
			reply.Result, _ = json.Marshal(map[string]any{"accessToken": c.AccessToken, "chatgptAccountId": c.AccountID})
		}
		r.events <- routerEvent{source: "codex-credential", message: reply}
	}()
	return true
}

// currentCredentials is the stamp a new Claude Code process would start
// with: a changed one restarts the process, so a rotated token reaches it.
// A CP that cannot be asked now leaves the running process alone.
func (s *claudeSession) currentCredentials() string {
	if strings.HasPrefix(s.credentials, "lent:") {
		if stamp := claudeLentStamp(); stamp != "" {
			return stamp
		}
		return s.credentials
	}
	return claudeCredentialStamp()
}
