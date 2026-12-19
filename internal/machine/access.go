package machine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"krystof.liskovec/jara/internal/access"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

// serveAccess serves a shell or a port forward the control plane opened on
// behalf of the owner or a client; it checked and audited it.
func (s *sessions) serveAccess(in *wire.Incoming) {
	switch in.Type {
	case wire.StreamShell:
		var h wire.ShellHeader
		if err := in.Decode(&h); err != nil {
			in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "invalid shell header"))
			return
		}
		if in.Accept() != nil {
			in.Close()
			return
		}
		defer in.Close()
		home, err := os.UserHomeDir()
		if err != nil {
			home = "/"
		}
		if err = access.ServeShell(in, h, home); err != nil {
			s.logger.Printf("shell: %v", err)
		}
	case wire.StreamForward:
		var h wire.ForwardHeader
		if err := in.Decode(&h); err != nil {
			in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "invalid forward header"))
			return
		}
		access.ServeForward(in, h.Port)
	}
}

// serveLocalAccess opens a shell or forward to a worker for this client's
// owner, through the control plane.
func serveLocalAccess(conn net.Conn, session *wire.Session, r localRequest) {
	if session == nil {
		_ = wire.WriteJSONLine(conn, map[string]any{"ok": false, "error": "this client is not linked to the control plane now"})
		return
	}
	stream, err := session.Open(r.Access)
	if err != nil {
		_ = wire.WriteJSONLine(conn, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	defer stream.Close()
	if wire.WriteJSONLine(conn, map[string]any{"ok": true}) == nil {
		access.Splice(conn, stream)
	}
}

// dialAccess opens a shell or forward to a worker through this client's
// daemon.
func dialAccess(dir string, header any) (net.Conn, error) {
	raw, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	var probe struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(raw, &probe)
	conn, err := dialLocal(dir, localRequest{Action: probe.Type, Access: raw})
	if err != nil {
		return nil, err
	}
	line, err := wire.ReadLine(conn)
	var status struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err == nil {
		err = json.Unmarshal(line, &status)
	}
	if err == nil && !status.OK {
		err = errors.New(status.Error)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// accessCommand is jara shell MACHINE and jara forward MACHINE
// PORT [LOCAL_PORT].
func accessCommand(dir, action string, args []string) error {
	if action == "shell" {
		if len(args) != 1 {
			return termout.Usage("jara shell MACHINE")
		}
		conn, err := dialAccess(dir, access.Header(args[0]))
		if err != nil {
			return err
		}
		defer conn.Close()
		return access.Terminal(conn)
	}
	if len(args) < 2 || len(args) > 3 {
		return termout.Usage("jara forward MACHINE PORT [LOCAL_PORT]")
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
	conn, err := dialAccess(dir, header) // fails early when the port is closed
	if err != nil {
		return err
	}
	conn.Close()
	out := termout.Stdout()
	out.Success("Forwarding 127.0.0.1:%d to port %d on %s", local, port, args[0])
	out.Hint("Stop with Ctrl-C.")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return access.Listen(ctx, local, func() (net.Conn, error) { return dialAccess(dir, header) },
		func(format string, a ...any) { out.Info(format, a...) })
}
