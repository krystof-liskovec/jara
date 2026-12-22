package machine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/wire"
)

// checkpointInterval is how often a running session's work is recorded:
// during a turn, and between turns when files changed. Tests shorten it.
var checkpointInterval = 20 * time.Second

// checkpointer records the workspaces this machine holds on the control
// plane: the working tree as a commit in the workspace's mirror, and the
// conversations' native agent sessions.
type checkpointer struct {
	dir     string
	logger  *log.Logger
	link    *atomic.Pointer[wire.Session]
	control atomic.Pointer[wire.Conn]
	// compress: the control plane reads compressed native uploads.
	compress atomic.Bool
	// pieces: the control plane takes and sends large native files in pieces.
	pieces  atomic.Bool
	mu      sync.Mutex
	spaces  map[string]*space
	visible bool // set work aside on a branch the user sees (a client)
	// asides are the branches work was set aside on since the workspace's
	// windows were last told (asideNotice).
	asides map[string][]string
	// workSent is each workspace's waiting work as last sent; workSyncing
	// keeps one round of sending at a time.
	workSent    map[string]string
	workSyncing sync.Mutex
}

// space is one held workspace.
type space struct {
	mu     sync.Mutex          // one checkpoint at a time
	Root   string              `json:"root"`
	GitDir string              `json:"git_dir,omitempty"` // a copied folder's, outside it
	Epoch  int64               `json:"epoch"`
	Last   checkpoint.Snapshot `json:"last"`
	Seq    int64               `json:"seq,omitempty"` // the checkpoint Last is
	lastAt time.Time
	busy   bool
	mark   int64 // the journal's size at the last turn checkpoint
	// idle is how long an idle session waits between checkpoints of its
	// files while they stay the same; zero is checkpointInterval.
	idle time.Duration
}

func spacesPath(dir string) string { return filepath.Join(dir, "spaces.json") }

func (sp *space) repo() checkpoint.Repo { return checkpoint.Repo{Root: sp.Root, GitDir: sp.GitDir} }

func newCheckpointer(dir string, link *atomic.Pointer[wire.Session], logger *log.Logger) *checkpointer {
	c := &checkpointer{dir: dir, logger: logger, link: link, spaces: map[string]*space{}, workSent: map[string]string{}, asides: map[string][]string{}}
	if data, err := os.ReadFile(spacesPath(dir)); err == nil {
		_ = json.Unmarshal(data, &c.spaces)
	}
	for w, sp := range c.spaces {
		sp.lastAt, sp.mark = time.Now(), journal.Size(journal.Root(), w)
	}
	return c
}

// save writes the spaces; the caller holds c.mu.
func (c *checkpointer) save() {
	if err := fsutil.WriteJSON(spacesPath(c.dir), c.spaces); err != nil {
		c.logger.Printf("record the workspaces: %v", err)
	}
}

func (c *checkpointer) space(workspace string, epoch int64) *space {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sp := c.spaces[workspace]; sp != nil && sp.Epoch == epoch {
		return sp
	}
	return nil
}

func (c *checkpointer) nativePath(workspace string) string {
	return filepath.Join(c.dir, "native", workspace+".json")
}

// prepare continues workspace at root from the checkpoint the control plane
// gave, setting aside work here that it would lose, and installs the
// conversations' native sessions.
func (c *checkpointer) prepare(ctx context.Context, p wire.PrepareParams, repo checkpoint.Repo) error {
	root := repo.Root
	c.mu.Lock()
	var handedOver checkpoint.Snapshot // the last checkpoint the control plane took from here
	if prev := c.spaces[p.Workspace]; prev != nil && prev.Root == root &&
		(p.Checkpoint == nil || p.Checkpoint.Seq >= prev.Seq) { // else it lost that one
		handedOver = prev.Last
	}
	c.mu.Unlock()
	if first := uploadedFrom(c.dir, p.Workspace, root); p.Checkpoint != nil && first.Commit == p.Checkpoint.Commit {
		handedOver = first // no session ran since the folder was added
	}
	sp := &space{Root: root, GitDir: repo.GitDir, Epoch: p.Epoch, lastAt: time.Now(), mark: journal.Size(journal.Root(), p.Workspace)}
	if from := p.Checkpoint; from != nil {
		if err := fetchCheckpoint(repo, p.Workspace, p.Epoch, from.Ref); err != nil {
			return fmt.Errorf("fetch checkpoint %d: %w", from.Seq, err)
		}
		snapshot := checkpoint.Snapshot{Commit: from.Commit, Tree: from.Tree, Head: from.Head, Branch: from.Branch}
		snapshot.Index = repo.IndexOf(snapshot)
		now, err := repo.Look() // once, for both checks
		if err != nil {
			return err
		}
		// In a user's folder, when nobody changed anything elsewhere since
		// its last checkpoint, or it has all of that and more, what differs
		// is the user's work outside Jara. The next checkpoint records it.
		unmoved := handedOver.Commit != "" && handedOver.Commit == snapshot.Commit
		ahead := unmoved || !now.Same(handedOver) && repo.Ahead(snapshot, now)
		switch {
		case repo.MatchesNow(snapshot, now):
		case c.visible && ahead:
			c.logger.Printf("workspace %s: the folder went on from checkpoint %d; left as it is", p.Workspace, from.Seq)
		default:
			if err = c.catchUp(ctx, p, repo, snapshot, now, handedOver); err != nil {
				return err
			}
		}
		sp.Last, sp.Seq = snapshot, from.Seq
	}
	if err := c.fetchNative(p.Workspace, p.Epoch, root); err != nil {
		return fmt.Errorf("install the conversations: %w", err)
	}
	c.mu.Lock()
	c.spaces[p.Workspace] = sp
	c.save()
	c.mu.Unlock()
	_ = os.Remove(uploadedPath(c.dir, p.Workspace))
	return nil
}

// catchUp puts snapshot, p's checkpoint, into the folder, which is as now,
// after setting aside work it would lose.
func (c *checkpointer) catchUp(ctx context.Context, p wire.PrepareParams, repo checkpoint.Repo, snapshot, now, handedOver checkpoint.Snapshot) error {
	seq := p.Checkpoint.Seq
	stale, err := repo.StaleNow(snapshot, now)
	if err != nil {
		return err
	}
	// Work the control plane already has, as this folder's last
	// checkpoint, is not lost: the line continued from it.
	if stale && (handedOver.Commit == "" || !now.Same(handedOver)) {
		if err = c.setAside(ctx, p.Workspace, p.Epoch, repo, seq, now); err != nil {
			return err
		}
	}
	// Restore moves the checkpoint's branch, which may hold commits of the
	// user's while another branch is checked out.
	lost, err := repo.LostBranch(snapshot, now)
	if err != nil {
		return err
	}
	if lost.Head != "" && lost.Head != handedOver.Head {
		if err = c.setAside(ctx, p.Workspace, p.Epoch, repo, seq, lost); err != nil {
			return err
		}
	}
	if err = repo.Restore(snapshot); err != nil {
		return fmt.Errorf("restore checkpoint %d: %w", seq, err)
	}
	return nil
}

// asideNotice tells of the work prepare set aside, once; "" when none was.
func (c *checkpointer) asideNotice(workspace string) string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	branches := c.asides[workspace]
	delete(c.asides, workspace)
	c.mu.Unlock()
	if len(branches) == 0 {
		return ""
	}
	return "This folder differed from where the session went on elsewhere. It now has that state; what was here is kept on " +
		strings.Join(branches, " and ") + "."
}

// setAside keeps work the checkpoint does not contain: under a local ref,
// and in the mirror as an aside checkpoint. On a client, whose folders are
// the user's own, the local ref is a branch, jara/aside-…, that they see.
func (c *checkpointer) setAside(ctx context.Context, workspace string, epoch int64, repo checkpoint.Repo, seq int64, now checkpoint.Snapshot) error {
	s, err := repo.Commit(now, fmt.Sprintf("Jara: work set aside before continuing from checkpoint %d", seq))
	if err != nil {
		return fmt.Errorf("set aside the work here: %w", err)
	}
	name := fmt.Sprintf("%d-%d", epoch, time.Now().UnixMilli())
	local := "refs/jara/aside/" + name
	if c.visible {
		base := "refs/heads/jara/aside-" + time.Now().Format("20060102-150405")
		local = base
		for n := 2; ; n++ { // another may have been kept this second
			if _, err := repo.Git("rev-parse", "--verify", "--quiet", local); err != nil {
				break
			}
			local = fmt.Sprintf("%s-%d", base, n)
		}
	}
	if _, err = repo.Git("update-ref", local, s.Commit); err != nil {
		return fmt.Errorf("set aside the work here: %w", err)
	}
	c.logger.Printf("workspace %s: work here that checkpoint %d lacks is kept at %s", workspace, seq, strings.TrimPrefix(local, "refs/heads/"))
	if c.visible {
		c.mu.Lock()
		c.asides[workspace] = append(c.asides[workspace], strings.TrimPrefix(local, "refs/heads/"))
		c.mu.Unlock()
	}
	ref := wire.CheckpointRefs(workspace) + "aside/" + name
	if err = pushCheckpoint(repo, workspace, epoch, s.Commit, ref); err == nil {
		_, err = c.commit(ctx, workspace, epoch, "aside", ref, s)
	}
	if err != nil {
		c.logger.Printf("workspace %s: keep the set-aside work on the control plane: %v", workspace, err)
	}
	return nil
}

func (c *checkpointer) commit(ctx context.Context, workspace string, epoch int64, kind, ref string, s checkpoint.Snapshot) (int64, error) {
	control := c.control.Load()
	if control == nil {
		return 0, errors.New("not linked")
	}
	var result wire.CheckpointResult
	err := control.Call(ctx, wire.MethodCheckpointCommit, wire.CheckpointParams{Workspace: workspace, Epoch: epoch,
		Checkpoint: wire.Checkpoint{Kind: kind, Ref: ref, Commit: s.Commit, Tree: s.Tree, Branch: s.Branch, Head: s.Head}}, &result)
	return result.Seq, err
}

// take records the workspace now, unless a checkpoint is already running
// (wait) or nothing changed since the last one.
func (c *checkpointer) take(ctx context.Context, workspace string, epoch int64, kind string, wait bool) error {
	sp := c.space(workspace, epoch)
	if sp == nil {
		return nil
	}
	if wait {
		sp.mu.Lock()
	} else if !sp.mu.TryLock() {
		return nil
	}
	defer sp.mu.Unlock()
	c.mu.Lock()
	sp.lastAt = time.Now()
	last := sp.Last
	c.mu.Unlock()
	if err := c.sendNative(workspace, epoch, sp.Root); err != nil {
		return fmt.Errorf("send the conversations: %w", err)
	}
	now, err := sp.repo().Look()
	if err != nil {
		return err
	}
	changed := last.Commit == "" || !now.Same(last)
	c.mu.Lock()
	sp.idle = nextIdle(sp.idle, kind, changed)
	c.mu.Unlock()
	if !changed {
		return nil
	}
	s, err := sp.repo().Commit(now, fmt.Sprintf("Jara checkpoint (%s)", kind))
	if err != nil {
		return err
	}
	ref := fmt.Sprintf("%scheckpoints/%d-%d", wire.CheckpointRefs(workspace), epoch, time.Now().UnixMilli())
	if err = pushCheckpoint(sp.repo(), workspace, epoch, s.Commit, ref); err != nil {
		return err
	}
	seq, err := c.commit(ctx, workspace, epoch, kind, ref, s)
	if err != nil {
		return err
	}
	c.mu.Lock()
	sp.Last, sp.Seq = s, seq
	c.save()
	c.mu.Unlock()
	return nil
}

// maxIdleInterval bounds how long an idle session's unchanged files go
// unchecked.
var maxIdleInterval = 5 * time.Minute

// nextIdle is the wait before an idle session's next files checkpoint: it
// doubles from checkpointInterval while a files checkpoint finds nothing
// changed, up to maxIdleInterval, and starts over once something did.
func nextIdle(idle time.Duration, kind string, changed bool) time.Duration {
	switch {
	case changed:
		return 0
	case kind != "files":
		return idle
	default:
		return min(max(idle, checkpointInterval)*2, max(maxIdleInterval, checkpointInterval))
	}
}

// linked gives the checkpointer the link's control channel, and what the
// control plane welcomed it with.
func (c *checkpointer) linked(control *wire.Conn, welcome wire.Welcome) {
	if c != nil {
		c.compress.Store(slices.Contains(welcome.Features, wire.FeatureNativeZstd))
		c.pieces.Store(slices.Contains(welcome.Features, wire.FeatureNativePieces))
		c.control.Store(control)
	}
}

// tick starts the checkpoints the sessions' states call for, and sends
// the waiting work (as states read it: work) that changed.
func (c *checkpointer) tick(ctx context.Context, states []wire.SessionState, work map[string]wire.WorkFiles) {
	if c == nil {
		return
	}
	if c.workSyncing.TryLock() {
		go func() {
			defer c.workSyncing.Unlock()
			for _, st := range states {
				if c.space(st.Workspace, st.Epoch) != nil {
					files, ok := work[st.Workspace]
					c.syncWork(ctx, st.Workspace, st.Epoch, files, ok)
				}
			}
		}()
	}
	for _, st := range states {
		sp := c.space(st.Workspace, st.Epoch)
		if sp == nil || st.State == wire.StateEnded {
			continue
		}
		kind := ""
		busy := st.State == wire.StateBusy || st.State == wire.StateWaiting
		size := int64(-1)
		if !busy {
			size = journal.Size(journal.Root(), st.Workspace)
		}
		c.mu.Lock()
		interval := checkpointInterval
		if busy {
			sp.idle = 0
		} else if sp.idle > 0 {
			interval = sp.idle
		}
		switch {
		case !busy && (sp.busy || size != sp.mark):
			kind, sp.mark, sp.idle = "turn", size, 0 // a turn ended, seen or not
		case busy && !sp.busy:
			kind = "periodic" // a turn started: record it, in case this machine goes away
		case time.Since(sp.lastAt) < interval:
		case busy:
			kind = "periodic"
		default:
			kind = "files"
		}
		sp.busy = busy
		c.mu.Unlock()
		if kind == "" {
			continue
		}
		go func(workspace string, epoch int64) {
			if err := c.take(ctx, workspace, epoch, kind, false); err != nil {
				c.logger.Printf("workspace %s: %s checkpoint: %v", workspace, kind, err)
			}
		}(st.Workspace, st.Epoch)
	}
}

// final records the workspace as its session left it, before the lease
// ends.
func (c *checkpointer) final(ctx context.Context, workspace string, epoch int64) {
	if c == nil {
		return
	}
	if err := c.take(ctx, workspace, epoch, "final", true); err != nil {
		c.logger.Printf("workspace %s: final checkpoint: %v", workspace, err)
	}
	c.syncWork(ctx, workspace, epoch, wire.WorkFiles{}, false)
}

// adopt records workspace at epoch in repo for a session started offline:
// its first checkpoint, once linked, records everything.
func (c *checkpointer) adopt(workspace string, epoch int64, repo checkpoint.Repo) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if sp := c.spaces[workspace]; sp != nil && sp.Epoch == epoch && sp.Root == repo.Root {
		return
	}
	c.spaces[workspace] = &space{Root: repo.Root, GitDir: repo.GitDir, Epoch: epoch, lastAt: time.Now(),
		mark: journal.Size(journal.Root(), workspace)}
	c.save()
}
