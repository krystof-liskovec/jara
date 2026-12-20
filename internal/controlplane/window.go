package controlplane

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

var windowCount atomic.Int64

// attach opens a window on workspace's running session: a session stream
// to the machine holding its lease, carrying the window protocol.
func (s *Server) attach(ctx context.Context, name string) (net.Conn, error) {
	w, err := s.store.Workspace(ctx, name)
	if err != nil {
		return nil, notFound(err, "workspace", name)
	}
	lease, err := s.store.Lease(ctx, w.ID)
	if err == nil {
		lease, err = s.waitPrepared(ctx, lease)
	}
	if err != nil || !lease.Active() {
		return nil, fmt.Errorf("%s is not running: jara-cp open %s", w.Name, w.Name)
	}
	holder := s.linkOf(lease.Machine)
	if holder == nil {
		return nil, wire.Errorf(wire.ReasonUnavailable, "the machine running %s is not linked now", w.Name)
	}
	if holder.limited {
		return nil, wire.Errorf(wire.ReasonUpgradeRequired, "the machine running %s runs a Jara too old for this control plane", w.Name)
	}
	window := fmt.Sprintf("cp-%d", windowCount.Add(1))
	return holder.session.Open(wire.SessionHeader{Type: wire.StreamSession, Workspace: w.ID, Epoch: lease.Epoch, Window: window})
}

// promptTimeout bounds one prompt's turn.
var promptTimeout = 30 * time.Minute

// runPrompt runs one turn through a window and returns the agent's
// messages. It continues the session's conversation, or starts one.
func runPrompt(ctx context.Context, conn net.Conn, prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, promptTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	lines := bufio.NewScanner(conn)
	lines.Buffer(make([]byte, 64<<10), 64<<20)
	type message struct {
		ID     json.RawMessage `json:"id,omitempty"`
		Method string          `json:"method,omitempty"`
		Params json.RawMessage `json:"params,omitempty"`
		Result json.RawMessage `json:"result,omitempty"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error,omitempty"`
	}
	next := func() (message, error) {
		if !lines.Scan() {
			if ctx.Err() != nil {
				return message{}, fmt.Errorf("the turn took longer than %s", promptTimeout)
			}
			return message{}, fmt.Errorf("the session closed the window")
		}
		var m message
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			return m, fmt.Errorf("invalid message from the session")
		}
		return m, nil
	}
	send := func(v any) error { return wire.WriteJSONLine(conn, v) }
	var texts []string
	collect := func(m message) error {
		switch m.Method {
		case "item/completed":
			var p struct {
				Item struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"item"`
			}
			if json.Unmarshal(m.Params, &p) == nil && p.Item.Type == "agentMessage" {
				texts = append(texts, p.Item.Text)
			}
		}
		if len(m.ID) > 0 && m.Method != "" { // the agent asks; a prompt cannot answer
			return send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "this window cannot answer " + m.Method}})
		}
		return nil
	}
	call := func(id, method string, params any) (json.RawMessage, error) {
		if err := send(map[string]any{"id": id, "method": method, "params": params}); err != nil {
			return nil, err
		}
		for {
			m, err := next()
			if err != nil {
				return nil, err
			}
			if string(m.ID) == `"`+id+`"` && m.Method == "" {
				if m.Error != nil {
					return nil, fmt.Errorf("%s: %s", method, m.Error.Message)
				}
				return m.Result, nil
			}
			if err = collect(m); err != nil {
				return nil, err
			}
		}
	}

	first, err := next()
	if err != nil {
		return "", err
	}
	var ready struct {
		CWD          string `json:"cwd"`
		Conversation string `json:"conversation"`
		Initialized  bool   `json:"initialized"`
		ActiveTurn   bool   `json:"active_turn"`
		Error        string `json:"error"`
	}
	if first.Method != "jara/ready" || json.Unmarshal(first.Params, &ready) != nil {
		return "", fmt.Errorf("the session did not greet the window")
	}
	if ready.Error != "" {
		return "", fmt.Errorf("the session: %s", ready.Error)
	}
	if ready.ActiveTurn {
		return "", wire.Errorf(wire.ReasonBusy, "the agent is working on another turn")
	}
	if !ready.Initialized {
		if _, err = call("cp-init", "initialize", map[string]any{"clientInfo": map[string]string{"name": "jara-cp", "version": "1"}}); err != nil {
			return "", err
		}
		if err = send(map[string]any{"method": "initialized"}); err != nil {
			return "", err
		}
	}
	var thread struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	var result json.RawMessage
	if ready.Conversation != "" {
		result, err = call("cp-thread", "thread/resume", map[string]any{"threadId": ready.Conversation})
	} else {
		result, err = call("cp-thread", "thread/start", map[string]any{"cwd": ready.CWD})
	}
	if err != nil {
		return "", err
	}
	if json.Unmarshal(result, &thread) != nil || thread.Thread.ID == "" {
		return "", fmt.Errorf("the session started no conversation")
	}
	if _, err = call("cp-turn", "turn/start", map[string]any{"threadId": thread.Thread.ID,
		"input": []any{map[string]any{"type": "text", "text": prompt, "text_elements": []any{}}}}); err != nil {
		return "", err
	}
	for {
		m, err := next()
		if err != nil {
			return strings.Join(texts, "\n"), err
		}
		if err = collect(m); err != nil {
			return "", err
		}
		if m.Method == "turn/completed" {
			var p struct {
				Turn struct {
					Status string `json:"status"`
				} `json:"turn"`
			}
			_ = json.Unmarshal(m.Params, &p)
			if p.Turn.Status != "" && p.Turn.Status != "completed" {
				return strings.Join(texts, "\n"), fmt.Errorf("the turn ended %s", p.Turn.Status)
			}
			return strings.Join(texts, "\n"), nil
		}
	}
}

// RunWindow runs Jara's chat interface on a window connection, on a
// conversation (the session's current one when empty, or a new one);
// reconnect opens a new window after the session closed this one. cmd/jara
// sets it (package jara has the interface and cannot be imported here).
var RunWindow func(conn net.Conn, reconnect func() (net.Conn, error), conversation string, newConversation bool) error

// LauncherBehind tells the interface whether the launcher shows again when
// its window ends, so /menu can go back to it; cmd/jara sets it.
var LauncherBehind = func(bool) {}

// serveWindow carries conn as a window on workspace's session, starting
// the workspace first as open says, unless it is nil. A failure reaches
// the window as jara/error, which the interface shows.
func (s *Server) serveWindow(ctx context.Context, conn net.Conn, workspace string, open *openOptions) {
	defer conn.Close()
	fail := func(err error) {
		_ = wire.WriteJSONLine(conn, map[string]any{"method": "jara/error", "params": map[string]string{"message": err.Error()}})
	}
	if open != nil {
		if _, err := s.open(ctx, workspace, *open); err != nil {
			fail(err)
			return
		}
	}
	stream, err := s.attach(ctx, workspace)
	if err != nil {
		fail(err)
		return
	}
	defer stream.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(stream, conn); done <- struct{}{} }()
	go func() { _, _ = io.Copy(conn, stream); done <- struct{}{} }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// workspaceInfos lists the workspaces for a client's interface.
func (s *Server) workspaceInfos(ctx context.Context) ([]wire.WorkspaceInfo, error) {
	list, err := s.store.Workspaces(ctx)
	if err != nil {
		return nil, err
	}
	out := []wire.WorkspaceInfo{}
	for _, w := range list {
		status, err := s.workspaceStatus(ctx, w)
		if err != nil {
			return nil, err
		}
		info := wire.WorkspaceInfo{ID: w.ID, Name: w.Name, Session: status.Session}
		if status.Lease != nil && status.Lease.Active() {
			info.Machine = status.Machine
		}
		out = append(out, info)
	}
	return out, nil
}

// serveStreams serves the streams a machine opens: a client's ui streams.
func (s *Server) serveStreams(ctx context.Context, l *link) {
	for {
		in, err := l.session.Accept()
		if err != nil {
			return
		}
		if l.limited && !limitedStreams[in.Type] {
			in.Refuse(wire.Errorf(wire.ReasonUpgradeRequired, "this machine's Jara is too old for the control plane; update it"))
			continue
		}
		switch in.Type {
		case wire.StreamGitUpload, wire.StreamGitReceive:
			go s.serveGit(ctx, l, in)
			continue
		case wire.StreamNative:
			go s.serveNative(ctx, l, in)
			continue
		case wire.StreamRelease:
			go s.serveRelease(ctx, l, in)
			continue
		case wire.StreamAgent:
			go s.serveAgent(ctx, l, in)
			continue
		case wire.StreamShell, wire.StreamForward:
			go s.relayAccess(ctx, l, in)
			continue
		}
		if in.Type != wire.StreamUI || l.machine.Role != "client" {
			in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "%s streams are not served to a %s", in.Type, l.machine.Role))
			continue
		}
		var h wire.UIHeader
		if err = in.Decode(&h); err != nil {
			in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "invalid ui header"))
			continue
		}
		go s.serveUI(ctx, l, in, h)
	}
}

func (s *Server) serveUI(ctx context.Context, l *link, in *wire.Incoming, h wire.UIHeader) {
	switch h.Action {
	case wire.UIWorkspaces:
		list, err := s.workspaceInfos(ctx)
		if err != nil {
			in.Refuse(wire.Errorf(wire.ReasonUnavailable, "%v", err))
			return
		}
		if in.Accept() == nil {
			_ = wire.WriteJSONLine(in, list)
		}
		in.Close()
	case wire.UIAdd, wire.UICommit, wire.UIRelease:
		s.serveClientAdd(ctx, l, in, h)
	case wire.UIAdmin:
		s.serveClientAdmin(ctx, l, in, h.Admin)
	case wire.UIExport:
		s.serveExport(ctx, l, in, h.Workspace)
	case wire.UIImport:
		s.serveImport(ctx, l, in)
	case wire.UIWindow:
		if in.Accept() != nil {
			in.Close()
			return
		}
		s.log.Printf("%s: window on %s", l.machine.Name, h.Workspace)
		var open *openOptions
		if h.Open {
			open = &openOptions{On: h.On, Prefer: h.Prefer}
			if h.On == wire.OnHere {
				if l.machine.Role != cpstore.RoleClient {
					_ = wire.WriteJSONLine(in, map[string]any{"method": "jara/error", "params": map[string]string{"message": "only a client runs workspaces in its own folders"}})
					in.Close()
					return
				}
				open.On, open.Client = "", l
			} else if client := s.clientNamed(ctx, h.On); client != nil {
				open.On, open.Client = "", client // in that client's own folder
			}
		}
		s.serveWindow(ctx, in, h.Workspace, open)
	default:
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "unknown ui action %q", h.Action))
	}
}

// Window connects a command on this host to a window on workspace.
func Window(home, workspace string, open bool) (net.Conn, error) {
	return dial(home, request{Op: "window", Workspace: workspace, Open: open})
}

// WindowOn is Window, starting the workspace on machine (a worker, or a
// client in its folder) when it does not run.
func WindowOn(home, workspace, machine string) (net.Conn, error) {
	return dial(home, request{Op: "window", Workspace: workspace, Open: true, On: machine})
}
