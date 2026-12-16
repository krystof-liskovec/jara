package access

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

// ServeForward connects the stream to a port on this machine's loopback
// interface.
func ServeForward(in *wire.Incoming, port int) {
	defer in.Close()
	if port < 1 || port > 65535 {
		in.Refuse(&wire.Error{Code: wire.CodeInvalidParams, Message: "invalid port"})
		return
	}
	target, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 10*time.Second)
	if err != nil {
		in.Refuse(wire.Errorf(wire.ReasonUnavailable, "nothing answers on port %d: %v", port, err))
		return
	}
	defer target.Close()
	if in.Accept() != nil {
		return
	}
	Splice(in, target)
}

// Splice copies between two connections until either side ends.
func Splice(a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(a, b); done <- struct{}{} }()
	go func() { _, _ = io.Copy(b, a); done <- struct{}{} }()
	<-done
}

// Listen accepts connections on 127.0.0.1:local until ctx ends and
// connects each through dial, a new stream to the worker's port.
func Listen(ctx context.Context, local int, dial func() (net.Conn, error), logf func(string, ...any)) error {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(local)))
	if err != nil {
		return fmt.Errorf("listen on port %d: %w", local, err)
	}
	go func() {
		<-ctx.Done()
		listener.Close()
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go func() {
			defer conn.Close()
			remote, err := dial()
			if err != nil {
				logf("forward: %v", err)
				return
			}
			defer remote.Close()
			Splice(conn, remote)
		}()
	}
}
