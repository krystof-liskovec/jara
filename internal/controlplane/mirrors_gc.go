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
		for workspace := range deleted {
			if _, err := s.purgeWorkspace(ctx, workspace); err != nil {
				s.log.Printf("remove what the deleted workspace %s kept: %v", workspace, err)
			}
		}
		for _, workspace := range s.mirrorList() {
			if ctx.Err() != nil {
				return
			}
			if deleted[workspace] {
				continue
			}
			s.configureMirror(workspace)
			if _, err := s.collectMirror(ctx, workspace, false); err != nil {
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

// configureMirror brings a mirror created before to the settings new ones
// get: receive.unpackLimit 1 keeps each push as one pack, where Git would
// explode a small one into loose objects, a file each, until the next gc.
func (s *Server) configureMirror(workspace string) {
	dir := filepath.Join(s.home, "mirrors", workspace+".git")
	if v, _ := gitOutput(dir, "config", "--get", "receive.unpackLimit"); v == "1" {
		return
	}
	if out, err := exec.Command("git", "-C", dir, "config", "receive.unpackLimit", "1").CombinedOutput(); err != nil {
		s.log.Printf("configure the mirror of %s: %v: %s", workspace, err, out)
	}
}

// packLimit is how many packs a mirror collects before a push rolls the
// small ones together (git repack --geometric), as git gc --auto would.
const packLimit = 50

// consolidating holds the mirrors being repacked.
var consolidating sync.Map

// consolidatePacks rolls a mirror's small packs together when it has more
// than packLimit, waiting for the Git streams on it to end. It prunes
// nothing, unlike collectMirror.
func (s *Server) consolidatePacks(ctx context.Context, workspace, dir string) {
	packs, _ := filepath.Glob(filepath.Join(dir, "objects", "pack", "*.pack"))
	if len(packs) <= packLimit {
		return
	}
	if _, busy := consolidating.LoadOrStore(dir, true); busy {
		return
	}
	defer consolidating.Delete(dir)
	lock := s.mirrorLock(workspace)
	lock.Lock()
	defer lock.Unlock()
	if _, err := os.Stat(dir); err != nil || ctx.Err() != nil {
		return // removed with its workspace, or stopping
	}
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "repack", "-d", "-q", "--geometric=2")
	if out, err := cmd.CombinedOutput(); err != nil {
		s.log.Printf("repack the mirror of %s: %v: %s", workspace, err, out)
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

// purgeWorkspace removes what a deleted workspace kept: its mirror, and
// its conversations, checkpoints, waiting work and MCP servers in the
// store; nothing can bring the workspace back. A branch of it has its own
// copy of the checkpoint it started from. It says what went, "" if nothing.
func (s *Server) purgeWorkspace(ctx context.Context, workspace string) (string, error) {
	lock := s.mirrorLock(workspace)
	lock.Lock()
	defer lock.Unlock()
	dir := filepath.Join(s.home, "mirrors", workspace+".git")
	size := dirSize(dir)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	n, err := s.store.PurgeWorkspace(ctx, workspace)
	var parts []string
	if size > 0 {
		parts = append(parts, "its mirror ("+humanSize(size)+")")
	}
	if n > 0 {
		parts = append(parts, fmt.Sprintf("%d conversation(s)", n))
	}
	note := strings.Join(parts, " and ")
	if note != "" {
		s.log.Printf("removed %s of the deleted workspace %s", note, workspace)
	}
	return note, err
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

// collectAdmin is jara-cp gc [WORKSPACE]: it collects the mirrors now.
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
	var lines []string
	if r.Key == "" {
		for id := range s.deletedWorkspaces(ctx) {
			note, err := s.purgeWorkspace(ctx, id)
			if err != nil {
				note = "failed: " + err.Error()
			}
			if note != "" {
				lines = append(lines, id+" (deleted): removed "+note)
			}
		}
	}
	for _, id := range list {
		name := names[id]
		if name == "" {
			continue // deleted
		}
		note, err := s.collectMirror(ctx, id, true)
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
