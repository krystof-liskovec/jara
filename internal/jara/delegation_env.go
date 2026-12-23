package jara

import (
	"os"
	"slices"
	"strings"
)

// workspaceEnv names, in a session and what it starts, the workspace the
// session runs: delegated tasks belong to it.
const workspaceEnv = "JARA_WORKSPACE"

// sessionSocketEnv is where the session that started an agent listens.
const sessionSocketEnv = "JARA_SESSION_SOCKET"

// jaraMCPName is the name every session's agents know Jara's server by; an
// MCP server the control plane defines under it takes its place.
const jaraMCPName = "jara"

// delegationEnvNames are the variables Jara's MCP server needs: where the
// machine keeps its data and lends logins, the session's workspace, Git
// identity and credential helper, the agents' homes and binaries, and the
// task that started the agent. Codex starts MCP servers with only a few of
// its own variables, so these are passed explicitly.
var delegationEnvNames = []string{
	"HOME", "PATH", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "JARA_DATA", "JARA_CREDENTIAL_SOCKET", workspaceEnv, sessionSocketEnv, cpSessionEnv,
	"JARA_TASK_ID", "JARA_DELEGATION_DEPTH", "JARA_MAX_DELEGATED_TASKS", "JARA_MAX_DELEGATION_DEPTH",
	"JARA_CODEX_BIN", "JARA_CLAUDE_BIN", "JARA_CODEX_ARGS", "JARA_CLAUDE_ARGS", "JARA_FAKE_AGENT", "JARA_FAKE_LOG",
}

func delegationEnvKept(key string) bool {
	return slices.Contains(delegationEnvNames, key) || strings.HasPrefix(key, "GIT_CONFIG_") ||
		strings.HasPrefix(key, "GIT_AUTHOR_") || strings.HasPrefix(key, "GIT_COMMITTER_")
}

// jaraMCPServer is Jara's own server, given to every session's agents
// unless JARA_DELEGATION=off.
func jaraMCPServer() (mcpServer, bool) {
	if os.Getenv("JARA_DELEGATION") == "off" {
		return mcpServer{}, false
	}
	self, err := os.Executable()
	if err != nil {
		return mcpServer{}, false
	}
	env := map[string]string{}
	for _, entry := range os.Environ() {
		if key, value, ok := strings.Cut(entry, "="); ok && delegationEnvKept(key) {
			env[key] = value
		}
	}
	return mcpServer{Command: self, Args: []string{"_mcp"}, Env: env}, true
}

// delegationParent finds the task whose run started this agent, if any, and
// the depth a task it delegates gets.
func delegationParent() (string, int) {
	id := os.Getenv("JARA_TASK_ID")
	if id == "" {
		return "", 1
	}
	parent, err := loadTask(id)
	if err != nil {
		return "", 1
	}
	return parent.ID, parent.Depth + 1
}
