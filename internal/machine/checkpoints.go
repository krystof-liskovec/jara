package machine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/nativestate"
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
	mu      sync.Mutex
	spaces  map[string]*space
	visible bool // set work aside on a branch the user sees (a client)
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
	lastAt time.Time
	busy   bool
	mark   int64 // the journal's size at the last turn checkpoint
}

func spacesPath(dir string) string { return filepath.Join(dir, "spaces.json") }

func (sp *space) repo() checkpoint.Repo { return checkpoint.Repo{Root: sp.Root, GitDir: sp.GitDir} }

func newCheckpointer(dir string, link *atomic.Pointer[wire.Session], logger *log.Logger) *checkpointer {
	c := &checkpointer{dir: dir, logger: logger, link: link, spaces: map[string]*space{}, workSent: map[string]string{}}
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
	sp := &space{Root: root, GitDir: repo.GitDir, Epoch: p.Epoch, lastAt: time.Now(), mark: journal.Size(journal.Root(), p.Workspace)}
	if from := p.Checkpoint; from != nil {
		if err := fetchCheckpoint(repo, p.Workspace, p.Epoch, from.Ref); err != nil {
			return fmt.Errorf("fetch checkpoint %d: %w", from.Seq, err)
		}
		snapshot := checkpoint.Snapshot{Commit: from.Commit, Tree: from.Tree, Head: from.Head, Branch: from.Branch}
		snapshot.Index = repo.IndexOf(snapshot)
		stale, err := repo.Stale(snapshot)
		if err != nil {
			return err
		}
		if stale {
			if err = c.setAside(ctx, p.Workspace, p.Epoch, repo, from.Seq); err != nil {
				return err
			}
		}
		// A folder already there (a client's, unchanged) is left as it is.
		if same, _ := repo.Matches(snapshot); !same {
			if err = repo.Restore(snapshot); err != nil {
				return fmt.Errorf("restore checkpoint %d: %w", from.Seq, err)
			}
		}
		sp.Last = snapshot
	}
	if err := c.fetchNative(p.Workspace, p.Epoch, root); err != nil {
		return fmt.Errorf("install the conversations: %w", err)
	}
	c.mu.Lock()
	c.spaces[p.Workspace] = sp
	c.save()
	c.mu.Unlock()
	return nil
}

// setAside keeps work the checkpoint does not contain: under a local ref,
// and in the mirror as an aside checkpoint. On a client, whose folders are
// the user's own, the local ref is a branch, jara/aside-…, that they see.
func (c *checkpointer) setAside(ctx context.Context, workspace string, epoch int64, repo checkpoint.Repo, seq int64) error {
	s, err := repo.Take(fmt.Sprintf("Jara: work set aside before continuing from checkpoint %d", seq))
	if err != nil {
		return fmt.Errorf("set aside the work here: %w", err)
	}
	name := fmt.Sprintf("%d-%d", epoch, time.Now().UnixMilli())
	local := "refs/jara/aside/" + name
	if c.visible {
		local = "refs/heads/jara/aside-" + time.Now().Format("20060102-150405")
	}
	if _, err = repo.Git("update-ref", local, s.Commit); err != nil {
		return fmt.Errorf("set aside the work here: %w", err)
	}
	c.logger.Printf("workspace %s: work here that checkpoint %d lacks is kept at %s", workspace, seq, strings.TrimPrefix(local, "refs/heads/"))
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
	if last.Commit != "" {
		if changed, err := sp.repo().Changed(last); err != nil || !changed {
			return err
		}
	}
	s, err := sp.repo().Take(fmt.Sprintf("Jara checkpoint (%s)", kind))
	if err != nil {
		return err
	}
	ref := fmt.Sprintf("%scheckpoints/%d-%d", wire.CheckpointRefs(workspace), epoch, time.Now().UnixMilli())
	if err = pushCheckpoint(sp.repo(), workspace, epoch, s.Commit, ref); err != nil {
		return err
	}
	if _, err = c.commit(ctx, workspace, epoch, kind, ref, s); err != nil {
		return err
	}
	c.mu.Lock()
	sp.Last = s
	c.save()
	c.mu.Unlock()
	return nil
}

// linked gives the checkpointer the link's control channel.
func (c *checkpointer) linked(control *wire.Conn) {
	if c != nil {
		c.control.Store(control)
	}
}

// tick starts the checkpoints the sessions' states call for.
func (c *checkpointer) tick(ctx context.Context, states []wire.SessionState) {
	if c == nil {
		return
	}
	if c.workSyncing.TryLock() {
		go func() {
			defer c.workSyncing.Unlock()
			for _, st := range states {
				if c.space(st.Workspace, st.Epoch) != nil {
					c.syncWork(ctx, st.Workspace, st.Epoch)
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
		busy := st.State == wire.StateBusy
		size := int64(-1)
		if !busy {
			size = journal.Size(journal.Root(), st.Workspace)
		}
		c.mu.Lock()
		switch {
		case !busy && (sp.busy || size != sp.mark):
			kind, sp.mark = "turn", size // a turn ended, seen or not
		case busy && !sp.busy:
			kind = "periodic" // a turn started: record it, in case this machine goes away
		case time.Since(sp.lastAt) < checkpointInterval:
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
	c.syncWork(ctx, workspace, epoch)
}

// openNative opens a native stream for the lease.
func (c *checkpointer) openNative(workspace string, epoch int64, get bool) (io.ReadWriteCloser, error) {
	link := c.link.Load()
	if link == nil {
		return nil, errors.New("not linked")
	}
	return link.Open(wire.NativeHeader{Type: wire.StreamNative, Workspace: workspace, Epoch: epoch, Get: get})
}

// sendNative uploads what the control plane lacks of the workspace's
// conversations, sending a file whole again when it asks for a repair.
func (c *checkpointer) sendNative(workspace string, epoch int64, root string) error {
	path := c.nativePath(workspace)
	state := nativestate.Load(path)
	for attempt := 0; attempt < 2; attempt++ {
		upload, err := nativestate.Collect(state, root, journal.Conversations(journal.Root(), workspace))
		if err != nil || upload.Empty() {
			return err
		}
		stream, err := c.openNative(workspace, epoch, false)
		if err != nil {
			return err
		}
		answer, err := exchangeNative(stream, upload)
		stream.Close()
		if err != nil {
			return err
		}
		repair := upload.Stored(state, answer)
		if err = state.Save(path); err != nil || !repair {
			return err
		}
	}
	return nil
}

func exchangeNative(stream io.ReadWriter, upload *nativestate.Upload) (wire.NativeAnswer, error) {
	var answer wire.NativeAnswer
	if err := wire.WriteJSONLine(stream, upload.Batch); err != nil {
		return answer, err
	}
	for _, body := range upload.Bodies {
		if _, err := stream.Write(body); err != nil {
			return answer, err
		}
	}
	line, err := wire.ReadLine(stream)
	if err != nil {
		return answer, err
	}
	if err = json.Unmarshal(line, &answer); err != nil {
		return answer, err
	}
	if answer.Error != "" {
		return answer, errors.New(answer.Error)
	}
	return answer, nil
}

// fetchNative installs the workspace's conversations from the control plane.
func (c *checkpointer) fetchNative(workspace string, epoch int64, root string) error {
	stream, err := c.openNative(workspace, epoch, true)
	if err != nil {
		return err
	}
	defer stream.Close()
	line, err := wire.ReadLine(stream)
	if err != nil {
		return err
	}
	var batch wire.NativeBatch
	if err = json.Unmarshal(line, &batch); err != nil {
		return err
	}
	var bodies [][]byte
	for _, size := range nativeSizes(batch) {
		if size < 0 || size > wire.MaxNativeBody {
			return fmt.Errorf("a native body of %d bytes is too large", size)
		}
		body := make([]byte, size)
		if _, err = io.ReadFull(stream, body); err != nil {
			return err
		}
		bodies = append(bodies, body)
	}
	path := c.nativePath(workspace)
	state := nativestate.Load(path)
	if err = nativestate.Install(state, root, batch, bodies); err != nil {
		return err
	}
	return state.Save(path)
}

func nativeSizes(batch wire.NativeBatch) []int64 {
	var sizes []int64
	for _, r := range batch.Records {
		sizes = append(sizes, r.Size)
	}
	for _, f := range batch.Files {
		sizes = append(sizes, f.Size)
	}
	return sizes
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
