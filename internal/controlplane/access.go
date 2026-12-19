package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"krystof.liskovec/jara/internal/access"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

// openOnWorker checks and audits a shell or a port forward actor asks for,
// and opens it on the worker's link. Only workers serve them, and only
// through the control plane.
func (s *Server) openOnWorker(ctx context.Context, actor string, kind string, header json.RawMessage) (net.Conn, error) {
	var target struct {
		Worker string `json:"worker"`
	}
	if err := json.Unmarshal(header, &target); err != nil || target.Worker == "" {
		return nil, wire.Errorf(wire.ReasonNotPermitted, "name the worker")
	}
	m, err := s.store.Machine(ctx, target.Worker)
	if err != nil {
		return nil, wire.Errorf(wire.ReasonNotPermitted, "no worker %s", target.Worker)
	}
	l := s.linkOf(m.ID)
	if m.Role != cpstore.RoleWorker && (l == nil || !l.runsAnything()) {
		return nil, wire.Errorf(wire.ReasonNotPermitted, "%s is a %s that does not serve as a worker; shells and forwards reach workers only", m.Name, m.Role)
	}
	if l == nil {
		return nil, wire.Errorf(wire.ReasonUnavailable, "%s is not linked now", m.Name)
	}
	var out any
	detail := map[string]any{"worker": m.Name}
	switch kind {
	case wire.StreamShell:
		var h wire.ShellHeader
		if err = json.Unmarshal(header, &h); err != nil {
			return nil, wire.Errorf(wire.ReasonNotPermitted, "invalid shell header")
		}
		h.Worker = ""
		out = h
	case wire.StreamForward:
		var h wire.ForwardHeader
		if err = json.Unmarshal(header, &h); err != nil || h.Port < 1 || h.Port > 65535 {
			return nil, wire.Errorf(wire.ReasonNotPermitted, "invalid forward header")
		}
		h.Worker = ""
		detail["port"] = h.Port
		out = h
	default:
		return nil, wire.Errorf(wire.ReasonNotPermitted, "%s is not an access stream", kind)
	}
	if err = s.store.Record(ctx, actor, kind+".open", m.ID, detail); err != nil {
		return nil, wire.Errorf(wire.ReasonUnavailable, "the control plane could not audit it")
	}
	s.log.Printf("%s: %s for %s", m.Name, kind, actor)
	return l.session.Open(out)
}

// relayAccess serves a client's shell or forward stream.
func (s *Server) relayAccess(ctx context.Context, l *link, in *wire.Incoming) {
	defer in.Close()
	if l.machine.Role != cpstore.RoleClient {
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "%s streams are not served to a %s", in.Type, l.machine.Role))
		return
	}
	remote, err := s.openOnWorker(ctx, l.machine.ID, in.Type, in.Header)
	if err != nil {
		in.Refuse(err)
		return
	}
	defer remote.Close()
	if in.Accept() != nil {
		return
	}
	access.Splice(in, remote)
}

// serveLocalAccess serves the owner's shell or forward on this host.
func (s *Server) serveLocalAccess(ctx context.Context, conn net.Conn, header json.RawMessage) {
	defer conn.Close()
	var probe struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(header, &probe)
	remote, err := s.openOnWorker(ctx, "owner", probe.Type, header)
	if err != nil {
		_ = wire.WriteJSONLine(conn, map[string]string{"error": err.Error()})
		return
	}
	defer remote.Close()
	if wire.WriteJSONLine(conn, map[string]bool{"ok": true}) == nil {
		access.Splice(conn, remote)
	}
}

// DialAccess opens a shell or a forward to a worker for the owner.
func DialAccess(home string, header any) (net.Conn, error) {
	raw, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	conn, err := dial(home, request{Op: "access", Access: raw})
	if err != nil {
		return nil, err
	}
	line, err := wire.ReadLine(conn)
	var answer struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err == nil {
		err = json.Unmarshal(line, &answer)
	}
	if err == nil && !answer.OK {
		err = fmt.Errorf("%s", answer.Error)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// shellCommand is jara cp shell MACHINE.
func shellCommand(home string, args []string) error {
	if len(args) != 1 {
		return termout.Usage("jara cp shell MACHINE")
	}
	conn, err := DialAccess(home, access.Header(args[0]))
	if err != nil {
		return err
	}
	defer conn.Close()
	return access.Terminal(conn)
}

// forwardCommand is jara cp forward MACHINE PORT [LOCAL].
func forwardCommand(home string, args []string) error {
	if len(args) < 2 || len(args) > 3 {
		return termout.Usage("jara cp forward MACHINE PORT [LOCAL_PORT]")
	}
	port, err := strconv.Atoi(args[1])
	local := port
	if err == nil && len(args) == 3 {
		local, err = strconv.Atoi(args[2])
	}
	if err != nil || port < 1 || port > 65535 || local < 1 || local > 65535 {
		return fmt.Errorf("ports are numbers from 1 to 65535")
	}
	header := wire.ForwardHeader{Type: wire.StreamForward, Worker: args[0], Port: port}
	conn, err := DialAccess(home, header) // fails early when the port is closed
	if err != nil {
		return err
	}
	conn.Close()
	out := termout.Stdout()
	out.Success("Forwarding 127.0.0.1:%d to port %d on %s", local, port, args[0])
	out.Hint("Stop with Ctrl-C.")
	ctx, stop := interruptContext()
	defer stop()
	return access.Listen(ctx, local, func() (net.Conn, error) { return DialAccess(home, header) },
		func(format string, a ...any) { out.Info(format, a...) })
}

func interruptContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}
