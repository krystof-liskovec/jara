package controlplane

import (
	"context"
	"fmt"
	"slices"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// place picks the worker to run w: a linked worker carrying all of w's
// labels, with the fewest active leases, preferring one that already has
// the workspace. on names a worker to use instead.
func (s *Server) place(ctx context.Context, w cpstore.Workspace, on string) (*link, error) {
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return nil, err
	}
	leases, err := s.store.ActiveLeases(ctx, "")
	if err != nil {
		return nil, err
	}
	paths, err := s.store.WorkspacePaths(ctx, w.ID)
	if err != nil {
		return nil, err
	}
	load := map[string]int{}
	for _, l := range leases {
		load[l.Machine]++
	}
	var best *link
	bestScore := 0
	for _, m := range machines {
		if on != "" && m.Name != on && m.ID != on {
			continue
		}
		l := s.linkOf(m.ID)
		switch {
		case on != "" && m.Role != cpstore.RoleWorker:
			return nil, fmt.Errorf("%s is a client: the control plane runs work only on workers", m.Name)
		case on != "" && (m.RevokedAt != 0 || l == nil):
			return nil, fmt.Errorf("worker %s is not linked now", m.Name)
		case on != "" && l.limited:
			return nil, fmt.Errorf("worker %s runs a Jara too old for this control plane; it is updated first", m.Name)
		case on != "" && l.draining.Load():
			return nil, fmt.Errorf("worker %s is shutting down", m.Name)
		case m.Role != cpstore.RoleWorker || m.RevokedAt != 0 || l == nil || !l.placeable():
			continue
		}
		if missing := missingLabels(w.Labels, m.Labels); len(missing) > 0 {
			if on != "" {
				return nil, fmt.Errorf("worker %s lacks the labels %v that %s needs", m.Name, missing, w.Name)
			}
			continue
		}
		score := load[m.ID] * 2
		if _, cached := paths[m.ID]; !cached {
			score++
		}
		if best == nil || score < bestScore {
			best, bestScore = l, score
		}
	}
	if best == nil {
		if on != "" {
			return nil, fmt.Errorf("no machine named %s", on)
		}
		return nil, fmt.Errorf("no linked worker can run %s (labels %v)", w.Name, w.Labels)
	}
	return best, nil
}

func missingLabels(want, have []string) []string {
	var out []string
	for _, label := range want {
		if !slices.Contains(have, label) {
			out = append(out, label)
		}
	}
	return out
}

// openOptions say where open runs a workspace that is not running yet.
type openOptions struct {
	// On is a worker the owner named, which also makes the workspace stay
	// there: it no longer has a home client.
	On string
	// Client runs it in the client's own folder, which makes the client its
	// home: the client asking for it, or its home when it returns there.
	Client *link
	// Prefer applies On or Client only when the workspace is not running;
	// otherwise a window attaches where it runs.
	Prefer bool
	// Note is the first prompt of a session started anew, to continue an
	// interrupted turn.
	Note string
	// awayFromHome places it on a worker even when its home client is
	// linked: that client could not start it.
	awayFromHome bool
	// raised: a machine refused the lease as older than one it had, and the
	// epoch was raised since.
	raised bool
}

// atHome is the link of w's home client when an open that names no machine
// should run w there: in that client's folder, where a return home would
// bring it anyway. A session continued without its owner (a failover, an
// update) never goes to a client.
func (s *Server) atHome(w cpstore.Workspace, o openOptions) *link {
	if w.HomeClient == "" || o.On != "" || o.Note != "" || o.awayFromHome {
		return nil
	}
	if home := s.linkOf(w.HomeClient); home != nil && home.placeable() {
		return home
	}
	return nil
}

// open makes workspace run: on its current holder when that is linked and
// o allows it, or else where o says or placement picks, under a new lease.
func (s *Server) open(ctx context.Context, name string, o openOptions) (WorkspaceStatus, error) {
	w, err := s.store.Workspace(ctx, name)
	if err != nil {
		return WorkspaceStatus{}, notFound(err, "workspace", name)
	}
	previous, _ := s.store.Lease(ctx, w.ID)
	if current := previous; current.Active() {
		holder := s.linkOf(current.Machine)
		there := o.Prefer || o.On == "" && o.Client == nil || o.Client != nil && holder == o.Client ||
			holder != nil && (o.On == holder.machine.Name || o.On == holder.machine.ID)
		if holder != nil && there {
			if current, err = s.waitPrepared(ctx, current); err != nil {
				return WorkspaceStatus{}, err
			}
			if current.Active() {
				return s.workspaceStatus(ctx, w)
			}
			// A restored lease was only the machine's to send what it had.
			if previous.Reason != cpstore.ReasonRestored {
				return WorkspaceStatus{}, fmt.Errorf("%s did not start on %s: %s", w.Name, holder.machine.Name, current.Reason)
			}
		} else if holder != nil {
			return WorkspaceStatus{}, wire.Errorf(wire.ReasonBusy, "%s runs on %s; stop it first", w.Name, holder.machine.Name)
		}
	}
	target := o.Client
	home := false
	if target == nil {
		target = s.atHome(w, o)
		home = target != nil
	}
	if target == nil {
		if target, err = s.place(ctx, w, o.On); err != nil {
			return WorkspaceStatus{}, err
		}
	} else if !target.placeable() || s.linkOf(target.machine.ID) != target {
		return WorkspaceStatus{}, fmt.Errorf("%s is not linked now", target.machine.Name)
	}
	// An active lease left on a machine that is not linked is taken over:
	// that machine stops the session when it links again (see reconcile).
	lease, err := s.store.Grant(ctx, w.ID, target.machine.ID, true, "owner")
	if err != nil {
		return WorkspaceStatus{}, err
	}
	fail := func(step string, err error) (WorkspaceStatus, error) {
		_ = s.store.SetLeaseState(context.WithoutCancel(ctx), w.ID, target.machine.ID, lease.Epoch, cpstore.LeaseReleased, step+": "+err.Error())
		if home { // a worker, then
			s.log.Printf("%s: %s on its home %s: %v", w.Name, step, target.machine.Name, err)
			o.awayFromHome = true
			return s.open(ctx, name, o)
		}
		return WorkspaceStatus{}, fmt.Errorf("%s on %s: %w", step, target.machine.Name, err)
	}
	paths, _ := s.store.WorkspacePaths(ctx, w.ID)
	from, err := s.latestCheckpoint(ctx, w.ID)
	if err != nil {
		return fail("read the latest checkpoint", err)
	}
	work, err := s.workFiles(ctx, w.ID)
	if err != nil {
		return fail("read the waiting work", err)
	}
	proof, err := s.store.LeaseProof(w.ID, target.machine.ID, lease.Epoch)
	if err != nil {
		return fail("prove the lease", err)
	}
	control := target.control.Load()
	var prepared wire.PrepareResult
	callCtx, cancel := context.WithTimeout(ctx, prepareTimeout)
	err = control.Call(callCtx, wire.MethodWorkspacePrepare, wire.PrepareParams{Workspace: w.ID, Epoch: lease.Epoch,
		Name: w.Name, Kind: w.Kind, Origin: w.Origin, Branch: w.Branch, CheckpointSeq: lease.CheckpointSeq,
		Path: paths[target.machine.ID], Checkpoint: from, Work: work, Proof: proof}, &prepared)
	cancel()
	if err != nil {
		if !o.raised {
			released := s.store.SetLeaseState(ctx, w.ID, target.machine.ID, lease.Epoch, cpstore.LeaseReleased, "older than the machine's last")
			if o.raised = released == nil && s.behind(ctx, lease, err); o.raised {
				return s.open(ctx, name, o)
			}
		}
		return fail("prepare the workspace", err)
	}
	if err = s.store.SetWorkspacePath(ctx, w.ID, target.machine.ID, prepared.Path); err != nil {
		return fail("record the workspace path", err)
	}
	seqs, latest, err := s.lastSeqs(ctx, w.ID)
	if err != nil {
		return fail("read the conversations", err)
	}
	session, err := s.sessionConfig(ctx, w.ID)
	if err != nil {
		return fail("read the session settings", err)
	}
	callCtx, cancel = context.WithTimeout(ctx, startTimeout)
	err = control.Call(callCtx, wire.MethodSessionStart, wire.StartParams{Workspace: w.ID, Epoch: lease.Epoch, Conversations: seqs,
		Conversation: latest, Note: o.Note, Session: session}, nil)
	cancel()
	if err != nil {
		return fail("start the session", err)
	}
	if err = s.store.SetLeaseState(ctx, w.ID, target.machine.ID, lease.Epoch, cpstore.LeaseRunning, ""); err != nil {
		return WorkspaceStatus{}, err
	}
	s.log.Printf("%s: runs on %s at epoch %d", w.Name, target.machine.Name, lease.Epoch)
	s.retell(w.ID, target)
	s.noteHome(ctx, w, previous, target, o, prepared.Folder)
	return s.workspaceStatus(ctx, w)
}

// noteHome keeps the workspace's home up to date after it started on
// target: a client running its own folder is its home; a worker the owner
// named means no home; and a workspace that left its home client for a
// worker, by failover or a window opened elsewhere, is away from it and
// returns there (see returnHome).
func (s *Server) noteHome(ctx context.Context, w cpstore.Workspace, previous cpstore.Lease, target *link, o openOptions, folder bool) {
	var err error
	switch {
	case target.machine.Role == cpstore.RoleClient && folder:
		err = s.store.SetHome(ctx, w.ID, target.machine.ID, "owner")
	case target.machine.Role == cpstore.RoleClient, o.On != "":
		// A client serving as a worker is named like one.
		if w.HomeClient != "" {
			err = s.store.SetHome(ctx, w.ID, "", "owner")
		}
	case w.HomeClient != "" && previous.Machine == w.HomeClient:
		err = s.store.SetAway(ctx, w.ID, w.HomeClient)
	}
	if err != nil {
		s.log.Printf("%s: record its home: %v", w.Name, err)
	}
}
