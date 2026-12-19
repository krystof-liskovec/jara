package controlplane

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

	"krystof.liskovec/jara/internal/cpstore"
)

// branchWorkspace makes a new workspace from parent's latest checkpoint, on
// a branch of its own (jara/NAME): a worktree that runs beside parent, with
// its own lease and conversations. name "" takes PARENT-2, PARENT-3, ….
func (s *Server) branchWorkspace(ctx context.Context, parentName, name string) (cpstore.Workspace, error) {
	parent, err := s.store.Workspace(ctx, parentName)
	if err != nil {
		return cpstore.Workspace{}, notFound(err, "workspace", parentName)
	}
	from, err := s.store.LatestCheckpoint(ctx, parent.ID)
	if errors.Is(err, cpstore.ErrNotFound) {
		return cpstore.Workspace{}, fmt.Errorf("%s has no checkpoint to branch from yet: start it once first", parent.Name)
	}
	if err != nil {
		return cpstore.Workspace{}, err
	}
	if name == "" {
		if name, err = s.freeName(ctx, parent.Name); err != nil {
			return cpstore.Workspace{}, err
		}
	}
	w, err := s.store.CreateWorkspace(ctx, cpstore.Workspace{Name: name, Kind: parent.Kind, Origin: parent.Origin,
		Branch: "jara/" + name, Labels: parent.Labels}, "owner")
	if err != nil {
		return w, err
	}
	seed := func() error {
		parentMirror, err := s.mirror(parent.ID)
		if err != nil {
			return err
		}
		mirror, err := s.mirror(w.ID)
		if err != nil {
			return err
		}
		ref := "refs/jara/" + w.ID + "/checkpoints/0-branched"
		if out, err := exec.CommandContext(ctx, "git", "-C", mirror, "fetch", "--quiet", "--no-tags", parentMirror,
			"+"+from.Ref+":"+ref).CombinedOutput(); err != nil {
			return fmt.Errorf("copy the checkpoint: %v: %s", err, out)
		}
		return s.store.SeedCheckpoint(ctx, cpstore.Checkpoint{Workspace: w.ID, Machine: from.Machine, Kind: cpstore.CheckpointFinal,
			Ref: ref, Commit: from.Commit, Tree: from.Tree, Branch: w.Branch, Head: from.Head}, "owner")
	}
	if err = seed(); err != nil {
		if s.store.DeleteWorkspace(ctx, w.ID, "owner") == nil {
			_, _ = s.purgeWorkspace(ctx, w.ID)
		}
		return cpstore.Workspace{}, err
	}
	s.log.Printf("branched %s from %s at checkpoint %d, on %s", w.Name, parent.Name, from.Seq, w.Branch)
	return w, nil
}

// freeName is the first of NAME-2, NAME-3, … that no workspace has.
func (s *Server) freeName(ctx context.Context, name string) (string, error) {
	for n := 2; n < 1000; n++ {
		candidate := fmt.Sprintf("%s-%d", name, n)
		if _, err := s.store.Workspace(ctx, candidate); errors.Is(err, cpstore.ErrNotFound) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("no free name after %s", name)
}
