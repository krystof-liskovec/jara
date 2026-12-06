package jara

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"

	"krystof.liskovec/jara/internal/protocol"
)

// A direct install (host_install.go) updates by installing this client's
// Jara again; its Codex and Claude Code update themselves on the host, as
// they do on this device, through `jara _update-agents`.

// updateDirectHost applies what was accepted for direct install r: Jara
// first, so the host has the agent updater this client expects.
func updateDirectHost(r Remote, name string, accepted map[string]bool, out io.Writer) error {
	if accepted["jara"] {
		fmt.Fprintf(out, "Updating Jara on %s…\n", name)
		if _, err := installDirectHost(r, out); err != nil {
			return err
		}
	}
	var agents []string
	for agent := range accepted {
		if agent != "jara" {
			agents = append(agents, agent)
		}
	}
	if len(agents) == 0 {
		return nil
	}
	sort.Strings(agents)
	fmt.Fprintf(out, "Updating %s on %s…\n", agentNames(agents), name)
	cmd := sshCommand(r, false, remoteJara(r, append([]string{"_update-agents"}, agents...)...))
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

func agentNames(agents []string) string {
	names := ""
	for i, agent := range agents {
		name := "Codex"
		if agent == protocol.AgentClaude {
			name = "Claude Code"
		}
		switch {
		case i == 0:
			names = name
		case i == len(agents)-1:
			names += " and " + name
		default:
			names += ", " + name
		}
	}
	return names
}

// updateAgentsCommand is `jara _update-agents AGENT...` on a host: each
// agent CLI's own updater, which knows how it was installed. Nothing reads
// stdin, so an updater that would ask fails instead of waiting.
func updateAgentsCommand(agents []string) error {
	if len(agents) == 0 {
		return fmt.Errorf("use jara _update-agents codex|claude ...")
	}
	var failures []error
	for _, agent := range agents {
		binary, name := protocol.CodexExecutable(), "codex"
		switch agent {
		case protocol.AgentCodex:
		case protocol.AgentClaude:
			binary, name = protocol.ClaudeExecutable(), "claude"
		default:
			return fmt.Errorf("unknown agent %q", agent)
		}
		path, ok := installedAgent(binary, name)
		if !ok {
			failures = append(failures, fmt.Errorf("%s is not installed here", name))
			continue
		}
		cmd := exec.Command(path, "update")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			failures = append(failures, fmt.Errorf("%s update: %w", name, err))
		}
	}
	return errors.Join(failures...)
}
