package jara

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"krystof.liskovec/jara/internal/protocol"
)

func validateCodexArgs(args []string) error {
	if len(args) > 128 {
		return fmt.Errorf("at most 128 additional Codex arguments are allowed")
	}
	size := 0
	for _, arg := range args {
		size += len(arg)
		if strings.ContainsRune(arg, 0) {
			return fmt.Errorf("Codex arguments cannot contain NUL bytes")
		}
	}
	if size > 65536 {
		return fmt.Errorf("additional Codex arguments exceed 64 KiB")
	}
	return nil
}

func parseAgentArgs(runtime string, raw []byte) ([]string, error) {
	var args []string
	if len(raw) > 65536 || json.Unmarshal(raw, &args) != nil || args == nil {
		return nil, fmt.Errorf("%s must be a JSON array of strings, for example [\"--model\",\"%s\"]", agentArgsEnv(runtime), exampleModel(runtime))
	}
	return args, validateCodexArgs(args)
}

func exampleModel(runtime string) string {
	if runtime == protocol.AgentClaude {
		return "opus"
	}
	return "gpt-6.1-sol"
}

// agentArgsEnv names the variable holding a machine's default arguments for
// runtime, a JSON array a worker's container can set.
func agentArgsEnv(runtime string) string {
	if runtime == protocol.AgentClaude {
		return "JARA_CLAUDE_ARGS"
	}
	return "JARA_CODEX_ARGS"
}

func configuredCodexArgs(extra []string) ([]string, error) {
	return configuredAgentArgs(protocol.AgentCodex, extra)
}

// configuredAgentArgs returns the arguments an agent starts with: Jara's MCP
// servers, then the saved arguments. Later Codex overrides win, so saved
// arguments can still change a server.
func configuredAgentArgs(runtime string, extra []string) ([]string, error) {
	args, err := savedAgentArgs(runtime, extra)
	if err != nil {
		return nil, err
	}
	servers, err := mcpLaunchArgs(runtime)
	if err != nil {
		return nil, fmt.Errorf("MCP servers: %w", err)
	}
	return append(servers, args...), nil
}

// savedAgentArgs returns the machine's default arguments, followed by
// per-invocation arguments.
func savedAgentArgs(runtime string, extra []string) ([]string, error) {
	raw := os.Getenv(agentArgsEnv(runtime))
	if raw == "" {
		raw = "[]"
	}
	args, err := parseAgentArgs(runtime, []byte(raw))
	if err != nil {
		return nil, err
	}
	args = append(args, extra...)
	return args, validateCodexArgs(args)
}
