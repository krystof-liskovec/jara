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
	"sync"
	"sync/atomic"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/wire"
)

// Host runs the workspaces' sessions on this machine. Package jara provides
// it with v1's session daemon, and cmd/jara sets SessionHost; machine
// cannot import jara, which imports machine.
type Host interface {
	// Prepare makes the workspace ready to run and says where it is.
	Prepare(ctx context.Context, p wire.PrepareParams) (wire.PrepareResult, error)
	// Start starts the workspace's session, or keeps a running one.
	Start(ctx context.Context, p wire.StartParams) error
	// Stop stops the session (mode: wire.StopNow, …); no session is not an error.
	Stop(ctx context.Context, workspace, mode string) error
	// State is the session's state: wire.StateIdle, StateBusy, StateWaiting
	// or StateEnded.
	State(workspace string) string
	// Attach carries one window on the session until either side ends.
	Attach(ctx context.Context, workspace string, window io.ReadWriteCloser) error
}

// Noticer is a Host that can tell the windows on a session something.
type Noticer interface {
	Notice(workspace, message string) error
}

// Interrupter is a Host that knows how an ended session ended.
type Interrupter interface {
	// Interrupted says whether the session was cut off instead of ending by
	// itself, and whether that was in a turn.
	Interrupted(workspace string) (cutOff, inTurn bool)
}

// SessionHost is this build's Host for workers, and ClientHost for
// clients, which run the workspaces in the user's own folders; nil means
// the machine runs no sessions.
var SessionHost, ClientHost Host

// sessions is the machine's side of leases: the epoch it holds for each
// workspace, kept on disk so a stale epoch is refused after a restart too.
type sessions struct {
	dir    string
	host   Host
	worker bool // serves shells and forwards; a client only when it serves
	client bool
	// control is the current link's control connection, nil before one.
	control atomic.Pointer[wire.Conn]
	logger  *log.Logger
	mu      sync.Mutex
	epochs  map[string]int64 // the highest epoch seen per workspace
	// proofs are the control plane's proofs of the leases at these epochs.
	proofs map[string]string
	held   map[string]bool // workspaces whose lease this machine holds
	// offline marks held leases whose session ran while the client was not
	// linked; the control plane decides on them when it links again.
	offline map[string]bool
	// pending are workspaces this client added while offline, which the
	// control plane learns of at the next link (registerPending).
	pending map[string]wire.AddParams
	// started marks held leases whose session was started: one still
	// preparing (cloning) has no session yet, which is not an ended one.
	started map[string]bool
	// inherited marks the leases held since before this process started,
	// until their session is seen running.
	inherited map[string]bool
	// ended is when each workspace's lease here ended (Unix seconds), for
	// evicting a worker's unused copies; 0 once they are.
	ended map[string]int64
	last  map[string]string
	// work is each running session's waiting work as states last read it.
	work map[string]wire.WorkFiles
	cp   *checkpointer // nil when checking a link
	// sleeping asks the link to drain before the machine sleeps; it closes
	// the channel sent once done.
	sleeping chan chan struct{}
	moveMu   sync.Mutex // one importMoved at a time
}

type leaseFile struct {
	Epochs  map[string]int64          `json:"epochs"`
	Held    map[string]bool           `json:"held"`
	Offline map[string]bool           `json:"offline,omitempty"`
	Pending map[string]wire.AddParams `json:"pending,omitempty"`
	Ended   map[string]int64          `json:"ended,omitempty"`
	Proofs  map[string]string         `json:"proofs,omitempty"`
}

func leasesPath(dir string) string { return filepath.Join(dir, "leases.json") }

func newSessions(dir string, host Host, logger *log.Logger) *sessions {
	s := &sessions{dir: dir, host: host, logger: logger, epochs: map[string]int64{}, proofs: map[string]string{}, held: map[string]bool{}, offline: map[string]bool{},
		pending: map[string]wire.AddParams{}, started: map[string]bool{}, inherited: map[string]bool{}, ended: map[string]int64{}, last: map[string]string{}, work: map[string]wire.WorkFiles{},
		sleeping: make(chan chan struct{})}
	var saved leaseFile
	if data, err := os.ReadFile(leasesPath(dir)); err == nil && json.Unmarshal(data, &saved) == nil {
		for w, e := range saved.Epochs {
			s.epochs[w] = e
		}
		for w, p := range saved.Proofs {
			s.proofs[w] = p
		}
		for w, o := range saved.Offline {
			s.offline[w] = o
		}
		for w, p := range saved.Pending {
			s.pending[w] = p
		}
		for w, h := range saved.Held {
			// Held before a restart: started, or it never will be and
			// reporting it ended releases the lease.
			s.held[w], s.started[w], s.inherited[w] = h, h, h
		}
		for w, at := range saved.Ended {
			s.ended[w] = at
		}
	}
	for w := range s.epochs {
		if _, ok := s.ended[w]; !ok && !s.held[w] {
			s.ended[w] = time.Now().Unix() // ended before this was recorded
		}
	}
	return s
}

// save writes the leases; the caller holds mu.
func (s *sessions) save() error {
	return fsutil.WriteJSON(leasesPath(s.dir), leaseFile{Epochs: s.epochs, Held: s.held, Offline: s.offline, Pending: s.pending, Ended: s.ended, Proofs: s.proofs})
}

func staleEpoch(workspace string, have, got int64) error {
	err := wire.Errorf(wire.ReasonStaleEpoch, "workspace %s: epoch %d is older than %d", workspace, got, have)
	err.Data.Expected = have + 1
	return err
}

// admit takes a new lease at epoch, with its proof, refusing an older one.
func (s *sessions) admit(workspace string, epoch int64, proof string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if have := s.epochs[workspace]; epoch < have {
		return staleEpoch(workspace, have, epoch)
	}
	s.epochs[workspace], s.held[workspace] = epoch, true
	if delete(s.proofs, workspace); proof != "" {
		s.proofs[workspace] = proof
	}
	delete(s.started, workspace)
	delete(s.inherited, workspace)
	delete(s.ended, workspace)
	return s.save()
}

// current checks that epoch is the lease this machine holds.
func (s *sessions) current(workspace string, epoch int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if have := s.epochs[workspace]; epoch != have || !s.held[workspace] {
		if epoch > have {
			return wire.Errorf(wire.ReasonNotPermitted, "workspace %s: no lease at epoch %d", workspace, epoch)
		}
		return staleEpoch(workspace, have, epoch)
	}
	return nil
}

// drop forgets holding workspace's lease; its epoch stays, as a fence.
func (s *sessions) drop(workspace string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropLocked(workspace)
}

// dropAt is drop, unless the workspace was leased here again since epoch.
func (s *sessions) dropAt(workspace string, epoch int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.epochs[workspace] == epoch {
		s.dropLocked(workspace)
	}
}

func (s *sessions) dropLocked(workspace string) {
	if s.held[workspace] {
		s.ended[workspace] = time.Now().Unix()
	}
	delete(s.held, workspace)
	delete(s.started, workspace)
	delete(s.inherited, workspace)
	delete(s.last, workspace)
	delete(s.offline, workspace)
	if err := s.save(); err != nil {
		s.logger.Printf("record leases: %v", err)
	}
}

// forgetReported makes the next states call report every session, for a
// new link.
func (s *sessions) forgetReported() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last = map[string]string{}
}

// heldNow lists the held leases.
func (s *sessions) heldNow() map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]int64{}
	for w := range s.held {
		out[w] = s.epochs[w]
	}
	return out
}

// startedNow lists the held leases whose session was started.
func (s *sessions) startedNow() map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]int64{}
	for w := range s.held {
		if s.started[w] {
			out[w] = s.epochs[w]
		}
	}
	return out
}

func decode[T any](params json.RawMessage) (T, error) {
	var v T
	if err := json.Unmarshal(params, &v); err != nil {
		return v, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid parameters"}
	}
	return v, nil
}

var errNoHost = wire.Errorf(wire.ReasonNotPermitted, "this build of Jara runs no sessions")

// handle answers the control plane's lease and session requests.
func (s *sessions) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if s.host == nil {
		return nil, errNoHost
	}
	switch method {
	case wire.MethodFoldersList, wire.MethodFolderAdd:
		return s.handleServing(ctx, method, params)
	case wire.MethodSessionNotice:
		p, err := decode[wire.NoticeParams](params)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		held := s.held[p.Workspace]
		s.mu.Unlock()
		if noticer, ok := s.host.(Noticer); ok && held {
			if err = noticer.Notice(p.Workspace, p.Message); err != nil {
				s.logger.Printf("tell the windows on %s: %v", p.Workspace, err)
			}
		}
		return struct{}{}, nil
	case wire.MethodWorkerUpdate:
		p, err := decode[wire.UpdateParams](params)
		if err != nil {
			return nil, err
		}
		return struct{}{}, s.update(ctx, p)
	case wire.MethodWorkspacePrepare:
		p, err := decode[wire.PrepareParams](params)
		if err != nil {
			return nil, err
		}
		if err = s.admit(p.Workspace, p.Epoch, p.Proof); err != nil {
			return nil, err
		}
		prepared, err := s.host.Prepare(ctx, p)
		if err != nil || s.cp == nil {
			return prepared, err
		}
		repo := checkpoint.Repo{Root: prepared.Path}
		if f, ok := Folder(s.dir, p.Workspace); ok && f.Path == prepared.Path {
			repo.GitDir = f.GitDir // a client's copied folder
		}
		if err = s.cp.prepare(ctx, p, repo); err != nil {
			return nil, err
		}
		if err = writeWork(p.Workspace, p.Work); err != nil {
			return nil, fmt.Errorf("install the waiting work: %w", err)
		}
		s.cp.workGiven(p.Workspace, p.Work)
		return prepared, nil
	case wire.MethodSessionStart:
		p, err := decode[wire.StartParams](params)
		if err != nil {
			return nil, err
		}
		if err = s.current(p.Workspace, p.Epoch); err != nil {
			return nil, err
		}
		if err = journal.Begin(journal.Root(), p.Workspace, p.Epoch, p.Conversations); err != nil {
			return nil, err
		}
		useSelectedAgents(s.dir) // the agents the control plane handed out last
		if err = s.host.Start(ctx, p); err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.started[p.Workspace] = true
		s.mu.Unlock()
		if message := s.cp.asideNotice(p.Workspace); message != "" {
			if noticer, ok := s.host.(Noticer); ok {
				if err = noticer.Notice(p.Workspace, message); err != nil {
					s.logger.Printf("tell the windows on %s: %v", p.Workspace, err)
				}
			}
		}
		return struct{}{}, nil
	case wire.MethodSessionStop:
		p, err := decode[wire.StopParams](params)
		if err != nil {
			return nil, err
		}
		if err = s.current(p.Workspace, p.Epoch); err != nil {
			return nil, err
		}
		if err = s.host.Stop(ctx, p.Workspace, p.Mode); err != nil {
			return nil, err
		}
		if s.cp != nil {
			s.cp.final(ctx, p.Workspace, p.Epoch)
		}
		s.drop(p.Workspace)
		return struct{}{}, nil
	}
	return nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + method}
}

// reconcile stops the sessions whose leases the control plane no longer
// gives this machine: they moved, or were stopped, while it was away.
func (s *sessions) reconcile(ctx context.Context, leases []wire.Lease, resumed map[string]int64) {
	kept := map[string]int64{}
	for w, e := range resumed {
		kept[w] = e
	}
	for _, l := range leases {
		kept[l.Workspace] = l.Epoch
	}
	for workspace, epoch := range s.heldNow() {
		if kept[workspace] == epoch {
			continue
		}
		s.logger.Printf("workspace %s: the lease at epoch %d is gone; stopping its session", workspace, epoch)
		if s.host != nil {
			if err := s.host.Stop(ctx, workspace, wire.StopNow); err != nil {
				s.logger.Printf("workspace %s: stop: %v", workspace, err)
			}
		}
		s.drop(workspace)
	}
}

// serveStreams accepts the control plane's session streams.
func (s *sessions) serveStreams(ctx context.Context, link *wire.Session) {
	for {
		in, err := link.Accept()
		if err != nil {
			return
		}
		go s.serveStream(ctx, in)
	}
}

func (s *sessions) serveStream(ctx context.Context, in *wire.Incoming) {
	if (in.Type == wire.StreamShell || in.Type == wire.StreamForward) && s.serves() {
		s.serveAccess(in)
		return
	}
	if in.Type != wire.StreamSession {
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "%s streams are not served", in.Type))
		return
	}
	var h wire.SessionHeader
	if err := in.Decode(&h); err != nil {
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "invalid session header"))
		return
	}
	if s.host == nil {
		in.Refuse(errNoHost)
		return
	}
	if err := s.current(h.Workspace, h.Epoch); err != nil {
		in.Refuse(err)
		return
	}
	if err := in.Accept(); err != nil {
		in.Close()
		return
	}
	if err := s.host.Attach(ctx, h.Workspace, in); err != nil && !errors.Is(err, io.EOF) {
		s.logger.Printf("workspace %s: window %s: %v", h.Workspace, h.Window, err)
	}
}

// stateInterval is how often session states are checked; tests shorten it.
var stateInterval = time.Second

// drainTimeout bounds stopping the sessions when the machine shuts down.
var drainTimeout = 15 * time.Second

// drain stops this machine's sessions before it shuts down: each takes a
// final checkpoint, and its lease is released as a drain, marked busy when
// a turn was running so the control plane continues it on a worker at once.
// The ones kept (a client's folders it takes to another control plane) are
// only released: nobody continues them here.
func (s *sessions) drain(control *wire.Conn, kept func(workspace string) bool) {
	held := s.startedNow()
	if s.host == nil || len(held) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	s.logger.Printf("shutting down: stopping %d sessions", len(held))
	var wg sync.WaitGroup
	for workspace, epoch := range held {
		wg.Add(1)
		go func() {
			defer wg.Done()
			state := s.host.State(workspace)
			_, pending := readWork(workspace)
			busy := state == wire.StateBusy || state == wire.StateWaiting || pending > 0
			if err := s.host.Stop(ctx, workspace, wire.StopNow); err != nil {
				s.logger.Printf("workspace %s: stop: %v", workspace, err)
			}
			s.cp.final(ctx, workspace, epoch)
			release := wire.ReleaseParams{Workspace: workspace, Epoch: epoch, Drain: true, Busy: busy}
			if kept != nil && kept(workspace) {
				release.Drain, release.Busy = false, false
				markMoving(s.dir, workspace)
			}
			err := control.Call(ctx, wire.MethodLeaseRelease, release, nil)
			if err != nil {
				s.logger.Printf("workspace %s: release: %v", workspace, err)
			}
			s.drop(workspace)
		}()
	}
	wg.Wait()
}

// WatchSleep calls before when the machine is about to sleep or shut down,
// holding the system back until it returns; cmd/jara sets it to
// WatchLogindSleep (tests leave it unset, so they take no real locks).
var WatchSleep func(stop <-chan struct{}, before func(shutdown bool))

// beforeSleep drains the sessions through the link, if one is up.
func (s *sessions) beforeSleep() {
	done := make(chan struct{})
	select {
	case s.sleeping <- done:
	case <-time.After(time.Second):
		return // not linked: the control plane fails over when it notices
	}
	select {
	case <-done:
	case <-time.After(drainTimeout + 5*time.Second):
	}
}
