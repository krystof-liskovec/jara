package controlplane

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// Rolling updates: how long a worker may take to come back updated, and to
// finish its turns before the update waits for later.
var (
	updateVerifyTimeout = 5 * time.Minute
	updateDrainGiveUp   = time.Hour
)

// updateNote starts the turn that continues one a forced update stopped.
const updateNote = "[Jara: the machine running this session was updated while you were working on the latest request, " +
	"so the session moved to another machine. The working tree holds the changes up to a few seconds before that. " +
	"Check where the work stands, then continue the unfinished task.]"

// plan is what the workers are updated to: the newest release and the
// agent CLI versions every machine runs, with their packages by platform.
// label names it in the update records.
type plan struct {
	release   *cpstore.Release
	pins      map[string]string
	artifacts map[string][]wire.AgentArtifact // by architecture
	label     string
}

func (s *Server) updatePlan(ctx context.Context) (plan, error) {
	var p plan
	releases, err := s.store.Releases(ctx)
	if err != nil {
		return p, err
	}
	if p.pins, err = s.agentPins(ctx); err != nil {
		return p, err
	}
	p.artifacts = map[string][]wire.AgentArtifact{}
	for arch := range npmArch {
		p.artifacts[arch] = s.agentArtifactsFor(p.pins, arch)
	}
	var parts []string
	if len(releases) > 0 {
		p.release = &releases[0]
		parts = append(parts, releases[0].Version)
	}
	for _, agent := range slices.Sorted(mapKeys(p.pins)) {
		parts = append(parts, agent+" "+p.pins[agent])
	}
	p.label = strings.Join(parts, ", ")
	return p, nil
}

// paramsFor says what a worker installs to follow the plan, and whether it
// needs anything.
func (p plan) paramsFor(m cpstore.Machine) (wire.UpdateParams, bool) {
	var params wire.UpdateParams
	need := false
	if p.release != nil && m.JaraVersion != p.release.Version {
		if a, ok := p.release.ArtifactFor(m.OS, m.Arch); ok {
			params = wire.UpdateParams{Version: p.release.Version, Name: a.Name, SHA256: a.SHA256, Size: a.Size}
			need = true
		}
	}
	// An agent version is rolled out once its package for the worker's
	// platform is fetched.
	for _, a := range p.artifacts[m.Arch] {
		if params.Agents == nil {
			params.Agents = map[string]string{}
		}
		params.Agents[a.Agent] = a.Version
		params.AgentArtifacts = append(params.AgentArtifacts, a)
		need = need || m.Agents[a.Agent] != a.Version
	}
	return params, need
}

// shortfall says what a worker that came back lacks of its update.
func shortfall(m cpstore.Machine, params wire.UpdateParams) string {
	var missing []string
	if params.Version != "" && m.JaraVersion != params.Version {
		missing = append(missing, "it came back on "+m.JaraVersion)
	}
	for _, agent := range slices.Sorted(mapKeys(params.Agents)) {
		if got := m.Agents[agent]; got != params.Agents[agent] {
			missing = append(missing, fmt.Sprintf("%s is %s, not %s", agent, textOr(got, "missing"), params.Agents[agent]))
		}
	}
	return strings.Join(missing, "; ")
}

// rollout is one worker's update.
type rollout struct {
	machine, name, label string
	params               wire.UpdateParams
	state                string // cpstore.UpdateDraining or UpdateInstalling
	since, sent          time.Time
	forced               atomic.Bool // its busy sessions move instead of finishing
}

// updateLoop updates the workers that differ from the plan, a few at a
// time, checking at every heartbeat interval until ctx ends.
func (s *Server) updateLoop(ctx context.Context) {
	ticker := time.NewTicker(s.beat)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.stepRollout(ctx); err != nil && ctx.Err() == nil {
				s.log.Printf("rolling update: %v", err)
			}
		}
	}
}

func (s *Server) stepRollout(ctx context.Context) error {
	p, err := s.updatePlan(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	active := make([]*rollout, 0, len(s.rollouts))
	for _, r := range s.rollouts {
		active = append(active, r)
	}
	s.mu.Unlock()
	for _, r := range active {
		if err = s.advance(ctx, r, p); err != nil && ctx.Err() == nil {
			s.log.Printf("rolling update of %s: %v", r.name, err)
		}
	}
	if p.label == "" {
		return nil
	}
	updates, err := s.store.Updates(ctx)
	if err != nil {
		return err
	}
	for _, u := range updates {
		if u.Version == p.label && u.State == cpstore.UpdateFailed {
			return nil // stopped for the owner to look at
		}
	}
	free := s.updateParallel(ctx)
	s.mu.Lock()
	free -= len(s.rollouts)
	s.mu.Unlock()
	if free <= 0 {
		return nil
	}
	picks, err := s.updateCandidates(ctx, p)
	if err != nil {
		return err
	}
	for _, c := range picks[:min(free, len(picks))] {
		if err = s.startRollout(ctx, c.link, p, c.params, false); err != nil {
			return err
		}
	}
	return nil
}

type candidate struct {
	link   *link
	params wire.UpdateParams
	load   int
}

// updateCandidates lists the linked workers that differ from the plan and
// are not being updated, those with the fewest leases first.
func (s *Server) updateCandidates(ctx context.Context, p plan) ([]candidate, error) {
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return nil, err
	}
	leases, err := s.store.ActiveLeases(ctx, "")
	if err != nil {
		return nil, err
	}
	load := map[string]int{}
	for _, l := range leases {
		load[l.Machine]++
	}
	var out []candidate
	for _, m := range machines {
		l := s.linkOf(m.ID)
		if m.Role != cpstore.RoleWorker || m.RevokedAt != 0 || l == nil || l.draining.Load() || s.updating(m.ID) {
			continue
		}
		if params, need := p.paramsFor(m); need {
			out = append(out, candidate{link: l, params: params, load: load[m.ID]})
		}
	}
	slices.SortStableFunc(out, func(a, b candidate) int { return a.load - b.load })
	return out, nil
}

func (s *Server) updating(machine string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rollouts[machine] != nil
}

func (s *Server) startRollout(ctx context.Context, l *link, p plan, params wire.UpdateParams, forced bool) error {
	r := &rollout{machine: l.machine.ID, name: l.machine.Name, label: p.label, params: params, state: cpstore.UpdateDraining, since: time.Now()}
	r.forced.Store(forced)
	s.mu.Lock()
	if s.rollouts[r.machine] != nil {
		s.mu.Unlock()
		return nil
	}
	s.rollouts[r.machine] = r
	s.mu.Unlock()
	l.draining.Store(true)
	s.log.Printf("%s: updating to %s; draining it", r.name, r.label)
	return s.store.SetUpdate(ctx, r.machine, r.label, r.state, "")
}

// advance moves an update in progress one step on.
func (s *Server) advance(ctx context.Context, r *rollout, p plan) error {
	l := s.linkOf(r.machine)
	done := func(state, reason string) error {
		s.mu.Lock()
		delete(s.rollouts, r.machine)
		s.mu.Unlock()
		if state == "" {
			if l != nil {
				l.draining.Store(false)
			}
			return nil
		}
		if state == cpstore.UpdateFailed {
			s.log.Printf("%s: the update to %s failed (%s); the rollout stops", r.name, r.label, reason)
		} else {
			s.log.Printf("%s: updated to %s", r.name, r.label)
		}
		return s.store.SetUpdate(ctx, r.machine, r.label, state, reason)
	}
	if r.state == cpstore.UpdateInstalling {
		if l != nil && l.since.After(r.sent) {
			m, err := s.store.Machine(ctx, r.machine)
			if err != nil {
				return err
			}
			if why := shortfall(m, r.params); why != "" {
				if l.updateFailure != "" {
					why += ": " + l.updateFailure
				}
				return done(cpstore.UpdateFailed, why)
			}
			return done(cpstore.UpdateDone, "")
		}
		if time.Since(r.sent) > updateVerifyTimeout {
			return done(cpstore.UpdateFailed, "it did not come back within "+updateVerifyTimeout.String())
		}
		return nil
	}
	if l == nil || r.label != p.label {
		return done("", "") // gone, or a newer plan: pick again
	}
	leases, err := s.store.ActiveLeases(ctx, r.machine)
	if err != nil {
		return err
	}
	var busy []cpstore.Lease
	for _, lease := range leases {
		if s.busyAt(lease) {
			busy = append(busy, lease)
		}
	}
	if len(busy) > 0 && !r.forced.Load() {
		if time.Since(r.since) > updateDrainGiveUp {
			return done("", "") // tried again later
		}
		return nil // at the end of its turns
	}
	for _, lease := range leases {
		mode := wire.StopRelease
		if slices.Contains(busy, lease) {
			mode = wire.StopNow
		}
		if err = s.stopForUpdate(ctx, l, r, lease, mode); err != nil {
			return err
		}
	}
	for _, lease := range busy { // forced: the turns continue elsewhere
		if status, err := s.open(ctx, lease.Workspace, openOptions{Note: updateNote}); err != nil {
			s.log.Printf("%s: move %s for the update: %v", r.name, lease.Workspace, err)
		} else {
			s.log.Printf("%s: moved %s to %s for the update", r.name, lease.Workspace, status.Machine)
		}
	}
	r.sent = time.Now()
	callCtx, cancel := context.WithTimeout(ctx, prepareTimeout)
	err = l.control.Load().Call(callCtx, wire.MethodWorkerUpdate, r.params, nil)
	cancel()
	if err != nil {
		l.draining.Store(false)
		return done(cpstore.UpdateFailed, "install: "+err.Error())
	}
	s.mu.Lock()
	r.state = cpstore.UpdateInstalling
	s.mu.Unlock()
	s.log.Printf("%s: installed %s; restarting into it", r.name, r.label)
	return s.store.SetUpdate(ctx, r.machine, r.label, r.state, "")
}

func (s *Server) stopForUpdate(ctx context.Context, l *link, r *rollout, lease cpstore.Lease, mode string) error {
	callCtx, cancel := context.WithTimeout(ctx, startTimeout)
	err := l.control.Load().Call(callCtx, wire.MethodSessionStop, wire.StopParams{Workspace: lease.Workspace, Epoch: lease.Epoch, Mode: mode}, nil)
	cancel()
	if err != nil && wire.ReasonOf(err) != wire.ReasonStaleEpoch {
		return fmt.Errorf("stop %s to update: %w", lease.Workspace, err)
	}
	err = s.store.SetLeaseState(ctx, lease.Workspace, r.machine, lease.Epoch, cpstore.LeaseReleased, "updating "+r.name)
	if err != nil && !errors.Is(err, cpstore.ErrStaleEpoch) {
		return err
	}
	return nil
}

// forceUpdate updates a worker now: its busy sessions move to other
// workers instead of finishing, and neither the number of updates at once
// nor a stopped rollout holds it back.
func (s *Server) forceUpdate(ctx context.Context, name string) (string, error) {
	m, err := s.store.Machine(ctx, name)
	if err != nil {
		return "", err
	}
	if m.Role != cpstore.RoleWorker {
		return "", fmt.Errorf("%s is a %s; only workers are updated by the control plane", m.Name, m.Role)
	}
	s.mu.Lock()
	r := s.rollouts[m.ID]
	s.mu.Unlock()
	if r != nil {
		r.forced.Store(true)
		return fmt.Sprintf("%s is being updated; its busy sessions move to other workers now.", m.Name), nil
	}
	l := s.linkOf(m.ID)
	if l == nil {
		return "", fmt.Errorf("%s is offline", m.Name)
	}
	p, err := s.updatePlan(ctx)
	if err != nil {
		return "", err
	}
	params, need := p.paramsFor(m)
	if !need {
		return fmt.Sprintf("%s already runs %s.", m.Name, textOr(p.label, m.JaraVersion)), nil
	}
	if err = s.startRollout(ctx, l, p, params, true); err != nil {
		return "", err
	}
	return fmt.Sprintf("Updating %s to %s; its busy sessions move to other workers.", m.Name, p.label), nil
}

// updateParallel is how many workers may update at once.
func (s *Server) updateParallel(ctx context.Context) int {
	value, _ := s.store.Meta(ctx, "update-parallel")
	if n, err := strconv.Atoi(value); err == nil && n > 0 {
		return n
	}
	return 1
}

// checkSetting refuses a setting the control plane could not use.
func checkSetting(key, value string) error {
	if value == "" {
		return nil
	}
	switch key {
	case "codex-version", "claude-version":
		if !wire.AgentVersionRE.MatchString(value) {
			return fmt.Errorf("%s must be an exact version, like 1.2.3", key)
		}
	case "update-parallel":
		if n, err := strconv.Atoi(value); err != nil || n < 1 || n > 100 {
			return fmt.Errorf("update-parallel must be a number from 1 to 100")
		}
	}
	return nil
}

func mapKeys(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func textOr(text, otherwise string) string {
	if text == "" {
		return otherwise
	}
	return text
}
