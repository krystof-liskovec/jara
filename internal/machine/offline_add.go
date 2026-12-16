package machine

import (
	"context"
	"fmt"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// offlineEpoch is the epoch a workspace added offline runs at: the first
// lease the control plane grants on it.
const offlineEpoch = 1

// addOffline adds a workspace while the control plane is unreachable: it
// gets its ID here, runs at offlineEpoch, and is told to the control plane
// at the next link.
func (s *sessions) addOffline(p wire.AddParams) (wire.AddResult, error) {
	if p.Name == "" {
		return wire.AddResult{}, fmt.Errorf("no name")
	}
	p.ID = cpstore.NewWorkspaceID()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.pending {
		if other.Name == p.Name {
			return wire.AddResult{}, fmt.Errorf("%s is already added on this client; it reaches the control plane at the next link", p.Name)
		}
	}
	s.pending[p.ID], s.epochs[p.ID] = p, offlineEpoch
	if err := s.save(); err != nil {
		return wire.AddResult{}, err
	}
	s.logger.Printf("workspace %s: added while offline as %s", p.Name, p.ID)
	return wire.AddResult{Workspace: p.ID, Name: p.Name, Epoch: offlineEpoch, Offline: true}, nil
}

// isPending says whether workspace waits to be told to the control plane.
func (s *sessions) isPending(workspace string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.pending[workspace]
	return ok
}

// registerPending tells the control plane, once linked, about each
// workspace added offline: it is added with its ID, the folder uploaded as
// its first checkpoint, and a session running on it continues.
func (s *sessions) registerPending(ctx context.Context, control *wire.Conn) {
	s.mu.Lock()
	pending := make([]wire.AddParams, 0, len(s.pending))
	for _, p := range s.pending {
		pending = append(pending, p)
	}
	s.mu.Unlock()
	for _, p := range pending {
		if err := s.register(ctx, control, p); err != nil {
			s.logger.Printf("workspace %s: tell the control plane about it: %v (at the next link)", p.Name, err)
			continue
		}
	}
}

func (s *sessions) register(ctx context.Context, control *wire.Conn, p wire.AddParams) error {
	f, ok := Folder(s.dir, p.ID)
	if !ok {
		return fmt.Errorf("its folder is no longer on this client")
	}
	var granted wire.AddResult
	if err := uiCall(s.dir, localRequest{Action: wire.UIAdd, Add: &p}, &granted); err != nil {
		return err
	}
	if err := upload(s.dir, checkpoint.Repo{Root: f.Path, GitDir: f.GitDir}, granted); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.pending, p.ID)
	running := s.held[p.ID] && s.started[p.ID]
	if running {
		s.offline[p.ID] = true
	}
	err := s.save()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if granted.Name != f.Name {
		list := folders(s.dir)
		f.Name = granted.Name
		list[f.Workspace] = f
		_ = writeFolders(s.dir, list)
		_ = leaveNotice(s.dir, fmt.Sprintf("%s, added while offline, is called %s on the control plane: the name was taken meanwhile.", p.Name, granted.Name))
	}
	s.logger.Printf("workspace %s: added while offline, now on the control plane", granted.Name)
	if !running {
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var result wire.ResumeResult
	if err = control.Call(callCtx, wire.MethodLeaseResume, wire.ResumeParams{Workspace: p.ID, Epoch: granted.Epoch}, &result); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.offline, p.ID)
	_ = s.save()
	s.mu.Unlock()
	return nil
}
