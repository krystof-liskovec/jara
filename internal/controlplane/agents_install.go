package controlplane

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

// When its agent versions change, the control plane has every linked
// worker and client install them at once (agents.install), busy or not and
// without a restart, and a machine that links on other versions too. A
// machine's new sessions start on them; running ones keep their versions
// until they restart. There is no wait screen and no drain for agents.

// agentInstallTimeout bounds one machine's install: fetching the packages
// over its link and checking them.
var agentInstallTimeout = 30 * time.Minute

// installAgentsEverywhere asks every linked machine to install the pinned
// versions.
func (s *Server) installAgentsEverywhere(ctx context.Context) {
	s.mu.Lock()
	links := slices.Collect(maps.Values(s.links))
	s.mu.Unlock()
	for _, l := range links {
		s.installAgentsOn(ctx, l)
	}
}

// installAgentsOn asks one linked machine to install the pinned versions'
// packages for its platform, unless it runs them already or is installing
// them now.
func (s *Server) installAgentsOn(ctx context.Context, l *link) {
	control := l.control.Load()
	if l.limited || control == nil {
		return
	}
	pins, err := s.agentPins(ctx)
	if err != nil {
		return
	}
	m, err := s.store.Machine(ctx, l.machine.ID)
	if err != nil || m.OS != "linux" {
		return
	}
	artifacts := s.agentArtifactsFor(pins, m.Arch)
	var parts []string
	need := false
	for _, a := range artifacts {
		parts = append(parts, a.Agent+" "+a.Version)
		need = need || m.Agents[a.Agent] != a.Version
	}
	label := strings.Join(parts, ", ")
	if !need || !l.agentsInstalling.CompareAndSwap(false, true) {
		return
	}
	go func() {
		callCtx, cancel := context.WithTimeout(ctx, agentInstallTimeout)
		defer cancel()
		var result wire.AgentsInstallResult
		err := control.Call(callCtx, wire.MethodAgentsInstall, wire.AgentsInstallParams{Versions: pins, Artifacts: artifacts}, &result)
		if err != nil {
			l.agentsInstalling.Store(false)
			if ctx.Err() == nil {
				l.agentsFailure.Store(err.Error())
				s.log.Printf("%s: installing %s failed: %v", l.machine.Name, label, err)
			}
			return
		}
		l.agentsFailure.Store("")
		if err = s.store.SetMachineAgents(ctx, l.machine.ID, result.Agents); err != nil {
			s.log.Printf("%s: record its agents: %v", l.machine.Name, err)
		}
		s.log.Printf("%s: installed %s; its new sessions start on them", l.machine.Name, label)
		l.agentsInstalling.Store(false)
		if err == nil && !maps.Equal(result.Agents, pinsOf(artifacts)) {
			s.installAgentsOn(ctx, l) // the versions changed meanwhile
		}
	}()
}

func pinsOf(artifacts []wire.AgentArtifact) map[string]string {
	out := map[string]string{}
	for _, a := range artifacts {
		out[a.Agent] = a.Version
	}
	return out
}

// agentsFailureOf is why the machine's last agents.install failed, or "".
func (l *link) agentsFailureOf() string {
	failure, _ := l.agentsFailure.Load().(string)
	return failure
}
