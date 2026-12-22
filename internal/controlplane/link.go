package controlplane

import (
	"context"
	"encoding/json"
	"net"
	"sync/atomic"
	"time"

	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// link is one machine's connection.
type link struct {
	machine  cpstore.Machine
	session  *wire.Session
	control  atomic.Pointer[wire.Conn]
	lastBeat atomic.Int64
	// seenWritten is when the store's last_seen was last written.
	seenWritten atomic.Int64
	reason      atomic.Value // why the control plane ended it
	draining    atomic.Bool  // shutting down: nothing more is placed on it
	since       time.Time    // when the link came up
	// updateFailure is why the machine's last update was rolled back, as
	// its hello said.
	updateFailure string
	// limited: the machine is too old for this control plane; it only
	// catches up (wire.Negotiate).
	limited bool
	// serves: a client that also serves as a worker (wire.CapabilityServes).
	serves atomic.Bool
	// agentsInstalling: an agents.install to it runs; agentsFailure holds
	// why its last one failed (a string, "" once one succeeds).
	agentsInstalling atomic.Bool
	agentsFailure    atomic.Value
}

// runsAnything says whether any workspace may run on the machine when
// picked: a worker, or a client that serves.
func (l *link) runsAnything() bool {
	return l.machine.Role == cpstore.RoleWorker || l.machine.Role == cpstore.RoleClient && l.serves.Load()
}

// placeable says whether new work may go to the machine.
func (l *link) placeable() bool { return !l.draining.Load() && !l.limited }

func (l *link) end(reason string) {
	l.reason.CompareAndSwap(nil, reason)
	l.session.Close()
}

// serveLink runs the control plane's end of a machine's link until it ends.
func (s *Server) serveLink(ctx context.Context, conn net.Conn, machineID string) {
	session, err := wire.Server(conn)
	if err != nil {
		conn.Close()
		return
	}
	defer session.Close()
	accepted := make(chan *wire.Incoming, 1)
	go func() {
		in, err := session.Accept()
		if err == nil {
			accepted <- in
		}
	}()
	var in *wire.Incoming
	select {
	case in = <-accepted:
	case <-time.After(helloTimeout):
		return
	case <-ctx.Done():
		return
	}
	if in.Type != wire.StreamControl {
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "the first stream must be the control stream"))
		return
	}
	machine, err := s.store.Machine(ctx, machineID)
	if err != nil || machine.ID != machineID || machine.RevokedAt != 0 {
		in.Refuse(wire.Errorf(wire.ReasonRevoked, "this machine is not registered with the control plane; join it again"))
		return
	}
	if err = in.Accept(); err != nil {
		return
	}
	l := &link{machine: machine, session: session, since: time.Now()}
	hello := make(chan struct{})
	var helloOnce atomic.Bool
	control := wire.NewConn(in, func(ctx context.Context, method string, params json.RawMessage, note bool) (any, error) {
		switch {
		case method == wire.MethodHello && !note:
			if !helloOnce.CompareAndSwap(false, true) {
				return nil, wire.Errorf(wire.ReasonNotPermitted, "hello was already answered")
			}
			welcome, err := s.hello(ctx, l, params)
			if err == nil {
				close(hello)
			}
			return welcome, err
		case !helloOnce.Load():
			return nil, wire.Errorf(wire.ReasonNotPermitted, "say hello first")
		case method == wire.MethodHeartbeat && note:
			l.lastBeat.Store(time.Now().UnixNano())
			var beat wire.Heartbeat
			if json.Unmarshal(params, &beat) == nil {
				for _, st := range beat.Sessions {
					s.reported(ctx, l.machine.ID, st)
				}
			}
			s.recordSeen(ctx, l, false)
			return nil, nil
		}
		if l.limited && !limitedMethods[method] {
			return nil, wire.Errorf(wire.ReasonUpgradeRequired, "this machine's Jara is too old for the control plane; update it")
		}
		return s.machineRequest(ctx, l, method, params, note)
	})
	l.control.Store(control)
	select {
	case <-hello:
	case <-time.After(helloTimeout):
		return
	case <-control.Done():
		return
	}
	go s.serveStreams(ctx, l)
	s.installAgentsOn(ctx, l) // when it links on other agent versions
	s.watchLink(ctx, l)
}

// hello checks a machine's hello, registers its link and welcomes it.
func (s *Server) hello(ctx context.Context, l *link, params json.RawMessage) (wire.Welcome, error) {
	var h wire.Hello
	if err := json.Unmarshal(params, &h); err != nil {
		return wire.Welcome{}, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid hello"}
	}
	version, limited, err := wire.Negotiate(h.LinkVersions[0], h.LinkVersions[1], int(minLinkVersion.Load()))
	l.limited = limited
	if err != nil {
		s.log.Printf("%s: refused: %v", l.machine.Name, err)
		return wire.Welcome{}, err
	}
	l.updateFailure = h.UpdateFailure
	l.serves.Store(l.machine.Role == cpstore.RoleClient && h.Capabilities[wire.CapabilityServes] == true)
	if h.Machine.Role != l.machine.Role {
		return wire.Welcome{}, wire.Errorf(wire.ReasonNotPermitted, "this machine joined as a %s, not a %s", l.machine.Role, h.Machine.Role)
	}
	if err = s.store.LinkUp(ctx, l.machine.ID, cpstore.LinkInfo{LinkVersion: version, JaraVersion: h.JaraVersion,
		Agents: h.Agents, Capabilities: h.Capabilities, OS: h.Machine.OS, Arch: h.Machine.Arch}); err != nil {
		return wire.Welcome{}, wire.Errorf(wire.ReasonUnavailable, "the control plane could not record the link")
	}
	var resend []wire.Lease
	var stored map[string]map[string]int64
	if !limited {
		resend, stored = s.takeBack(ctx, l, h.Had)
	}
	held, err := s.store.ActiveLeases(ctx, l.machine.ID)
	if err != nil {
		return wire.Welcome{}, wire.Errorf(wire.ReasonUnavailable, "the control plane could not read the leases")
	}
	leases := []wire.Lease{}
	for _, lease := range held {
		leases = append(leases, wire.Lease{Workspace: lease.Workspace, Epoch: lease.Epoch})
	}
	l.lastBeat.Store(time.Now().UnixNano())
	l.seenWritten.Store(time.Now().UnixNano()) // LinkUp wrote it
	s.mu.Lock()
	old := s.links[l.machine.ID]
	s.links[l.machine.ID] = l
	if s.linked == nil {
		s.linked = map[string]bool{}
	}
	s.linked[l.machine.ID] = true
	s.mu.Unlock()
	if old != nil {
		old.end("replaced by a new link")
	}
	if limited {
		s.log.Printf("%s: linked in limited mode, too old for this control plane: %s", l.machine.Name, h)
	} else {
		s.log.Printf("%s: linked: %s", l.machine.Name, h)
	}
	return wire.Welcome{
		LinkVersion:         version,
		CPVersion:           buildinfo.Version(),
		MachineID:           l.machine.ID,
		ServerTime:          time.Now().Unix(),
		HeartbeatSeconds:    int(s.beat / time.Second),
		OfflineAfterSeconds: int(s.offline / time.Second),
		Release:             s.releaseFor(ctx, h.Machine.OS, h.Machine.Arch),
		Leases:              leases,
		Resend:              resend,
		Stored:              stored,
		Limited:             limited,
		Features:            []string{wire.FeatureNativeZstd, wire.FeatureNativePieces, wire.FeatureWorkspaceMove},
		Addresses:           s.addresses(ctx),
	}, nil
}

// watchLink waits for the link to end, ending it when heartbeats stop, and
// records the machine offline.
func (s *Server) watchLink(ctx context.Context, l *link) {
	ticker := time.NewTicker(min(s.beat, s.offline/4))
	defer ticker.Stop()
loop:
	for {
		select {
		case <-l.session.Done():
			break loop
		case <-ctx.Done():
			l.end("the control plane stopped")
			break loop
		case <-ticker.C:
			if time.Since(time.Unix(0, l.lastBeat.Load())) > s.offline {
				l.end("no heartbeat")
			}
		}
	}
	reason, _ := l.reason.Load().(string)
	if reason == "" {
		reason = "the link closed"
	}
	s.mu.Lock()
	current := s.links[l.machine.ID] == l
	if current {
		delete(s.links, l.machine.ID)
	}
	s.mu.Unlock()
	if !current {
		return
	}
	s.log.Printf("%s: offline: %s", l.machine.Name, reason)
	s.recordSeen(context.WithoutCancel(ctx), l, true)
	if err := s.store.LinkDown(context.WithoutCancel(ctx), l.machine.ID, reason); err != nil {
		s.log.Printf("%s: record offline: %v", l.machine.Name, err)
	}
	go s.failoverLater(ctx, l)
}

// seenEvery is how often a heartbeat updates the machine's last_seen in the
// store; jara-cp machines shows a linked machine's last heartbeat from
// memory, so the stored time only matters once it is offline.
const seenEvery = time.Minute

// recordSeen writes the machine's last heartbeat to the store, when the
// stored one is seenEvery old or always.
func (s *Server) recordSeen(ctx context.Context, l *link, always bool) {
	beat := l.lastBeat.Load()
	if !always && time.Duration(beat-l.seenWritten.Load()) < seenEvery {
		return
	}
	l.seenWritten.Store(beat)
	if err := s.store.Seen(ctx, l.machine.ID, time.Unix(0, beat)); err != nil {
		s.log.Printf("%s: record heartbeat: %v", l.machine.Name, err)
	}
}

// drop tells a machine it is revoked and ends its link.
func (s *Server) drop(id, reason string) {
	s.mu.Lock()
	l := s.links[id]
	s.mu.Unlock()
	if l == nil {
		return
	}
	if control := l.control.Load(); control != nil {
		_ = control.Notify(wire.MethodRevoked, map[string]string{"reason": reason})
	}
	time.Sleep(200 * time.Millisecond) // let the notification leave before the link closes
	l.end(reason)
}

// online reports which machines have a link now.
func (s *Server) online() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]bool{}
	for id := range s.links {
		out[id] = true
	}
	return out
}

func (s *Server) closeLinks() {
	s.mu.Lock()
	links := make([]*link, 0, len(s.links))
	for _, l := range s.links {
		links = append(links, l)
	}
	s.mu.Unlock()
	for _, l := range links {
		l.end("the control plane stopped")
	}
}
