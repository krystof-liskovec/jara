package machine

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/wire"
)

// localWindow carries a window while this client is not linked: on the
// workspace's session here, which an open starts offline when none runs.
// Its events and checkpoints wait for the link (see resumeOffline).
func (s *sessions) localWindow(ctx context.Context, r localRequest, conn net.Conn) error {
	if s.host == nil {
		return fmt.Errorf("this client is not linked to the control plane now")
	}
	f, ok := Folder(s.dir, r.Workspace)
	if !ok {
		return fmt.Errorf("this client is not linked to the control plane now, and has no folder for %s", r.Workspace)
	}
	if !s.runningHere(f.Workspace) {
		if !r.Open {
			return fmt.Errorf("%s does not run on this client, which is not linked to the control plane now", f.Name)
		}
		if err := s.startOffline(ctx, f); err != nil {
			return err
		}
	}
	return s.host.Attach(ctx, f.Workspace, conn)
}

// runningHere says whether this machine holds workspace's lease and its
// session runs.
func (s *sessions) runningHere(workspace string) bool {
	s.mu.Lock()
	held := s.held[workspace] && s.started[workspace]
	s.mu.Unlock()
	return held && s.host.State(workspace) != wire.StateEnded
}

// startOffline starts f's session without the control plane, at the last
// epoch this client held: the control plane continues it if nobody took
// the workspace since, and otherwise keeps its events as forks.
func (s *sessions) startOffline(ctx context.Context, f Added) error {
	s.mu.Lock()
	epoch := s.epochs[f.Workspace]
	s.mu.Unlock()
	if epoch == 0 {
		return fmt.Errorf("%s never ran on this client; open it once while linked to the control plane", f.Name)
	}
	if err := journal.Begin(journal.Root(), f.Workspace, epoch, nil); err != nil {
		return err
	}
	s.cp.adopt(f.Workspace, epoch, checkpoint.Repo{Root: f.Path, GitDir: f.GitDir})
	s.mu.Lock()
	s.held[f.Workspace], s.offline[f.Workspace] = true, true
	delete(s.ended, f.Workspace)
	err := s.save()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.logger.Printf("workspace %s: starting offline at epoch %d", f.Name, epoch)
	p := wire.StartParams{Workspace: f.Workspace, Epoch: epoch, Conversation: latestConversation(f.Workspace)}
	if err = s.host.Start(ctx, p); err != nil {
		return err
	}
	s.mu.Lock()
	s.started[f.Workspace] = true
	s.mu.Unlock()
	return nil
}

// latestConversation is the conversation journaled last for workspace here.
func latestConversation(workspace string) string {
	files, _ := filepath.Glob(filepath.Join(journal.Root(), workspace, "*.jsonl"))
	latest, at := "", time.Time{}
	for _, file := range files {
		if info, err := os.Stat(file); err == nil && info.ModTime().After(at) {
			latest, at = strings.TrimSuffix(filepath.Base(file), ".jsonl"), info.ModTime()
		}
	}
	return latest
}

// resumeOffline asks the control plane, on a new link, about each session
// kept or started offline: one whose lease nobody took continues; another
// stops, and its events, refused, become forks (see shipOnce). It returns
// the leases that continue, which reconcile keeps.
func (s *sessions) resumeOffline(ctx context.Context, control *wire.Conn) map[string]int64 {
	s.mu.Lock()
	pending := map[string]int64{}
	kept := map[string]int64{}
	for workspace := range s.offline {
		if _, added := s.pending[workspace]; s.held[workspace] && !added {
			pending[workspace] = s.epochs[workspace]
		}
	}
	// Added offline: unknown to the control plane until registerPending.
	for workspace := range s.pending {
		if s.held[workspace] {
			kept[workspace] = s.epochs[workspace]
		}
	}
	s.mu.Unlock()
	for workspace, epoch := range pending {
		var result wire.ResumeResult
		callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := control.Call(callCtx, wire.MethodLeaseResume, wire.ResumeParams{Workspace: workspace, Epoch: epoch}, &result)
		cancel()
		if err != nil {
			s.logger.Printf("workspace %s: resume the offline session: %v", workspace, err)
			kept[workspace] = epoch // asked again on the next link
			continue
		}
		s.mu.Lock()
		delete(s.offline, workspace)
		_ = s.save()
		s.mu.Unlock()
		if result.Continue {
			s.logger.Printf("workspace %s: the session started offline continues at epoch %d", workspace, epoch)
			kept[workspace] = epoch
			continue
		}
		s.logger.Printf("workspace %s: moved on to epoch %d while this client was offline; stopping the session here, its conversations become forks",
			workspace, result.Epoch)
	}
	return kept
}
