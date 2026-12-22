package wire

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// JSON-RPC error codes.
const (
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeServer         = -32000
)

// Reasons in Error.Data, which machines act on.
const (
	ReasonStaleEpoch      = "stale_epoch"
	ReasonUpgradeRequired = "upgrade_required"
	ReasonRevoked         = "revoked"
	ReasonNotPermitted    = "not_permitted"
	ReasonBusy            = "busy"
	ReasonGap             = "gap"
	ReasonRepair          = "repair"
	ReasonUnavailable     = "unavailable"
)

// Error is a JSON-RPC error.
type Error struct {
	Code    int        `json:"code"`
	Message string     `json:"message"`
	Data    *ErrorData `json:"data,omitempty"`
}

// ErrorData says why, for errors a machine acts on.
type ErrorData struct {
	Reason   string `json:"reason"`
	Expected int64  `json:"expected,omitempty"` // with ReasonGap: the seq to resend from; ReasonStaleEpoch: the lowest epoch taken
}

func (e *Error) Error() string { return e.Message }

// Reason returns the error's reason, or "".
func (e *Error) Reason() string {
	if e == nil || e.Data == nil {
		return ""
	}
	return e.Data.Reason
}

// Errorf makes an error with a reason.
func Errorf(reason, format string, args ...any) *Error {
	return &Error{Code: CodeServer, Message: fmt.Sprintf(format, args...), Data: &ErrorData{Reason: reason}}
}

// ReasonOf returns the reason of err, when it is an *Error.
func ReasonOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason()
	}
	return ""
}

type message struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
	Z       string          `json:"z,omitempty"` // a compressed message
}

// Handler answers a request, or takes a notification (its result is then
// ignored). Notifications are handled in order, one at a time; requests
// concurrently.
type Handler func(ctx context.Context, method string, params json.RawMessage, notification bool) (any, error)

// Conn is JSON-RPC 2.0 over a stream, one message per line. Messages above
// compressAbove bytes travel zstd-compressed as {"z": base64}.
type Conn struct {
	rw      io.ReadWriteCloser
	handler Handler
	writeMu sync.Mutex
	mu      sync.Mutex
	next    int64
	pending map[string]chan message
	closed  chan struct{}
	err     error
	plain   bool // never compress: the other side is not Jara
}

const compressAbove = 4 << 10
const maxMessageBytes = 64 << 20

var (
	encoder, _ = zstd.NewWriter(nil)
	decoder, _ = zstd.NewReader(nil, zstd.WithDecoderMaxMemory(maxMessageBytes))
)

// NewConn starts serving rw; it ends when rw fails or Close is called.
func NewConn(rw io.ReadWriteCloser, handler Handler) *Conn {
	c := &Conn{rw: rw, handler: handler, pending: map[string]chan message{}, closed: make(chan struct{})}
	go c.serve()
	return c
}

// NewPlainConn is NewConn for a peer that is not Jara, such as `codex
// app-server`: messages are never compressed.
func NewPlainConn(rw io.ReadWriteCloser, handler Handler) *Conn {
	c := &Conn{rw: rw, handler: handler, pending: map[string]chan message{}, closed: make(chan struct{}), plain: true}
	go c.serve()
	return c
}

// Done is closed when the connection ends; Err then says why.
func (c *Conn) Done() <-chan struct{} { return c.closed }

// Err is why the connection ended.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close ends the connection.
func (c *Conn) Close() error { return c.rw.Close() }

func (c *Conn) write(m message) error {
	m.JSONRPC = "2.0"
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(data) > compressAbove && !c.plain {
		data, _ = json.Marshal(message{Z: base64.StdEncoding.EncodeToString(encoder.EncodeAll(data, nil))})
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.rw.Write(append(data, '\n'))
	return err
}

// Call sends a request and decodes its result into result (when not nil).
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.next++
	id := strconv.FormatInt(c.next, 10)
	answer := make(chan message, 1)
	c.pending[id] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	if err = c.write(message{ID: json.RawMessage(id), Method: method, Params: raw}); err != nil {
		return err
	}
	select {
	case m := <-answer:
		if m.Error != nil {
			return m.Error
		}
		if result != nil {
			return json.Unmarshal(m.Result, result)
		}
		return nil
	case <-c.closed:
		return fmt.Errorf("%s: the link closed", method)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Notify sends a notification.
func (c *Conn) Notify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.write(message{Method: method, Params: raw})
}

func (c *Conn) serve() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := bufio.NewReaderSize(c.rw, 64<<10)
	var err error
	for {
		var m message
		if m, err = readMessage(r); err != nil {
			break
		}
		switch {
		case m.Method != "" && len(m.ID) == 0:
			c.handle(ctx, m, true)
		case m.Method != "":
			go c.handle(ctx, m, false)
		default:
			c.mu.Lock()
			answer := c.pending[string(m.ID)]
			c.mu.Unlock()
			if answer != nil {
				answer <- m
			}
		}
	}
	c.mu.Lock()
	c.err = err
	c.mu.Unlock()
	close(c.closed)
	c.rw.Close()
}

func (c *Conn) handle(ctx context.Context, m message, notification bool) {
	var result any
	err := &Error{Code: CodeMethodNotFound, Message: "unknown method " + m.Method}
	if c.handler != nil {
		var herr error
		result, herr = c.handler(ctx, m.Method, m.Params, notification)
		if herr == nil {
			err = nil
		} else if !errors.As(herr, &err) {
			err = &Error{Code: CodeServer, Message: herr.Error()}
		}
	}
	if notification {
		return
	}
	reply := message{ID: m.ID}
	if err != nil {
		reply.Error = err
	} else {
		data, merr := json.Marshal(result)
		if merr != nil {
			reply.Error = &Error{Code: CodeServer, Message: merr.Error()}
		} else {
			reply.Result = data
		}
	}
	_ = c.write(reply)
}

func readMessage(r *bufio.Reader) (message, error) {
	var m message
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > maxMessageBytes {
			return m, fmt.Errorf("message too long")
		}
		if err == nil {
			break
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return m, err
		}
	}
	line = bytes.TrimSpace(line)
	if err := json.Unmarshal(line, &m); err != nil {
		return m, fmt.Errorf("invalid message: %w", err)
	}
	if m.Z != "" {
		packed, err := base64.StdEncoding.DecodeString(m.Z)
		if err != nil {
			return m, fmt.Errorf("invalid compressed message")
		}
		data, err := decoder.DecodeAll(packed, nil)
		if err != nil {
			return m, fmt.Errorf("invalid compressed message: %w", err)
		}
		m = message{}
		if err = json.Unmarshal(data, &m); err != nil || m.Z != "" {
			return m, fmt.Errorf("invalid compressed message")
		}
	}
	return m, nil
}
