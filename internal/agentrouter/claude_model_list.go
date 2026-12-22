package agentrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

// claudeModels remembers the models the installed Claude Code lists. An
// update of it, another login or a change of its configuration asks again:
// it learns the older versions an account has as its sessions run, and keeps
// them there.
var claudeModels struct {
	sync.Mutex
	of     string // the installation, login and configuration asked
	at     time.Time
	listed []protocol.ClaudeModel
}

const (
	claudeModelsTimeout = 8 * time.Second
	claudeModelsRetry   = time.Minute // after it did not answer
)

// listClaudeModels says which models there are and which version each alias
// such as opus stands for. It is empty when Claude Code does not say. It may
// take seconds the first time, so it runs off the event loop.
func listClaudeModels() []protocol.ClaudeModel {
	m := &claudeModels
	m.Lock()
	defer m.Unlock()
	of := claudeInstallation()
	if m.of != of || m.listed == nil && time.Since(m.at) > claudeModelsRetry {
		m.listed = askClaudeModels()
		m.of, m.at = claudeInstallation(), time.Now() // as asking left it
	}
	out := append([]protocol.ClaudeModel(nil), m.listed...)
	// Claude Code leaves an alias pinned to another model out of its list.
	for _, alias := range protocol.ClaudeAliases() {
		pinned := os.Getenv("ANTHROPIC_DEFAULT_" + strings.ToUpper(alias) + "_MODEL")
		if pinned == "" {
			continue
		}
		model := protocol.ClaudeModel{Value: alias, Model: pinned, Efforts: protocol.ClaudeEfforts}
		for _, other := range m.listed {
			if other.Model == pinned {
				model.Efforts = other.Efforts
			}
		}
		out = append(out, model)
	}
	return out
}

// claudeInstallation changes with what Claude Code's list depends on.
func claudeInstallation() string {
	path := protocol.ClaudeExecutable()
	if found, err := exec.LookPath(path); err == nil {
		path = found
	}
	stamp := func(file string) string {
		info, err := os.Stat(file) // follows the link to the current version
		if err != nil {
			return file
		}
		return fmt.Sprint(file, info.Size(), info.ModTime().UnixNano())
	}
	return strings.Join([]string{stamp(path), stamp(ClaudeConfigPath()), claudeCredentialStamp(), claudeLentStamp()}, "|")
}

// askClaudeModels starts Claude Code only to have it introduce itself: no
// turn, no hooks, no MCP servers and no saved session.
func askClaudeModels() []protocol.ClaudeModel {
	ctx, cancel := context.WithTimeout(context.Background(), claudeModelsTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, protocol.ClaudeExecutable(), "-p", "--input-format", "stream-json", "--output-format", "stream-json",
		"--verbose", "--no-session-persistence", "--strict-mcp-config", "--settings", `{"disableAllHooks":true}`)
	cmd.Dir = os.TempDir() // no project's settings
	cmd.Env = claudeEnv(agentEnv(os.Environ()))
	if _, started, lent := lendClaude(cmd, cmd.Env); lent {
		defer started()
	}
	cmd.Stdin = strings.NewReader(`{"type":"control_request","request_id":"jara-models","request":{"subtype":"initialize"}}` + "\n")
	cmd.WaitDelay = time.Second
	stdout, err := cmd.Output()
	if err != nil && len(stdout) == 0 {
		return nil
	}
	for _, line := range strings.Split(string(stdout), "\n") {
		var answer struct {
			Type     string `json:"type"`
			Response struct {
				Response struct {
					Models []protocol.ClaudeModel `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(line), &answer) != nil || answer.Type != "control_response" {
			continue
		}
		return answer.Response.Response.Models
	}
	return nil
}
