package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/wire"
)

// /compare reaches the control plane the way the launcher this window was
// opened from does: owner commands, and windows on other workspaces, which
// it drives without showing them.

type chatCompareBackend interface {
	Admin(controlplane.AdminRequest) (controlplane.AdminAnswer, error)
	// Window opens a window on workspace, starting it where the control
	// plane places it when open.
	Window(workspace string, open bool) (net.Conn, error)
}

type launcherCompareBackend struct{ b *controlplane.LauncherBackend }

func (l launcherCompareBackend) Admin(r controlplane.AdminRequest) (controlplane.AdminAnswer, error) {
	return l.b.Admin(r)
}

func (l launcherCompareBackend) Window(workspace string, open bool) (net.Conn, error) {
	return l.b.Window(workspace, "", open)
}

// chatCompareBackendFor is the backend of this process; nil when the
// window was not opened through a control plane's launcher. Tests replace it.
var chatCompareBackendFor = func() chatCompareBackend {
	if b := controlplane.WindowBackend(); b != nil && b.Admin != nil && b.Window != nil {
		return launcherCompareBackend{b}
	}
	return nil
}

// chatCompareCallTimeout bounds one request to a compared session.
var chatCompareCallTimeout = 2 * time.Minute

// chatCompareConn is a window on a compared workspace's session, spoken to
// directly: requests and their replies, nothing shown.
type chatCompareConn struct {
	conn    net.Conn
	scanner *protocol.LineScanner
	ready   remoteChatServerReady
	next    int
}

func dialChatCompare(b chatCompareBackend, workspace string, open bool) (*chatCompareConn, error) {
	conn, err := b.Window(workspace, open)
	if err != nil {
		return nil, err
	}
	c := &chatCompareConn{conn: conn, scanner: protocol.NewLineScanner(conn)}
	first, err := c.read()
	if err == nil {
		c.ready, err = decodeRemoteChatReady(first)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	if !c.ready.Initialized {
		if _, err = c.call("initialize", map[string]any{"clientInfo": map[string]string{"name": "jara-compare", "version": "1"}}); err != nil {
			conn.Close()
			return nil, err
		}
		_ = wire.WriteJSONLine(conn, map[string]string{"method": "initialized"})
	}
	return c, nil
}

func (c *chatCompareConn) read() (appMessage, error) {
	_ = c.conn.SetReadDeadline(time.Now().Add(chatCompareCallTimeout))
	if !c.scanner.Scan() {
		if err := c.scanner.Err(); err != nil {
			return appMessage{}, err
		}
		return appMessage{}, errors.New("the session closed the window")
	}
	var m appMessage
	if err := json.Unmarshal(c.scanner.Bytes(), &m); err != nil {
		return m, fmt.Errorf("invalid message from the session: %w", err)
	}
	return m, nil
}

// call sends a request and waits for its reply; the session's other
// messages are not for this window, and its requests are declined.
func (c *chatCompareConn) call(method string, params any) (json.RawMessage, error) {
	c.next++
	id := `"compare-` + strconv.Itoa(c.next) + `"`
	if err := wire.WriteJSONLine(c.conn, map[string]any{"id": json.RawMessage(id), "method": method, "params": params}); err != nil {
		return nil, err
	}
	for {
		m, err := c.read()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", method, err)
		}
		if m.Method != "" {
			if len(m.ID) > 0 {
				_ = wire.WriteJSONLine(c.conn, map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "this window cannot answer " + m.Method}})
			}
			continue
		}
		if string(m.ID) != id {
			continue
		}
		if m.Error != nil {
			return nil, fmt.Errorf("%s: %s", method, chatText(m.Error.Message))
		}
		return m.Result, nil
	}
}

// close leaves the session running, whatever its agent is doing.
func (c *chatCompareConn) close() {
	_ = wire.WriteJSONLine(c.conn, map[string]string{"method": "jara/detach"})
	c.conn.Close()
}

// A compare run is kept on this machine, by the workspace it started from,
// so /compare status and pick work after the window closes.
type chatCompareRun struct {
	Parent  string            `json:"parent"`
	Prompt  string            `json:"prompt"`
	Started time.Time         `json:"started"`
	Sides   []chatCompareSide `json:"sides"`
}

type chatCompareSide struct {
	Label     string `json:"label"` // A or B
	Agent     string `json:"agent"`
	Model     string `json:"model,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Base      string `json:"base,omitempty"` // the tree the worktree started from
	Thread    string `json:"thread,omitempty"`
	Error     string `json:"error,omitempty"` // why it did not start
}

func chatComparePath() string { return filepath.Join(fsutil.DataRoot(), "compare.json") }

func loadChatCompareRuns() map[string]chatCompareRun {
	runs := map[string]chatCompareRun{}
	if data, err := os.ReadFile(chatComparePath()); err == nil {
		_ = json.Unmarshal(data, &runs)
	}
	return runs
}

func loadChatCompareRun(parent string) (chatCompareRun, bool) {
	run, ok := loadChatCompareRuns()[parent]
	return run, ok
}

func saveChatCompareRun(run chatCompareRun, keep bool) error {
	runs := loadChatCompareRuns()
	if keep {
		runs[run.Parent] = run
	} else {
		delete(runs, run.Parent)
	}
	return fsutil.WriteJSON(chatComparePath(), runs)
}

func (r chatCompareRun) side(label string) (chatCompareSide, chatCompareSide, bool) {
	for i, side := range r.Sides {
		if side.Label == label && len(r.Sides) == 2 {
			return side, r.Sides[1-i], true
		}
	}
	return chatCompareSide{}, chatCompareSide{}, false
}
