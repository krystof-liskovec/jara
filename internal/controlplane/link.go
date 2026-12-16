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
	reason   atomic.Value // why the control plane ended it
}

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
	l := &link{machine: machine, session: session}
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
				s.mu.Lock()
				for _, st := range beat.Sessions {
					s.sessions[st.Workspace] = st
				}
				s.mu.Unlock()
			}
			if err := s.store.Seen(ctx, l.machine.ID); err != nil {
				s.log.Printf("%s: record heartbeat: %v", l.machine.Name, err)
			}
			return nil, nil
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
	go s.refuseStreams(l)
	s.watchLink(ctx, l)
}

// hello checks a machine's hello, registers its link and welcomes it.
func (s *Server) hello(ctx context.Context, l *link, params json.RawMessage) (wire.Welcome, error) {
	var h wire.Hello
	if err := json.Unmarshal(params, &h); err != nil {
		return wire.Welcome{}, &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid hello"}
	}
	version, err := wire.Negotiate(h.LinkVersions[0], h.LinkVersions[1])
	if err != nil {
		s.log.Printf("%s: refused: %v", l.machine.Name, err)
		return wire.Welcome{}, err
	}
	if h.Machine.Role != l.machine.Role {
		return wire.Welcome{}, wire.Errorf(wire.ReasonNotPermitted, "this machine joined as a %s, not a %s", l.machine.Role, h.Machine.Role)
	}
	if err = s.store.LinkUp(ctx, l.machine.ID, cpstore.LinkInfo{LinkVersion: version, JaraVersion: h.JaraVersion,
		Agents: h.Agents, Capabilities: h.Capabilities, OS: h.Machine.OS, Arch: h.Machine.Arch}); err != nil {
		return wire.Welcome{}, wire.Errorf(wire.ReasonUnavailable, "the control plane could not record the link")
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
	s.mu.Lock()
	old := s.links[l.machine.ID]
	s.links[l.machine.ID] = l
	s.mu.Unlock()
	if old != nil {
		old.end("replaced by a new link")
	}
	s.log.Printf("%s: linked: %s", l.machine.Name, h)
	return wire.Welcome{
		LinkVersion:         version,
		CPVersion:           buildinfo.Version(),
		MachineID:           l.machine.ID,
		ServerTime:          time.Now().Unix(),
		HeartbeatSeconds:    int(HeartbeatInterval / time.Second),
		OfflineAfterSeconds: int(OfflineAfter / time.Second),
		Release:             wire.Release{Version: buildinfo.Version(), MinLinkVersion: wire.MinLinkVersion},
		Leases:              leases,
	}, nil
}

// watchLink waits for the link to end, ending it when heartbeats stop, and
// records the machine offline.
func (s *Server) watchLink(ctx context.Context, l *link) {
	ticker := time.NewTicker(min(HeartbeatInterval, OfflineAfter/4))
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
			if time.Since(time.Unix(0, l.lastBeat.Load())) > OfflineAfter {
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
	if err := s.store.LinkDown(context.WithoutCancel(ctx), l.machine.ID, reason); err != nil {
		s.log.Printf("%s: record offline: %v", l.machine.Name, err)
	}
}

// refuseStreams refuses the streams a machine opens: phase 1 serves only
// the control stream.
func (s *Server) refuseStreams(l *link) {
	for {
		in, err := l.session.Accept()
		if err != nil {
			return
		}
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "%s streams are not served yet", in.Type))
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
