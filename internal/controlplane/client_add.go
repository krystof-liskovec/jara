package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// addWorkspace creates a workspace a client adds and lends the client its
// lease, so it can push the first checkpoint. Adding again a workspace
// that the same client began but never finished continues it.
func (s *Server) addWorkspace(ctx context.Context, l *link, p *wire.AddParams) (wire.AddResult, error) {
	if p == nil {
		return wire.AddResult{}, fmt.Errorf("nothing to add")
	}
	if p.ID != "" {
		// Added offline: told again after a link that broke, it continues.
		if w, err := s.store.Workspace(ctx, p.ID); err == nil {
			if w.ID != p.ID || !s.unfinished(ctx, w, l) {
				return wire.AddResult{}, fmt.Errorf("workspace %s exists", p.ID)
			}
			if lease, err := s.store.Lease(ctx, w.ID); err == nil && lease.Machine == l.machine.ID {
				return wire.AddResult{Workspace: w.ID, Name: w.Name, Epoch: lease.Epoch}, nil
			}
		}
	}
	w, err := s.store.CreateWorkspace(ctx, cpstore.Workspace{ID: p.ID, Name: p.Name, Kind: p.Kind, Origin: p.Origin, Branch: p.Branch,
		HomeClient: l.machine.ID, Labels: p.Labels}, l.machine.Name)
	if errors.Is(err, cpstore.ErrExists) && p.ID != "" {
		// Someone took the name while the client was offline: it gets the next.
		var name string
		if name, err = s.freeName(ctx, p.Name); err == nil {
			w, err = s.store.CreateWorkspace(ctx, cpstore.Workspace{ID: p.ID, Name: name, Kind: p.Kind, Origin: p.Origin, Branch: p.Branch,
				HomeClient: l.machine.ID, Labels: p.Labels}, l.machine.Name)
		}
	} else if errors.Is(err, cpstore.ErrExists) {
		if w, err = s.store.Workspace(ctx, p.Name); err == nil && !s.unfinished(ctx, w, l) {
			err = fmt.Errorf("a workspace named %s already exists", p.Name)
		}
	}
	if err != nil {
		return wire.AddResult{}, err
	}
	lease, err := s.store.Grant(ctx, w.ID, l.machine.ID, false, l.machine.Name)
	if err != nil {
		return wire.AddResult{}, err
	}
	if err = s.store.SetLeaseState(ctx, w.ID, l.machine.ID, lease.Epoch, cpstore.LeaseRunning, ""); err != nil {
		return wire.AddResult{}, err
	}
	s.log.Printf("%s: adding workspace %s (%s)", l.machine.Name, w.Name, w.Kind)
	return wire.AddResult{Workspace: w.ID, Name: w.Name, Epoch: lease.Epoch}, nil
}

// unfinished says whether w is one the client began adding: its own, with
// no checkpoint yet.
func (s *Server) unfinished(ctx context.Context, w cpstore.Workspace, l *link) bool {
	if w.HomeClient != l.machine.ID {
		return false
	}
	_, err := s.store.LatestCheckpoint(ctx, w.ID)
	return errors.Is(err, cpstore.ErrNotFound)
}

// finishAdd records the client's first checkpoint and ends its lease, or
// only ends it (release).
func (s *Server) finishAdd(ctx context.Context, l *link, p *wire.CheckpointParams, release bool) (any, error) {
	if p == nil {
		return nil, fmt.Errorf("no checkpoint")
	}
	var result any = struct{}{}
	if !release {
		params, _ := json.Marshal(p)
		var err error
		if result, err = s.commitCheckpoint(ctx, l, params); err != nil {
			return nil, err
		}
	}
	err := s.store.SetLeaseState(ctx, p.Workspace, l.machine.ID, p.Epoch, cpstore.LeaseReleased, "added by "+l.machine.Name)
	if errors.Is(err, cpstore.ErrStaleEpoch) {
		return nil, wire.Errorf(wire.ReasonStaleEpoch, "the lease moved on")
	}
	return result, err
}

// serveClientAdd answers the add, commit and release ui actions.
func (s *Server) serveClientAdd(ctx context.Context, l *link, in *wire.Incoming, h wire.UIHeader) {
	var answer any
	var err error
	switch h.Action {
	case wire.UIAdd:
		answer, err = s.addWorkspace(ctx, l, h.Add)
	case wire.UICommit, wire.UIRelease:
		answer, err = s.finishAdd(ctx, l, h.Checkpoint, h.Action == wire.UIRelease)
	}
	if err != nil {
		in.Refuse(err)
		return
	}
	if in.Accept() == nil {
		_ = wire.WriteJSONLine(in, answer)
	}
	in.Close()
}
