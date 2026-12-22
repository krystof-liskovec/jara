// Package controlplane is `jara-cp`: the daemon that holds the truth for a
// swarm of machines (`jara cp serve`), the thin commands sshd runs for them
// (`jara _link`, `jara _join`, `jara _authorized-keys`), and the owner's
// commands. See docs/design.md.
package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

// Home is the control plane's data directory.
func Home() string {
	if p := os.Getenv("JARA_CP_HOME"); p != "" {
		return p
	}
	if p := os.Getenv("XDG_DATA_HOME"); p != "" {
		return filepath.Join(p, "jara-cp")
	}
	h, err := os.UserHomeDir()
	if err != nil {
		if u, uerr := user.Current(); uerr == nil {
			h = u.HomeDir
		}
	}
	return filepath.Join(h, ".local", "share", "jara-cp")
}

// SocketPath is where the daemon listens for the commands on this host.
func SocketPath(home string) string { return filepath.Join(home, "cp.sock") }

// Timing of links; tests shorten them.
var (
	HeartbeatInterval = 5 * time.Second
	OfflineAfter      = 30 * time.Second
	helloTimeout      = 30 * time.Second
)

// minLinkVersion is the oldest link version this control plane serves in
// full; older machines link in limited mode.
var minLinkVersion atomic.Int64

func init() { minLinkVersion.Store(wire.MinLinkVersion) }

// SetMinLinkVersion changes the oldest link version served in full, as a
// later control plane would; tests use it.
func SetMinLinkVersion(v int) { minLinkVersion.Store(int64(v)) }

// What a limited link may carry (wire.Negotiate).
var (
	limitedMethods = map[string]bool{wire.MethodSessionState: true, wire.MethodLeaseResume: true,
		wire.MethodEventsAppend: true, wire.MethodEventsFork: true}
	limitedStreams = map[string]bool{wire.StreamGitReceive: true, wire.StreamNative: true, wire.StreamRelease: true}
)

// Server is a running control plane.
type Server struct {
	store *cpstore.Store
	home  string
	log   *log.Logger
	mu    sync.Mutex
	links map[string]*link // machine ID → its current link
	// sessions holds each workspace's last reported session state.
	sessions map[string]wire.SessionState
	// keeperMu serializes the Codex token keeper's refreshes.
	keeperMu sync.Mutex
	// usageMu serializes saving Claude Code usage reports.
	usageMu sync.Mutex
	// refreshed is when the keeper last refreshed: machines that all find
	// the same token refused get the one refresh.
	refreshed time.Time
	// beat and offline are HeartbeatInterval and OfflineAfter as Serve
	// started; tests change those.
	beat, offline time.Duration
	mirrorMu      sync.Mutex
	// mirrorLocks holds each workspace's mirror lock (mirrorLock).
	mirrorLocks sync.Map
	// homing holds the workspaces returning home now, and when a failed
	// return may be tried again.
	homing map[string]time.Time
	// continuing holds the workspaces whose work waits for a worker
	// (continueWork), with what ends the attempts.
	continuing map[string]context.CancelFunc
	// linked are the machines that linked since the control plane started.
	linked  map[string]bool
	started time.Time // when the control plane started
	// marked is which sessions the store has as busy, as last written.
	marked map[string]busyMark
	// base is Serve's context, for work that outlives a connection.
	base context.Context
	// notices holds what each workspace's windows were told lately, told
	// again wherever its session starts next (see retell).
	notices map[string][]notice
	// rollouts are the workers being updated now, by machine ID.
	rollouts map[string]*rollout
	// agentMu serializes fetching agent packages and changing versions.
	agentMu sync.Mutex
	// shutdown ends Serve; upgrading makes it return ErrUpgrade.
	shutdown  context.CancelFunc
	upgrading atomic.Bool
	// pairing is the open SSH-only pairing (pairing.go), guarded by pairMu.
	pairMu  sync.Mutex
	pairing *pairing
}

// request is the first line every local connection sends.
type request struct {
	Op        string          `json:"op"` // link, join, keys, pair, admin, window
	Machine   string          `json:"machine,omitempty"`
	Invite    string          `json:"invite,omitempty"`
	Offered   string          `json:"offered,omitempty"` // keys: the key a client offers sshd
	Key       string          `json:"key,omitempty"`     // pair: the offered key's fingerprint
	Code      string          `json:"code,omitempty"`    // pair: the code typed
	Admin     json.RawMessage `json:"admin,omitempty"`
	Workspace string          `json:"workspace,omitempty"`
	Open      bool            `json:"open,omitempty"`
	On        string          `json:"on,omitempty"`     // with Open: the machine to start it on
	Access    json.RawMessage `json:"access,omitempty"` // a shell or forward header
}

// Serve runs the daemon until ctx ends.
func Serve(ctx context.Context, home string, logger *log.Logger) error {
	home, err := filepath.Abs(home)
	if err != nil {
		return err
	}
	if !safePath(home) {
		return fmt.Errorf("the control plane's directory %q must not contain spaces or quotes: sshd runs commands with it", home)
	}
	socket := SocketPath(home)
	if conn, err := net.Dial("unix", socket); err == nil {
		conn.Close()
		return fmt.Errorf("a control plane already runs in %s", home)
	}
	store, err := cpstore.Open(home)
	if err != nil {
		return err
	}
	defer store.Close()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	if err = store.ResetLinks(ctx); err != nil {
		return err
	}
	s := &Server{started: time.Now(), base: ctx, store: store, home: home, log: logger, links: map[string]*link{}, sessions: map[string]wire.SessionState{},
		beat: HeartbeatInterval, offline: OfflineAfter, homing: map[string]time.Time{}, notices: map[string][]notice{}, rollouts: map[string]*rollout{}, shutdown: stop}
	_ = os.Remove(socket)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	if err = os.Chmod(socket, 0600); err != nil {
		listener.Close()
		return err
	}
	go func() {
		<-ctx.Done()
		listener.Close()
	}()
	_ = os.Remove(filepath.Join(home, "upgrading"))
	if n, err := store.RecoverEvents(ctx); err != nil || n > 0 {
		logger.Printf("took up events the database did not have, of %d conversations (errors: %v)", n, err)
	}
	s.recallBusy(ctx)
	s.resumeContinuing(ctx)
	go s.failoverLost(ctx)
	go s.homeLoop(ctx)
	go s.updateLoop(ctx)
	go s.agentLoop(ctx)
	go s.mirrorLoop(ctx)
	go s.storeLoop(ctx)
	go s.publishSelf(ctx)
	logger.Printf("control plane serving in %s", home)
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				s.closeLinks()
				if s.upgrading.Load() {
					return ErrUpgrade
				}
				return nil
			}
			return err
		}
		go s.handle(ctx, conn)
	}
}

func (s *Server) handle(ctx context.Context, conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	line, err := wire.ReadLine(conn)
	_ = conn.SetReadDeadline(time.Time{})
	var r request
	if err != nil || json.Unmarshal(line, &r) != nil {
		conn.Close()
		return
	}
	switch r.Op {
	case "link":
		s.serveLink(ctx, conn, r.Machine)
	case "join":
		s.serveJoin(ctx, conn, r.Invite)
	case "keys":
		s.serveKeys(ctx, conn, r.Offered)
	case "pair":
		s.servePair(ctx, conn, r)
	case "admin":
		s.serveAdmin(ctx, conn, r.Admin)
	case "access":
		s.serveLocalAccess(ctx, conn, r.Access)
	case "window":
		var open *openOptions
		if r.Open {
			open = &openOptions{On: r.On}
			if client := s.clientNamed(ctx, r.On); client != nil {
				open = &openOptions{Client: client} // in the client's own folder
			}
		}
		s.serveWindow(ctx, conn, r.Workspace, open)
	default:
		conn.Close()
	}
}

// dial connects a command on this host to the daemon.
func dial(home string, r request) (net.Conn, error) {
	conn, err := net.Dial("unix", SocketPath(home))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, errConnRefused) {
			return nil, termout.Fail("The control plane is not running here",
				"Start it with `jara-cp run`, or run this inside its container: `docker exec jara-cp jara-cp …`")
		}
		return nil, fmt.Errorf("reach the control plane: %w", err)
	}
	if err = wire.WriteJSONLine(conn, r); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}
