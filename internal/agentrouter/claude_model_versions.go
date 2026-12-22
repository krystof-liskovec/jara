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

// claudeVersions remembers which concrete model each Claude alias stands
// for, as the installed Claude Code says. An update of it asks again.
var claudeVersions struct {
	sync.Mutex
	of     string // the installation asked
	at     time.Time
	models map[string]string
}

const (
	claudeVersionsTimeout = 8 * time.Second
	claudeVersionsRetry   = time.Minute // after it did not answer
)

// claudeModelVersions maps aliases such as opus to models such as
// claude-opus-5-6. It is empty when Claude Code does not say. It may take
// seconds the first time, so it runs off the event loop.
func claudeModelVersions() map[string]string {
	v := &claudeVersions
	v.Lock()
	defer v.Unlock()
	of := claudeInstallation()
	if v.of != of || v.models == nil && time.Since(v.at) > claudeVersionsRetry {
		v.models = askClaudeModels()
		v.of, v.at = of, time.Now()
	}
	out := map[string]string{}
	for alias, model := range v.models {
		out[alias] = model
	}
	// Claude Code leaves an alias pinned to another model out of its list.
	for _, alias := range protocol.ClaudeAliases() {
		if model := os.Getenv("ANTHROPIC_DEFAULT_" + strings.ToUpper(alias) + "_MODEL"); model != "" {
			out[alias] = model
		}
	}
	return out
}

// claudeInstallation changes when Claude Code is updated.
func claudeInstallation() string {
	path := protocol.ClaudeExecutable()
	if found, err := exec.LookPath(path); err == nil {
		path = found
	}
	info, err := os.Stat(path) // follows the link to the current version
	if err != nil {
		return path
	}
	return fmt.Sprint(path, info.Size(), info.ModTime().UnixNano())
}

// askClaudeModels starts Claude Code only to have it introduce itself: no
// turn, no hooks, no MCP servers and no saved session.
func askClaudeModels() map[string]string {
	ctx, cancel := context.WithTimeout(context.Background(), claudeVersionsTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, protocol.ClaudeExecutable(), "-p", "--input-format", "stream-json", "--output-format", "stream-json",
		"--verbose", "--no-session-persistence", "--strict-mcp-config", "--settings", `{"disableAllHooks":true}`)
	cmd.Dir = os.TempDir() // no project's settings
	cmd.Env = claudeEnv(agentEnv(os.Environ()))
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
					Models []struct {
						Value    string `json:"value"`
						Resolved string `json:"resolvedModel"`
					} `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(line), &answer) != nil || answer.Type != "control_response" {
			continue
		}
		models := map[string]string{}
		for _, model := range answer.Response.Response.Models {
			if model.Resolved != "" {
				models[model.Value] = model.Resolved
			}
		}
		if len(models) > 0 {
			return models
		}
	}
	return nil
}
