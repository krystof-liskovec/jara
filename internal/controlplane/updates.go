package controlplane

import (
	"context"
	"errors"
	"fmt"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// Rolling updates: how long a worker may take to come back on the new
// release, and to finish its turns before the update waits for later.
var (
	updateVerifyTimeout = 5 * time.Minute
	updateDrainGiveUp   = time.Hour
)

// rollout is one worker's update to a release.
type rollout struct {
	machine, name, version string
	state                  string // cpstore.UpdateDraining or UpdateInstalling
	since, sent            time.Time
}

// updateLoop updates the workers to the newest release, one at a time,
// checking at every heartbeat interval until ctx ends.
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
	releases, err := s.store.Releases(ctx)
	if err != nil || len(releases) == 0 {
		return err
	}
	latest := releases[0]
	s.mu.Lock()
	r := s.rollout
	s.mu.Unlock()
	if r != nil {
		return s.advance(ctx, r, latest)
	}
	updates, err := s.store.Updates(ctx)
	if err != nil {
		return err
	}
	for _, u := range updates {
		if u.Version == latest.Version && u.State == cpstore.UpdateFailed {
			return nil // stopped for the owner to look at
		}
	}
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return err
	}
	leases, err := s.store.ActiveLeases(ctx, "")
	if err != nil {
		return err
	}
	load := map[string]int{}
	for _, l := range leases {
		load[l.Machine]++
	}
	var pick *link
	for _, m := range machines {
		l := s.linkOf(m.ID)
		if m.Role != cpstore.RoleWorker || m.RevokedAt != 0 || l == nil || l.draining.Load() || m.JaraVersion == latest.Version {
			continue
		}
		if _, ok := latest.ArtifactFor(m.OS, m.Arch); !ok {
			continue
		}
		if pick == nil || load[m.ID] < load[pick.machine.ID] {
			pick = l
		}
	}
	if pick == nil {
		return nil
	}
	pick.draining.Store(true)
	r = &rollout{machine: pick.machine.ID, name: pick.machine.Name, version: latest.Version, state: cpstore.UpdateDraining, since: time.Now()}
	s.mu.Lock()
	s.rollout = r
	s.mu.Unlock()
	s.log.Printf("%s: updating to %s; draining it", r.name, r.version)
	return s.store.SetUpdate(ctx, r.machine, r.version, r.state, "")
}

// advance moves the update in progress one step on.
func (s *Server) advance(ctx context.Context, r *rollout, latest cpstore.Release) error {
	done := func(state, reason string) error {
		s.mu.Lock()
		s.rollout = nil
		s.mu.Unlock()
		if state == "" {
			return nil
		}
		if state == cpstore.UpdateFailed {
			s.log.Printf("%s: the update to %s failed (%s); the rollout stops", r.name, r.version, reason)
		} else {
			s.log.Printf("%s: updated to %s", r.name, r.version)
		}
		return s.store.SetUpdate(ctx, r.machine, r.version, state, reason)
	}
	l := s.linkOf(r.machine)
	if r.state == cpstore.UpdateInstalling {
		if l != nil && l.since.After(r.sent) {
			m, err := s.store.Machine(ctx, r.machine)
			if err != nil {
				return err
			}
			if m.JaraVersion == r.version {
				return done(cpstore.UpdateDone, "")
			}
			return done(cpstore.UpdateFailed, fmt.Sprintf("it came back on %s", m.JaraVersion))
		}
		if time.Since(r.sent) > updateVerifyTimeout {
			return done(cpstore.UpdateFailed, "it did not come back within "+updateVerifyTimeout.String())
		}
		return nil
	}
	if l == nil {
		return done("", "") // gone: pick again
	}
	if r.version != latest.Version {
		l.draining.Store(false)
		return done("", "") // a newer release: pick again
	}
	leases, err := s.store.ActiveLeases(ctx, r.machine)
	if err != nil {
		return err
	}
	for _, lease := range leases {
		if s.busyAt(lease) {
			if time.Since(r.since) > updateDrainGiveUp {
				l.draining.Store(false)
				return done("", "") // tried again later
			}
			return nil // at the end of its turn
		}
	}
	for _, lease := range leases {
		callCtx, cancel := context.WithTimeout(ctx, startTimeout)
		err = l.control.Load().Call(callCtx, wire.MethodSessionStop, wire.StopParams{Workspace: lease.Workspace, Epoch: lease.Epoch, Mode: wire.StopRelease}, nil)
		cancel()
		if err != nil && wire.ReasonOf(err) != wire.ReasonStaleEpoch {
			return fmt.Errorf("%s: stop %s to update: %w", r.name, lease.Workspace, err)
		}
		err = s.store.SetLeaseState(ctx, lease.Workspace, r.machine, lease.Epoch, cpstore.LeaseReleased, "updating "+r.name)
		if err != nil && !errors.Is(err, cpstore.ErrStaleEpoch) {
			return err
		}
	}
	m, err := s.store.Machine(ctx, r.machine)
	if err != nil {
		return err
	}
	artifact, ok := latest.ArtifactFor(m.OS, m.Arch)
	if !ok {
		l.draining.Store(false)
		return done("", "")
	}
	r.sent = time.Now()
	callCtx, cancel := context.WithTimeout(ctx, prepareTimeout)
	err = l.control.Load().Call(callCtx, wire.MethodWorkerUpdate, wire.UpdateParams{Version: r.version, Name: artifact.Name,
		SHA256: artifact.SHA256, Size: artifact.Size}, nil)
	cancel()
	if err != nil {
		l.draining.Store(false)
		return done(cpstore.UpdateFailed, "install: "+err.Error())
	}
	r.state = cpstore.UpdateInstalling
	s.log.Printf("%s: installed %s; restarting into it", r.name, r.version)
	return s.store.SetUpdate(ctx, r.machine, r.version, r.state, "")
}
