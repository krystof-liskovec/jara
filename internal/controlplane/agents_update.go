package controlplane

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// Every machine runs the same agent CLI versions: the owner's pin
// (jara cp config set codex-version), or else the version the control plane
// last took, kept as "<agent>-auto". It looks at npm every hour for newer
// ones, unless JARA_AUTO_UPDATE turns that off, and whenever someone asks
// (/update, jara cp update, a client whose own agent is newer). A version is
// taken once its packages for every platform the machines run are fetched;
// every linked worker and client then installs it at once, without a
// restart (agents_install.go): new sessions start on it, and running ones
// move to it when they restart.

// How often the agent loop runs, and looks at npm; tests shorten them.
var (
	agentLoopInterval  = 5 * time.Minute
	agentCheckInterval = time.Hour
	agentLoopDelay     = 30 * time.Second
)

// AutoUpdateEnv turns off the hourly look for new agent versions when off,
// false, no or 0.
const AutoUpdateEnv = "JARA_AUTO_UPDATE"

func autoUpdate() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(AutoUpdateEnv))) {
	case "off", "false", "no", "0":
		return false
	}
	return true
}

// agentPins are the agent versions every machine runs.
func (s *Server) agentPins(ctx context.Context) (map[string]string, error) {
	pins := map[string]string{}
	for agent := range wire.AgentPackages {
		version, err := s.store.Meta(ctx, agent+"-version")
		if err == nil && version == "" {
			version, err = s.store.Meta(ctx, agent+"-auto")
		}
		if err != nil {
			return nil, err
		}
		if version != "" {
			pins[agent] = version
		}
	}
	return pins, nil
}

// agentArtifactsFor lists the packages of the pinned versions for arch.
func (s *Server) agentArtifactsFor(pins map[string]string, arch string) []wire.AgentArtifact {
	var out []wire.AgentArtifact
	for _, agent := range slices.Sorted(mapKeys(pins)) {
		if a, ok := s.agentArtifact(agent, pins[agent], arch); ok {
			out = append(out, a)
		}
	}
	return out
}

// machineArches lists the platforms the machines run on.
func (s *Server) machineArches(ctx context.Context) ([]string, error) {
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return nil, err
	}
	var arches []string
	for _, m := range machines {
		if m.RevokedAt == 0 && m.OS == "linux" && npmArch[m.Arch] != "" && !slices.Contains(arches, m.Arch) {
			arches = append(arches, m.Arch)
		}
	}
	slices.Sort(arches)
	return arches, nil
}

// agentLoop fetches what the pinned versions lack for new platforms and,
// unless turned off, looks at npm for newer versions every hour.
func (s *Server) agentLoop(ctx context.Context) {
	timer := time.NewTimer(agentLoopDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if err := s.fetchPinned(ctx); err != nil && ctx.Err() == nil {
			s.log.Printf("agent packages: %v", err)
		}
		if autoUpdate() && s.agentCheckDue(ctx) {
			if message, err := s.updateAgents(ctx, nil, "auto-update"); err != nil && ctx.Err() == nil {
				s.log.Printf("agent auto-update: %v", err)
			} else if message != "" {
				s.log.Printf("agent auto-update: %s", strings.ReplaceAll(message, "\n", "; "))
			}
		}
		timer.Reset(agentLoopInterval)
	}
}

func (s *Server) agentCheckDue(ctx context.Context) bool {
	last, _ := s.store.Meta(ctx, "agents-checked")
	at, _ := strconv.ParseInt(last, 10, 64)
	return time.Since(time.Unix(at, 0)) >= agentCheckInterval
}

// fetchPinned fetches the pinned versions' packages for every platform,
// and has the machines that lack them install them.
func (s *Server) fetchPinned(ctx context.Context) error {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	pins, err := s.agentPins(ctx)
	if err != nil {
		return err
	}
	arches, err := s.machineArches(ctx)
	if err != nil {
		return err
	}
	changed := false
	var errs []string
	for _, agent := range slices.Sorted(mapKeys(pins)) {
		fetched, err := s.fetchAgent(ctx, agent, pins[agent], arches)
		changed = changed || fetched
		if err != nil {
			errs = append(errs, err.Error())
		}
	}
	if changed {
		s.announceAgents(ctx)
	} else {
		s.installAgentsEverywhere(ctx) // a machine that missed them, or a pin moved back
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// updateAgents takes the versions named, or the newest npm has of each
// agent the owner did not pin, once their packages are fetched; it says
// what changed.
func (s *Server) updateAgents(ctx context.Context, requested map[string]string, actor string) (string, error) {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	arches, err := s.machineArches(ctx)
	if err != nil {
		return "", err
	}
	if len(requested) == 0 {
		_ = s.store.SetMeta(ctx, "agents-checked", strconv.FormatInt(time.Now().Unix(), 10), actor)
	}
	var notes, failures []string
	changed := false
	for _, agent := range slices.Sorted(mapKeys(wire.AgentPackages)) {
		pinned, _ := s.store.Meta(ctx, agent+"-version")
		current, _ := s.store.Meta(ctx, agent+"-auto")
		want, asked := requested[agent]
		switch {
		case asked && !wire.AgentVersionRE.MatchString(want):
			failures = append(failures, fmt.Sprintf("%s: invalid version %q", agentName(agent), want))
			continue
		case len(requested) > 0 && !asked:
			continue
		case pinned != "":
			if asked && want != pinned || !asked {
				notes = append(notes, fmt.Sprintf("%s stays at %s: the owner pinned it (jara cp config set %s-version)", agentName(agent), pinned, agent))
			}
			continue
		case !asked:
			latest, err := npmLatest(ctx, wire.AgentPackages[agent])
			if err != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", agentName(agent), err))
				continue
			}
			if current != "" && !wire.OlderVersion(current, latest) {
				notes = append(notes, fmt.Sprintf("%s %s is the newest", agentName(agent), current))
				continue
			}
			want = latest
		}
		if want == current {
			notes = append(notes, fmt.Sprintf("%s runs %s already", agentName(agent), current))
			continue
		}
		if _, err := s.fetchAgent(ctx, agent, want, arches); err != nil {
			failures = append(failures, fmt.Sprintf("%s %s: %v", agentName(agent), want, err))
			continue
		}
		if err := s.store.SetMeta(ctx, agent+"-auto", want, actor); err != nil {
			return "", err
		}
		s.pruneAgents(agent, want, current)
		s.log.Printf("%s: %s %s → %s", actor, agent, textOr(current, "the machines' own"), want)
		notes = append(notes, fmt.Sprintf("%s %s → %s: every machine installs it now; new sessions start on it, running ones on /restart", agentName(agent), textOr(current, "(their own)"), want))
		changed = true
	}
	if changed {
		s.announceAgents(ctx)
	}
	message := strings.Join(notes, "\n")
	if len(failures) > 0 {
		return message, fmt.Errorf("%s", strings.Join(failures, "; "))
	}
	return message, nil
}

func agentName(agent string) string {
	switch agent {
	case "codex":
		return "Codex"
	case "claude":
		return "Claude Code"
	}
	return agent
}

// agentsUpdateFor answers a machine's agents.update.
func (s *Server) agentsUpdateFor(ctx context.Context, l *link, p wire.AgentsUpdateParams) (wire.AgentsUpdateResult, error) {
	actor := "machine " + l.machine.Name
	message, err := s.updateAgents(ctx, p.Versions, actor)
	if err != nil {
		if message != "" {
			err = fmt.Errorf("%s\n%w", message, err)
		}
		return wire.AgentsUpdateResult{}, wire.Errorf(wire.ReasonUnavailable, "%v", err)
	}
	pins, err := s.agentPins(ctx)
	if err != nil {
		return wire.AgentsUpdateResult{}, err
	}
	m, err := s.store.Machine(ctx, l.machine.ID)
	if err != nil {
		return wire.AgentsUpdateResult{}, err
	}
	return wire.AgentsUpdateResult{Message: message, Versions: pins, Artifacts: s.agentArtifactsFor(pins, m.Arch)}, nil
}

// announceAgents has every linked machine install the pinned versions, and
// tells the linked clients their packages for their platform.
func (s *Server) announceAgents(ctx context.Context) {
	pins, err := s.agentPins(ctx)
	if err != nil {
		return
	}
	s.installAgentsEverywhere(ctx)
	for _, l := range s.linkedClients() {
		m, err := s.store.Machine(ctx, l.machine.ID)
		if err != nil {
			continue
		}
		if control := l.control.Load(); control != nil {
			_ = control.Notify(wire.MethodAgentsAvailable, wire.AgentsAvailableParams{Versions: pins, Artifacts: s.agentArtifactsFor(pins, m.Arch)})
		}
	}
}

func (s *Server) linkedClients() []*link {
	s.mu.Lock()
	defer s.mu.Unlock()
	var clients []*link
	for _, l := range s.links {
		if l.machine.Role == cpstore.RoleClient {
			clients = append(clients, l)
		}
	}
	return clients
}

// updateStatus names the workers being updated now.
func (s *Server) updateStatus() wire.UpdateStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st wire.UpdateStatus
	for _, r := range s.rollouts {
		st.Label = r.label
		if r.state == cpstore.UpdateInstalling {
			st.Installing = append(st.Installing, r.name)
		} else {
			st.Draining = append(st.Draining, r.name)
		}
	}
	slices.Sort(st.Installing)
	slices.Sort(st.Draining)
	return st
}
