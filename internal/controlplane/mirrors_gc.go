package controlplane

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
)

// Mirror maintenance: the loop looks every mirrorLoopInterval and, at most
// every mirrorGCInterval per mirror, thins the workspace's checkpoints and
// has Git pack the mirror (deltas across checkpoints) and drop what no ref
// reaches. A mirror whose checkpoints did not change since is left alone.
const (
	mirrorLoopInterval = 6 * time.Hour
	mirrorGCInterval   = 7 * 24 * time.Hour
	// mirrorGCFile, in a mirror, holds when it was last collected and the
	// newest checkpoint it had then.
	mirrorGCFile = "jara-gc"
)

// mirrorLock is the workspace's mirror lock: Git streams share it, garbage
// collection holds it alone, as Git may not prune under a running push.
func (s *Server) mirrorLock(workspace string) *sync.RWMutex {
	l, _ := s.mirrorLocks.LoadOrStore(workspace, &sync.RWMutex{})
	return l.(*sync.RWMutex)
}

func (s *Server) mirrorLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute): // after the start's work
		}
		deleted := s.deletedWorkspaces(ctx)
		for _, workspace := range s.mirrorList() {
			if ctx.Err() != nil {
				return
			}
			var err error
			if deleted[workspace] {
				err = s.removeMirror(ctx, workspace)
			} else {
				_, err = s.collectMirror(ctx, workspace, false)
			}
			if err != nil {
				s.log.Printf("maintain the mirror of %s: %v", workspace, err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(mirrorLoopInterval - time.Minute):
		}
	}
}

// mirrorList names the workspaces that have a mirror.
func (s *Server) mirrorList() []string {
	entries, _ := os.ReadDir(filepath.Join(s.home, "mirrors"))
	var list []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".git"); ok && e.IsDir() && cpstore.ConversationIDOK(name) {
			list = append(list, name)
		}
	}
	return list
}

func (s *Server) deletedWorkspaces(ctx context.Context) map[string]bool {
	ids, err := s.store.DeletedWorkspaces(ctx)
	if err != nil {
		s.log.Printf("list the deleted workspaces: %v", err)
	}
	deleted := map[string]bool{}
	for _, id := range ids {
		deleted[id] = true
	}
	return deleted
}

// removeMirror removes a deleted workspace's mirror and forgets its
// checkpoints; nothing can bring the workspace back. A branch of it has
// its own copy of the checkpoint it started from.
func (s *Server) removeMirror(ctx context.Context, workspace string) error {
	lock := s.mirrorLock(workspace)
	lock.Lock()
	defer lock.Unlock()
	dir := filepath.Join(s.home, "mirrors", workspace+".git")
	size := dirSize(dir)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := s.store.ForgetCheckpoints(ctx, workspace); err != nil {
		return err
	}
	if size > 0 {
		s.log.Printf("removed the mirror of the deleted workspace %s (%s)", workspace, humanSize(size))
	}
	return nil
}

// collectMirror thins the workspace's checkpoints and collects its mirror's
// garbage when due (or now), saying what it did.
func (s *Server) collectMirror(ctx context.Context, workspace string, now bool) (string, error) {
	dir := filepath.Join(s.home, "mirrors", workspace+".git")
	refs, err := s.store.ThinCheckpoints(ctx, workspace)
	if err != nil {
		return "", err
	}
	newest := ""
	if list, err := s.store.Checkpoints(ctx, workspace, 1); err == nil && len(list) > 0 {
		newest = strconv.FormatInt(list[0].Seq, 10)
	}
	data, _ := os.ReadFile(filepath.Join(dir, mirrorGCFile))
	lastAt, lastSeq, _ := strings.Cut(strings.TrimSpace(string(data)), " ")
	at, _ := strconv.ParseInt(lastAt, 10, 64)
	due := len(refs) > 0 || newest != lastSeq
	if !now && (!due || time.Since(time.Unix(at, 0)) < mirrorGCInterval) {
		return "", nil
	}

	lock := s.mirrorLock(workspace)
	lock.Lock()
	defer lock.Unlock()
	before := dirSize(dir)
	if len(refs) > 0 {
		var stdin strings.Builder
		for _, ref := range refs {
			fmt.Fprintf(&stdin, "delete %s\n", ref)
		}
		cmd := exec.CommandContext(ctx, "git", "-C", dir, "update-ref", "--stdin")
		cmd.Stdin = strings.NewReader(stdin.String())
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("delete %d old checkpoint refs: %v: %s", len(refs), err, out)
		}
	}
	// No push runs (the lock), so nothing new can be pruned by mistake.
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "-c", "gc.reflogExpire=now", "-c", "gc.reflogExpireUnreachable=now",
		"gc", "--quiet", "--prune=now")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("git gc: %v: %s", err, out)
	}
	after := dirSize(dir)
	stamp := fmt.Sprintf("%d %s\n", time.Now().Unix(), newest)
	if err = os.WriteFile(filepath.Join(dir, mirrorGCFile), []byte(stamp), 0600); err != nil {
		return "", err
	}
	note := fmt.Sprintf("%s → %s", humanSize(before), humanSize(after))
	if len(refs) > 0 {
		note += fmt.Sprintf(", %d old checkpoint(s) thinned", len(refs))
	}
	s.log.Printf("collected the mirror of %s: %s", workspace, note)
	return note, nil
}

// collectAdmin is jara cp gc [WORKSPACE]: it collects the mirrors now.
func (s *Server) collectAdmin(ctx context.Context, r AdminRequest, a *AdminAnswer) error {
	list := s.mirrorList()
	if r.Key != "" {
		w, err := s.store.Workspace(ctx, r.Key)
		if err != nil {
			return fmt.Errorf("workspace %s: %w", r.Key, err)
		}
		if !slices.Contains(list, w.ID) {
			a.Value = w.Name + " has no mirror yet."
			return nil
		}
		list = []string{w.ID}
	}
	names := map[string]string{}
	if all, err := s.store.Workspaces(ctx); err == nil {
		for _, w := range all {
			names[w.ID] = w.Name
		}
	}
	deleted := s.deletedWorkspaces(ctx)
	var lines []string
	for _, id := range list {
		name, note := names[id], ""
		var err error
		if deleted[id] {
			name, note = id+" (deleted)", "removed, "+humanSize(dirSize(filepath.Join(s.home, "mirrors", id+".git")))
			err = s.removeMirror(ctx, id)
		} else {
			note, err = s.collectMirror(ctx, id, true)
		}
		if err != nil {
			note = "failed: " + err.Error()
		}
		lines = append(lines, name+": "+note)
	}
	if len(lines) == 0 {
		lines = append(lines, "No mirrors yet.")
	}
	a.Value = strings.Join(lines, "\n")
	return nil
}

// dirSize is the disk space dir's files take.
func dirSize(dir string) int64 {
	var size int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				if st, ok := info.Sys().(*syscall.Stat_t); ok {
					size += st.Blocks * 512
				} else {
					size += info.Size()
				}
			}
		}
		return nil
	})
	return size
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
