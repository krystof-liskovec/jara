// Package wire is the link between a machine and the control plane: one
// byte stream (an SSH session's stdin and stdout) multiplexed with yamux into
// streams that each start with a JSON header, and JSON-RPC 2.0 on the control
// stream. See docs/v2/link-protocol.md.
package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/hashicorp/yamux"
)

// Stream types.
const (
	StreamControl = "control"
	StreamSession = "session"
	StreamUI      = "ui"
	// StreamGitUpload and StreamGitReceive carry git upload-pack and
	// receive-pack on a workspace's mirror; StreamNative carries native
	// session files (see GitHeader and NativeHeader).
	StreamGitUpload  = "git-upload"
	StreamGitReceive = "git-receive"
	StreamNative     = "native"
	// StreamRelease carries one artifact of a release (see ReleaseHeader).
	StreamRelease = "release"
)

const maxHeaderBytes = 64 << 10

// Session is one multiplexed link.
type Session struct{ mux *yamux.Session }

// streamWindow is how much one stream may have in flight. yamux's default,
// 256 KiB, holds a transfer to about 5 MB/s at a 50 ms round trip; 16 MiB
// leaves the limit to SSH's own channel window. A receiver grants it, so
// each end's setting applies to what it receives.
const streamWindow = 16 << 20

// keepAliveInterval is how often the machine's end pings the control plane.
// A ping unanswered for the write timeout ends the link, so the machine
// notices a silently dead link, or a control plane that stopped answering,
// within 45 seconds. The control plane's end does not ping: the machine's
// heartbeats stop on a dead link, and it ends the link after OfflineAfter.
// SSH's own keepalives are left off, as these cover the whole path.
const keepAliveInterval = 15 * time.Second

func muxConfig(keepAlive bool) *yamux.Config {
	c := yamux.DefaultConfig()
	c.MaxStreamWindowSize = streamWindow
	c.EnableKeepAlive = keepAlive
	c.KeepAliveInterval = keepAliveInterval
	c.ConnectionWriteTimeout = 30 * time.Second
	c.LogOutput = io.Discard
	return c
}

// Client starts the machine's end of a link.
func Client(conn io.ReadWriteCloser) (*Session, error) {
	mux, err := yamux.Client(conn, muxConfig(true))
	return &Session{mux}, err
}

// Server starts the control plane's end of a link.
func Server(conn io.ReadWriteCloser) (*Session, error) {
	mux, err := yamux.Server(conn, muxConfig(false))
	return &Session{mux}, err
}

// Close ends the link and every stream on it.
func (s *Session) Close() error { return s.mux.Close() }

// Done is closed when the link ends.
func (s *Session) Done() <-chan struct{} { return s.mux.CloseChan() }

type reply struct {
	OK    bool   `json:"ok"`
	Error *Error `json:"error,omitempty"`
}

// Open opens a stream with header, which must have a "type" field, and
// waits for the other side to accept it.
func (s *Session) Open(header any) (net.Conn, error) {
	data, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	var probe struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(data, &probe) != nil || probe.Type == "" {
		return nil, fmt.Errorf("a stream header needs a type")
	}
	stream, err := s.mux.OpenStream()
	if err != nil {
		return nil, err
	}
	if _, err = stream.Write(append(data, '\n')); err != nil {
		stream.Close()
		return nil, err
	}
	line, err := readLine(stream)
	if err != nil {
		stream.Close()
		return nil, fmt.Errorf("open a %s stream: %w", probe.Type, err)
	}
	var r reply
	if err = json.Unmarshal(line, &r); err != nil {
		stream.Close()
		return nil, fmt.Errorf("open a %s stream: unexpected answer", probe.Type)
	}
	if !r.OK {
		stream.Close()
		if r.Error == nil {
			r.Error = &Error{Code: CodeServer, Message: "refused"}
		}
		return nil, r.Error
	}
	return stream, nil
}

// Incoming is a stream the other side opened, not yet accepted.
type Incoming struct {
	net.Conn
	Type   string
	Header json.RawMessage
}

// Accept waits for the other side to open a stream and reads its header.
func (s *Session) Accept() (*Incoming, error) {
	for {
		stream, err := s.mux.AcceptStream()
		if err != nil {
			return nil, err
		}
		line, err := readLine(stream)
		if err != nil {
			stream.Close()
			continue
		}
		var probe struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &probe) != nil || probe.Type == "" {
			_ = writeReply(stream, reply{Error: Errorf(ReasonNotPermitted, "invalid stream header")})
			stream.Close()
			continue
		}
		return &Incoming{Conn: stream, Type: probe.Type, Header: line}, nil
	}
}

// Decode reads the header into v.
func (in *Incoming) Decode(v any) error { return json.Unmarshal(in.Header, v) }

// Accept tells the opener the stream is accepted; the payload follows.
func (in *Incoming) Accept() error { return writeReply(in.Conn, reply{OK: true}) }

// Refuse tells the opener why the stream is refused, and closes it.
func (in *Incoming) Refuse(err error) {
	var e *Error
	if !errors.As(err, &e) {
		e = &Error{Code: CodeServer, Message: err.Error()}
	}
	_ = writeReply(in.Conn, reply{Error: e})
	in.Conn.Close()
}

func writeReply(w io.Writer, r reply) error {
	data, _ := json.Marshal(r)
	_, err := w.Write(append(data, '\n'))
	return err
}

// readLine reads one line byte by byte, so nothing after it is consumed.
func readLine(r io.Reader) ([]byte, error) {
	var line bytes.Buffer
	var b [1]byte
	for line.Len() < maxHeaderBytes {
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return nil, err
		}
		if b[0] == '\n' {
			return line.Bytes(), nil
		}
		line.WriteByte(b[0])
	}
	return nil, fmt.Errorf("stream header too long")
}

// Pipe joins a reader and a writer, such as a child process's stdout and
// stdin, into one connection.
func Pipe(r io.ReadCloser, w io.WriteCloser) io.ReadWriteCloser { return pipe{r, w} }

type pipe struct {
	io.ReadCloser
	w io.WriteCloser
}

func (p pipe) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p pipe) Close() error                { return errors.Join(p.w.Close(), p.ReadCloser.Close()) }
