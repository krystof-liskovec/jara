package agentrouter

import (
	"encoding/json"
	"os"
	"strings"

	"krystof.liskovec/jara/internal/protocol"
)

// An agent without a login has nothing to offer: its models leave the
// pickers and new conversations start on the other agent. A signed-in
// agent is one that can run a turn now, from a lent login or this
// machine's own.

// claudeSignedIn reports whether Claude Code is installed and has a login:
// one the control plane lends, a token in the environment or stored by
// Jara, or Claude Code's own sign-in.
func claudeSignedIn() bool {
	if !protocol.ClaudeAvailable() {
		return false
	}
	if claudeLentStamp() != "" {
		return true
	}
	for _, name := range []string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX"} {
		if os.Getenv(name) != "" {
			return true
		}
	}
	if data, err := os.ReadFile(ClaudeTokenPath()); err == nil && ValidateClaudeToken(strings.TrimSpace(string(data))) == nil {
		return true
	}
	_, err := os.Stat(claudeCredentialsFile())
	return err == nil
}

// codexSignedIn reports whether Codex had a login at its last account read.
// Until one answers it is assumed to: Codex usually has one.
func (r *agentRouter) codexSignedIn() bool { return r.codexLent || !r.codexSignedOut }

// listModels asks Codex whether it is signed in, then for its models, so
// the list offers only agents with a login. Claude Code says first which
// versions its models are.
func (r *agentRouter) listModels(id, params json.RawMessage) error {
	if !claudeSignedIn() {
		return r.listModelsNow(id, params)
	}
	go func() {
		versions := claudeModelVersions()
		r.events <- routerEvent{source: "apply", apply: func() {
			r.claudeVersions = versions
			if err := r.listModelsNow(id, params); err != nil {
				r.fail(id, "could not ask Codex for its models: "+err.Error())
			}
		}}
	}()
	return nil
}

func (r *agentRouter) listModelsNow(id, params json.RawMessage) error {
	read, _ := json.Marshal(map[string]bool{"refreshToken": false})
	return r.callCodex(codexCall{method: "account/read", callback: func(result, failure json.RawMessage) {
		r.noteCodexAccount(result, failure)
		r.codexAccountRead = true
		if err := r.callCodex(codexCall{uiID: id, method: "model/list"}, params); err != nil {
			r.fail(id, "could not ask Codex for its models: "+err.Error())
		}
	}}, read)
}

// noteCodexAccount records an account/read answer. Codex signs in when it
// names an account or when its provider needs no OpenAI login; a Codex that
// cannot answer keeps the last state.
func (r *agentRouter) noteCodexAccount(result, failure json.RawMessage) {
	if failure != nil {
		return
	}
	var read struct {
		Account            json.RawMessage `json:"account"`
		RequiresOpenaiAuth *bool           `json:"requiresOpenaiAuth"`
	}
	if json.Unmarshal(result, &read) != nil {
		return
	}
	noAccount := len(read.Account) == 0 || string(read.Account) == "null"
	r.codexSignedOut = noAccount && (read.RequiresOpenaiAuth == nil || *read.RequiresOpenaiAuth)
}

// availableAgent is agent when it has a login, else the other agent when
// that one has, else agent all the same.
func (r *agentRouter) availableAgent(agent string) string {
	codex, claude := r.codexSignedIn(), claudeSignedIn()
	switch {
	case agent == protocol.AgentClaude && !claude && codex:
		return protocol.AgentCodex
	case agent == protocol.AgentCodex && !codex && claude:
		return protocol.AgentClaude
	}
	return agent
}
