package machine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/nativestate"
)

// On a worker a workspace's copies are caches: once its lease has been
// gone for evictAfter, and the control plane acknowledged its journal, the
// worker deletes its checkout, native files, journal and records; the
// control plane restores them on the next placement. A client's folders
// are its owner's, so a client never does. On every machine, a journal of
// a workspace not held here, acknowledged and quiet for evictAfter, is
// emptied (journal.Compact).
var (
	evictAfter    = 7 * 24 * time.Hour
	sweepInterval = time.Hour
)

// Evicter is a Host that can delete a workspace's checkout here.
type Evicter interface {
	// Evict moves the checkout and its record out of the way, so the next
	// Prepare starts over, and returns the path to delete ("" for none).
	Evict(workspace string) (string, error)
}

// housekeep sweeps now and then every sweepInterval until ctx ends.
func (s *sessions) housekeep(ctx context.Context) {
	for {
		s.sweep(time.Now())
		select {
		case <-ctx.Done():
			return
		case <-time.After(sweepInterval):
		}
	}
}

// sweep compacts the journals of the workspaces not held here, and on a
// worker evicts those whose lease ended evictAfter before now.
func (s *sessions) sweep(now time.Time) {
	root := journal.Root()
	s.mu.Lock()
	var idle, old []string
	for workspace := range s.epochs {
		if s.held[workspace] {
			continue
		}
		idle = append(idle, workspace)
		if at := s.ended[workspace]; at > 0 && now.Sub(time.Unix(at, 0)) >= evictAfter {
			old = append(old, workspace)
		}
	}
	s.mu.Unlock()
	for _, workspace := range idle {
		s.mu.Lock()
		var err error
		if !s.held[workspace] { // a session may have started meanwhile
			err = journal.Compact(root, workspace, evictAfter)
		}
		s.mu.Unlock()
		if err != nil {
			s.logger.Printf("workspace %s: compact the journal: %v", workspace, err)
		}
	}
	if !s.worker {
		return
	}
	for _, workspace := range old {
		if err := s.evict(workspace); err != nil {
			s.logger.Printf("workspace %s: delete the copy here: %v", workspace, err)
		}
	}
}

// evict deletes a worker's copy of workspace, unless it is held again or
// its journal still has events to send.
func (s *sessions) evict(workspace string) error {
	evicter, ok := s.host.(Evicter)
	if !ok || !s.worker || !journal.Settled(journal.Root(), workspace) {
		return nil
	}
	s.mu.Lock()
	if s.held[workspace] {
		s.mu.Unlock()
		return nil
	}
	trash, err := evicter.Evict(workspace)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	sp, native := s.cp.forget(workspace)
	err = journal.Remove(journal.Root(), workspace)
	schedules, crunch := WorkPaths(workspace)
	for _, path := range []string{schedules, crunch} {
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) && err == nil {
			err = removeErr
		}
	}
	s.ended[workspace] = 0 // evicted
	if saveErr := s.save(); err == nil {
		err = saveErr
	}
	s.mu.Unlock()
	if trash != "" {
		if removeErr := os.RemoveAll(trash); err == nil {
			err = removeErr
		}
	}
	if sp != nil && native != nil {
		s.cp.removeNative(sp.Root, native)
	}
	if err == nil {
		s.logger.Printf("workspace %s: deleted the copy here, unused for %s; the control plane restores it when it runs here again", workspace, evictAfter)
	}
	return err
}

// forget drops workspace's records: its space, waiting work sent and
// native state, which it returns.
func (c *checkpointer) forget(workspace string) (*space, *nativestate.State) {
	if c == nil {
		return nil, nil
	}
	c.mu.Lock()
	sp := c.spaces[workspace]
	delete(c.spaces, workspace)
	delete(c.workSent, workspace)
	c.save()
	c.mu.Unlock()
	path := c.nativePath(workspace)
	if _, err := os.Stat(path); err != nil {
		return sp, nil
	}
	native := nativestate.Load(path)
	_ = os.Remove(path)
	return sp, native
}

// removeNative deletes an evicted workspace's native files, kept at root,
// but none another workspace here also has.
func (c *checkpointer) removeNative(root string, native *nativestate.State) {
	shared := map[string]bool{}
	others, _ := filepath.Glob(filepath.Join(c.dir, "native", "*.json"))
	for _, other := range others {
		workspace := strings.TrimSuffix(filepath.Base(other), ".json")
		c.mu.Lock()
		sp := c.spaces[workspace]
		c.mu.Unlock()
		otherRoot := ""
		if sp != nil {
			otherRoot = sp.Root
		}
		for backend := range nativestate.Load(other).Local(otherRoot) {
			shared[backend] = true
		}
	}
	dirs := map[string]bool{}
	for backend, path := range native.Local(root) {
		if shared[backend] {
			continue
		}
		if err := os.Remove(path); err == nil {
			dirs[filepath.Dir(path)] = true
		}
	}
	for dir := range dirs {
		_ = os.Remove(dir) // when empty
	}
}
