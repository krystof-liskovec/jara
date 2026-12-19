package machine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

// The control plane sends agents.install to every linked worker and client
// when its agent versions change, and when one links on other versions. The
// machine installs them beside the versions its sessions run, busy or not,
// checks that they run, and selects them for new sessions; it does not
// restart, and its running sessions keep their versions until they restart
// (/restart, or by themselves once idle with no window attached).

// agentInstallTimeout bounds fetching and checking the packages.
const agentInstallTimeout = 30 * time.Minute

// AgentsInUse lists the agent launchers live sessions on this machine run,
// so that pruning keeps them; cmd/jara sets it (package jara knows its
// session daemons).
var AgentsInUse func() []string

// installAgentsNow answers agents.install, fetching the packages over link.
func (s *sessions) installAgentsNow(ctx context.Context, link *wire.Session, p wire.AgentsInstallParams) (wire.AgentsInstallResult, error) {
	ctx, cancel := context.WithTimeout(ctx, agentInstallTimeout)
	defer cancel()
	_, changed, err := installAgents(ctx, s.dir, p.Artifacts, fetchAgentOver(link))
	if err != nil {
		s.logger.Printf("install the control plane's agents: %v", err)
		return wire.AgentsInstallResult{}, wire.Errorf(wire.ReasonUnavailable, "%v", err)
	}
	useSelectedAgents(s.dir)
	if changed {
		s.logger.Printf("installed %s; new sessions start on them, running ones keep theirs until they restart", agentList(p.Versions))
	}
	return wire.AgentsInstallResult{Agents: agentVersions()}, nil
}

func agentList(versions map[string]string) string {
	var parts []string
	for _, agent := range slices.Sorted(mapKeys(versions)) {
		parts = append(parts, agentLabel(agent)+" "+versions[agent])
	}
	return strings.Join(parts, ", ")
}

// verifyAgent checks that a newly installed agent runs before new sessions
// start on it: Claude Code reports its version (installAgent checked), and
// Codex answers a request through the agent router; tests replace it.
var verifyAgent = func(agent, launcher string) error {
	if agent != "codex" {
		return nil
	}
	return routerRoundTrip(launcher)
}

// useSelectedAgents points this process, and so everything it starts, at
// the agents the control plane handed out.
func useSelectedAgents(dir string) {
	for agent, launcher := range readSelectedAgents(dir) {
		if env := agentEnv[agent]; env != "" && fileExists(launcher) {
			_ = os.Setenv(env, launcher)
		}
	}
}

// AgentEnviron returns env with the agent launchers this machine selected
// last, so a session started with it runs the newest installed versions.
func AgentEnviron(env []string) []string {
	selected := SelectedAgents()
	if len(selected) == 0 {
		return env
	}
	out := make([]string, 0, len(env)+len(selected))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if agent := agentOfEnv(name); agent == "" || selected[agent] == "" {
			out = append(out, entry)
		}
	}
	for _, agent := range slices.Sorted(mapKeys(selected)) {
		out = append(out, agentEnv[agent]+"="+selected[agent])
	}
	return out
}

func agentOfEnv(name string) string {
	for agent, env := range agentEnv {
		if env == name {
			return agent
		}
	}
	return ""
}

// SelectedAgents lists the launchers this machine selected for new
// sessions, by agent, those that exist.
func SelectedAgents() map[string]string {
	out := map[string]string{}
	for agent, launcher := range readSelectedAgents(Dir()) {
		if agentEnv[agent] != "" && fileExists(launcher) {
			out[agent] = launcher
		}
	}
	return out
}

// SelectedAgentsPath is the file naming them; a session watches it.
func SelectedAgentsPath() string { return selectedAgentsPath(Dir()) }

// RunningAgents lists the agent CLIs this process starts, by agent.
func RunningAgents() map[string]string {
	out := map[string]string{}
	for agent := range agentEnv {
		if path, ok := agentBinary(agent); ok {
			out[agent] = path
		}
	}
	return out
}

// LauncherVersion is the version of a launcher the control plane installed
// (agents/<agent>-<version>/<agent>), or "" for another CLI.
func LauncherVersion(launcher string) string {
	dir := filepath.Base(filepath.Dir(launcher))
	agent := filepath.Base(launcher)
	if version, ok := strings.CutPrefix(dir, agent+"-"); ok && wire.AgentVersionRE.MatchString(version) {
		return version
	}
	return ""
}

// AgentName is how the windows name an agent.
func AgentName(agent string) string { return agentLabel(agent) }
