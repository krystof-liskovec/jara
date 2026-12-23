package controlplane

import (
	"context"
	"fmt"
	"strings"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// SiblingChanges is what a sibling has that a workspace may take over with
// /bring: everything since the commit both share, committed or not.
type SiblingChanges struct {
	Sibling
	Base    string `json:"base"`              // the commit both share
	Patch   []byte `json:"patch,omitempty"`   // from Base to the sibling's files
	At      int64  `json:"at"`                // when its files were recorded
	Working bool   `json:"working,omitempty"` // a turn runs there now
}

// bringLimit is the largest patch carried over.
const bringLimit = 16 << 20

// siblingChanges reads the latest checkpoint of the sibling of workspace
// named by name, or by its machine when that has only one.
func (s *Server) siblingChanges(ctx context.Context, workspace, name string) (*SiblingChanges, error) {
	w, err := s.store.Workspace(ctx, workspace)
	if err != nil {
		return nil, notFound(err, "workspace", workspace)
	}
	all, err := s.siblings(ctx)
	if err != nil {
		return nil, err
	}
	sibling, err := chooseSibling(all[w.ID], w.Name, name)
	if err != nil {
		return nil, err
	}
	base, theirs, err := s.siblingBase(ctx, w, sibling)
	if err != nil {
		return nil, err
	}
	both := []string{w.ID, sibling.ID}
	changes := &SiblingChanges{Sibling: sibling, Base: base, At: theirs.CreatedAt, Working: s.siblingWorking(ctx, sibling.ID)}
	// diff-tree: the owner's diff settings and drivers do not apply.
	patch, err := s.readMirrors(ctx, both, "diff-tree", "-r", "-p", "--binary", changes.Base, theirs.Tree)
	if err != nil {
		return nil, fmt.Errorf("read the changes of %s: %w", sibling.Name, err)
	}
	if len(patch) > bringLimit {
		return nil, fmt.Errorf("the changes of %s are too large to carry over (%d MiB); merge them with Git instead", sibling.Name, len(patch)>>20)
	}
	changes.Patch = []byte(patch)
	return changes, nil
}

// siblingBase is the commit w and sibling share, by their latest
// checkpoints, and the sibling's checkpoint.
func (s *Server) siblingBase(ctx context.Context, w cpstore.Workspace, sibling Sibling) (string, cpstore.Checkpoint, error) {
	mine, err := s.store.LatestCheckpoint(ctx, w.ID)
	if err != nil {
		return "", mine, notFound(err, "checkpoint of", w.Name)
	}
	theirs, err := s.store.LatestCheckpoint(ctx, sibling.ID)
	if err != nil {
		return "", theirs, notFound(err, "checkpoint of", sibling.Name)
	}
	out, err := s.readMirrors(ctx, []string{w.ID, sibling.ID}, "merge-base", mine.Head, theirs.Head)
	if err == errMirrorBusy {
		return "", theirs, fmt.Errorf("%v; try again in a moment", err)
	}
	if err != nil {
		return "", theirs, fmt.Errorf("%s and %s share no commit", w.Name, sibling.Name)
	}
	return strings.TrimSpace(out), theirs, nil
}

// siblingWorking says whether a turn runs in the workspace now.
func (s *Server) siblingWorking(ctx context.Context, workspace string) bool {
	s.mu.Lock()
	busy := s.sessions[workspace].State == wire.StateBusy
	s.mu.Unlock()
	lease, err := s.store.Lease(ctx, workspace)
	return busy && err == nil && lease.Active()
}

func chooseSibling(siblings []Sibling, workspace, name string) (Sibling, error) {
	var there []Sibling
	for _, b := range siblings {
		if b.Name == name {
			return b, nil
		}
		if b.Machine == name {
			there = append(there, b)
		}
	}
	switch {
	case len(there) == 1:
		return there[0], nil
	case len(there) > 1:
		var names []string
		for _, b := range there {
			names = append(names, b.Name)
		}
		return Sibling{}, fmt.Errorf("%s has several workspaces of this repository: %s", name, strings.Join(names, ", "))
	}
	return Sibling{}, fmt.Errorf("%s has no other workspace of its repository called %s", workspace, name)
}

// siblingAdmin answers siblings, and sibling-changes TARGET with NAME.
func (s *Server) siblingAdmin(ctx context.Context, r AdminRequest, a *AdminAnswer) (err error) {
	if r.Command == "sibling-changes" {
		a.Changes, err = s.siblingChanges(ctx, r.Target, r.Name)
		return err
	}
	a.Siblings, err = s.siblings(ctx)
	return err
}
