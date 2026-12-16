package jara

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/wire"
)

// WorkerHost runs a v2 machine's sessions with v1's session daemon: one
// daemon per workspace, reached through its socket. cmd/jara installs it as
// machine.SessionHost.
type WorkerHost struct{}

// Prepare clones the workspace on first use and checks out its branch. A
// workspace with a checkpoint starts from an empty repository instead: the
// machine fetches everything from the workspace's mirror, so it needs no
// access to the origin, and a copied folder has none.
func (WorkerHost) Prepare(_ context.Context, p wire.PrepareParams) (wire.PrepareResult, error) {
	if p.Kind != "git" && p.Kind != "copy" {
		return wire.PrepareResult{}, fmt.Errorf("unknown workspace kind %q", p.Kind)
	}
	origin := ""
	if p.Origin != "" {
		var err error
		if origin, err = workerOrigin(p.Origin); err != nil {
			return wire.PrepareResult{}, err
		}
	}
	if p.Checkpoint != nil {
		if existing, err := workspaceInfo(p.Workspace); err == nil && existing.Ready && existing.URL == origin {
			return wire.PrepareResult{Path: existing.Path, AppliedSeq: p.CheckpointSeq}, nil // the checkpoint is restored next
		}
		w, err := initMirrorWorkspace(p.Workspace, p.Name, origin)
		if err != nil {
			return wire.PrepareResult{}, err
		}
		return wire.PrepareResult{Path: w.Path, AppliedSeq: p.CheckpointSeq}, nil
	}
	if origin == "" {
		return wire.PrepareResult{}, fmt.Errorf("%s has neither an origin nor a checkpoint to start from", p.Name)
	}
	w, err := cloneOriginWorkspace(p.Workspace, p.Name, origin)
	if err != nil {
		return wire.PrepareResult{}, err
	}
	if p.Branch != "" && p.Branch != w.Branch {
		if strings.HasPrefix(p.Branch, "-") {
			return wire.PrepareResult{}, fmt.Errorf("invalid branch %q", p.Branch)
		}
		if err = runGit(w.Path, "checkout", p.Branch); err != nil {
			return wire.PrepareResult{}, fmt.Errorf("check out %s: %w", p.Branch, err)
		}
	}
	return wire.PrepareResult{Path: w.Path, AppliedSeq: p.CheckpointSeq}, nil
}

// workerOrigin checks an origin the owner set on the control plane: what v1
// accepts, and also an absolute file:// URL on the machine.
func workerOrigin(origin string) (string, error) {
	if u, err := url.Parse(origin); err == nil && u.Scheme == "file" && u.Host == "" && strings.HasPrefix(u.Path, "/") &&
		u.RawQuery == "" && u.Fragment == "" && !strings.ContainsAny(origin, "\x00\r\n") {
		return u.String(), nil
	}
	return validateRepositoryCloneURL(origin)
}

// Start starts the workspace's session daemon, or keeps a running one. The
// router keeps a record of every conversation, so it can move.
func (WorkerHost) Start(_ context.Context, p wire.StartParams) error {
	if err := os.Setenv(agentrouter.PortableThreadsEnv, "1"); err != nil {
		return err
	}
	if err := writeSessionConfig(p.Workspace, p.Session); err != nil {
		return err
	}
	q := Request{UserInterface: "jara", ID: p.Workspace, Conversation: p.Conversation, Continue: p.Note, Headless: true}
	if p.Agent != "" {
		q.Runtime, q.AgentExplicit = p.Agent, true
	}
	conn, managed, err := ensureChatDaemon(q)
	if err != nil {
		return err
	}
	if managed {
		return fmt.Errorf("the workspace already has a session that Jara does not manage")
	}
	return conn.Close()
}

// Stop asks the session daemon to stop, and waits for it to.
func (WorkerHost) Stop(ctx context.Context, workspace, mode string) error {
	if !chatDaemonRunning(workspace) {
		return nil
	}
	method := "jara/stop"
	if mode == wire.StopDrain || mode == wire.StopRelease {
		method = "jara/handoff" // ends after the running turn
	}
	if err := sendDaemonControl(workspace, method); err != nil && chatDaemonRunning(workspace) {
		return err
	}
	for chatDaemonRunning(workspace) {
		select {
		case <-ctx.Done():
			return fmt.Errorf("the session did not stop: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

// sendDaemonControl sends one control message to a session daemon as a
// registered window: after its jara/ready.
func sendDaemonControl(workspace, method string) error {
	conn, err := connectExistingChatDaemon(workspace)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err = bufio.NewReader(conn).ReadString('\n'); err != nil {
		return err
	}
	if err = json.NewEncoder(conn).Encode(map[string]string{"method": method}); err != nil {
		return err
	}
	_, _ = conn.Read(make([]byte, 1)) // returns once the daemon closes the window
	return nil
}

// State reports the session: ended, busy with a turn, or idle.
func (WorkerHost) State(workspace string) string {
	if !chatDaemonRunning(workspace) {
		return wire.StateEnded
	}
	if state, ok := readChatDaemonState(workspace); ok && state.ActiveTurn {
		return wire.StateBusy
	}
	return wire.StateIdle
}

// Attach carries one window to the session daemon until either side ends.
func (WorkerHost) Attach(ctx context.Context, workspace string, window io.ReadWriteCloser) error {
	defer window.Close()
	conn, err := connectExistingChatDaemon(workspace)
	if err != nil {
		_ = json.NewEncoder(window).Encode(map[string]any{"method": "jara/ready", "params": remoteChatServerReady{Error: err.Error()}})
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	return pipeWindow(window, conn)
}

// pipeWindow copies both ways until one side ends, then closes both.
func pipeWindow(window io.ReadWriteCloser, conn net.Conn) error {
	done := make(chan error, 2)
	go func() {
		_, err := io.Copy(conn, window)
		done <- err
	}()
	go func() {
		_, err := io.Copy(window, conn)
		done <- err
	}()
	err := <-done
	_ = conn.Close()
	_ = window.Close()
	<-done
	if err != nil && strings.Contains(err.Error(), "closed") {
		return nil
	}
	return err
}

// initMirrorWorkspace makes an empty repository for a workspace whose
// content comes from its mirror, with origin as its remote when it has one.
func initMirrorWorkspace(id, name, origin string) (Workspace, error) {
	if !nameRE.MatchString(id) {
		return Workspace{}, fmt.Errorf("invalid workspace ID")
	}
	unlock, err := lockWorkspace(id)
	if err != nil {
		return Workspace{}, err
	}
	defer unlock()
	destination, err := workspacePath(id)
	if err != nil {
		return Workspace{}, err
	}
	if _, err = os.Lstat(destination); err == nil {
		return Workspace{}, fmt.Errorf("destination already exists and does not match this workspace: %s", destination)
	}
	if err = runGit("", "init", "-q", destination); err != nil {
		_ = os.RemoveAll(destination)
		return Workspace{}, err
	}
	if origin != "" {
		if err = runGit(destination, "remote", "add", "origin", origin); err != nil {
			_ = os.RemoveAll(destination)
			return Workspace{}, err
		}
	}
	workspace := Workspace{ID: id, Name: name, Path: destination, URL: origin, Created: time.Now().UTC().Format(time.RFC3339), Ready: true}
	if err = fsutil.WriteJSON(destination+".json", workspace); err != nil {
		_ = os.RemoveAll(destination)
		return Workspace{}, err
	}
	return workspace, nil
}
