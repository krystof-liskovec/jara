package machine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

// RunWindow runs Jara's chat interface on a window; cmd/jara sets it.
var RunWindow func(conn net.Conn, reconnect func() (net.Conn, error), conversation string, newConversation bool) error

func socketPath(dir string) string { return filepath.Join(dir, "machine.sock") }

// localRequest is what a client's interface asks the process holding the
// link, over socketPath.
type localRequest struct {
	Action    string `json:"action"` // wire.UIWindow, wire.UIWorkspaces, or a git stream type
	Workspace string `json:"workspace,omitempty"`
	Open      bool   `json:"open,omitempty"`
	On        string `json:"on,omitempty"`
	Prefer    bool   `json:"prefer,omitempty"`
	Epoch     int64  `json:"epoch,omitempty"`   // with a git stream type
	Version   string `json:"version,omitempty"` // with wire.StreamRelease, whose artifact is Workspace
	// Access is a shell or forward header, with wire.StreamShell or StreamForward.
	Access json.RawMessage `json:"access,omitempty"`
	// Credential is what a session's agent router asks a worker for.
	Credential *wire.CredentialParams `json:"credential,omitempty"`
	// Usage is a session's Claude Code usage report, with wire.MethodUsageReport.
	Usage json.RawMessage `json:"usage,omitempty"`
	// Agent is the package to fetch, with wire.StreamAgent.
	Agent *wire.AgentArtifact `json:"agent,omitempty"`
	// Versions are the agent versions to take, with wire.MethodAgentsUpdate.
	Versions map[string]string `json:"versions,omitempty"`
	// Siblings is what a session asks, with wire.MethodSiblings or
	// MethodSiblingChanges.
	Siblings *wire.SiblingsParams `json:"siblings,omitempty"`
	// Add and Checkpoint go into the ui header (see wire.UIHeader).
	Add        *wire.AddParams        `json:"add,omitempty"`
	Checkpoint *wire.CheckpointParams `json:"checkpoint,omitempty"`
	// Admin is a launcher's owner command, with wire.UIAdmin.
	Admin json.RawMessage `json:"admin,omitempty"`
}

// serveLocal lets this client's interfaces reach the control plane through
// the link: each request becomes a ui stream.
func serveLocal(ctx context.Context, dir, machineID string, current *atomic.Pointer[wire.Session], sess *sessions, logger *log.Logger) {
	path := socketPath(dir)
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		logger.Printf("serve this client's interfaces: %v", err)
		return
	}
	defer os.Remove(path)
	_ = os.Chmod(path, 0600)
	go func() {
		<-ctx.Done()
		listener.Close()
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go serveLocalConn(ctx, conn, machineID, current, sess)
	}
}

func serveLocalConn(ctx context.Context, conn net.Conn, machineID string, current *atomic.Pointer[wire.Session], sess *sessions) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := wire.ReadLine(conn)
	_ = conn.SetReadDeadline(time.Time{})
	var r localRequest
	if err != nil || json.Unmarshal(line, &r) != nil {
		return
	}
	fail := func(err error) {
		_ = wire.WriteJSONLine(conn, map[string]any{"method": "jara/error", "params": map[string]string{"message": err.Error()}})
	}
	if r.Action == localLinkedAs {
		answerLinkedAs(conn, machineID)
		return
	}
	if r.Action == localImportMoved && sess != nil {
		go sess.importMoved()
		_ = wire.WriteJSONLine(conn, map[string]any{"result": struct{}{}})
		return
	}
	session := current.Load()
	if r.Action == wire.StreamGitUpload || r.Action == wire.StreamGitReceive {
		serveLocalGit(conn, session, r)
		return
	}
	if r.Action == wire.StreamRelease {
		serveLocalRelease(conn, session, r)
		return
	}
	if r.Action == wire.StreamAgent && r.Agent != nil {
		serveLocalAgent(conn, session, *r.Agent)
		return
	}
	if r.Action == wire.MethodAgentsUpdate && sess != nil { // fetching takes minutes
		sess.forwardControl(ctx, conn, r.Action, wire.AgentsUpdateParams{Versions: r.Versions}, 30*time.Minute)
		return
	}
	if r.Action == wire.MethodUpdateStatus && sess != nil {
		sess.forwardControl(ctx, conn, r.Action, nil, 30*time.Second)
		return
	}
	if (r.Action == wire.MethodSiblings || r.Action == wire.MethodSiblingChanges) && r.Siblings != nil && sess != nil {
		sess.forwardControl(ctx, conn, r.Action, r.Siblings, 90*time.Second)
		return
	}
	if r.Action == wire.MethodCredentialLease && r.Credential != nil && sess != nil {
		sess.lendCredential(ctx, conn, *r.Credential)
		return
	}
	if (r.Action == wire.MethodUsageRead || r.Action == wire.MethodUsageReport) && sess != nil {
		sess.forwardUsage(ctx, conn, r)
		return
	}
	if r.Action == wire.MethodLinkLatency {
		answerLinkLatency(conn, session)
		return
	}
	if r.Action == wire.StreamShell || r.Action == wire.StreamForward {
		serveLocalAccess(conn, session, r)
		return
	}
	if r.Action == wire.UIServe && sess != nil {
		if err := sess.tellServes(); err != nil {
			fail(err)
			return
		}
		_ = wire.WriteJSONLine(conn, struct{}{})
		return
	}
	if session == nil && r.Action == wire.UIAdd && r.Add != nil && sess != nil && sess.host != nil {
		added, err := sess.addOffline(*r.Add)
		if err != nil {
			fail(err)
			return
		}
		_ = wire.WriteJSONLine(conn, added)
		return
	}
	if session == nil && r.Action == wire.UIWindow && sess != nil {
		if err = sess.localWindow(ctx, r, conn); err != nil {
			fail(err)
		}
		return
	}
	if session == nil {
		fail(fmt.Errorf("this client is not linked to the control plane now"))
		return
	}
	stream, err := session.Open(wire.UIHeader{Type: wire.StreamUI, Action: r.Action, Workspace: r.Workspace, Open: r.Open, On: r.On, Prefer: r.Prefer,
		Add: r.Add, Checkpoint: r.Checkpoint, Admin: r.Admin})
	if err != nil {
		fail(err)
		return
	}
	defer stream.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(stream, conn); done <- struct{}{} }()
	go func() { _, _ = io.Copy(conn, stream); done <- struct{}{} }()
	<-done
}

func dialLocal(dir string, r localRequest) (net.Conn, error) {
	conn, err := net.Dial("unix", socketPath(dir))
	if err != nil {
		if _, loadErr := Load(dir); errors.Is(loadErr, ErrNotJoined) {
			return nil, loadErr
		}
		return nil, termout.Wrap(err, "The Jara daemon is not running, so this client has no link to the control plane",
			"Start it with `jara daemon install`, or see `jara daemon status`")
	}
	if err = wire.WriteJSONLine(conn, r); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// Window opens a window on workspace through this client's link.
func Window(dir, workspace string, open bool) (net.Conn, error) {
	return dialLocal(dir, localRequest{Action: wire.UIWindow, Workspace: workspace, Open: open})
}

// OpenWindow is Window on a workspace started where on says: a worker's
// name, "here" for this client's folder, or "" for this client when it has
// the workspace's folder and the workspace is not running elsewhere, and
// a worker otherwise.
func OpenWindow(dir, workspace, on string) (net.Conn, error) {
	r := localRequest{Action: wire.UIWindow, Workspace: workspace, Open: true, On: on}
	switch on {
	case "here":
		r.On = wire.OnHere
	case "":
		if _, ok := Folder(dir, workspace); ok {
			r.On, r.Prefer = wire.OnHere, true
		}
	}
	return dialLocal(dir, r)
}

// uiCall asks the control plane through this client's link and reads its
// one-line answer into v.
func uiCall(dir string, r localRequest, v any) error {
	conn, err := dialLocal(dir, r)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(time.Minute))
	// An answer may carry a patch or many conversations: more than a
	// stream header may have.
	lines := protocol.NewLineScanner(conn)
	if !lines.Scan() {
		return fmt.Errorf("the control plane did not answer: %w", errors.Join(lines.Err(), io.ErrUnexpectedEOF))
	}
	return decodeUIAnswer(lines.Bytes(), v)
}

// readUIAnswer reads the control plane's one-line answer on a ui stream
// into v, or the error it sent instead.
func readUIAnswer(conn net.Conn, v any) error {
	line, err := wire.ReadLine(conn)
	if err != nil {
		return fmt.Errorf("the control plane did not answer: %w", err)
	}
	return decodeUIAnswer(line, v)
}

func decodeUIAnswer(line []byte, v any) error {
	var failure struct {
		Method string `json:"method"`
		Params struct {
			Message string `json:"message"`
		} `json:"params"`
	}
	if json.Unmarshal(line, &failure) == nil && failure.Method == "jara/error" {
		return errors.New(failure.Params.Message)
	}
	if err := json.Unmarshal(line, v); err != nil {
		return fmt.Errorf("invalid answer from the control plane")
	}
	return nil
}

// Workspaces lists the control plane's workspaces through this client's link.
func Workspaces(dir string) ([]wire.WorkspaceInfo, error) {
	var list []wire.WorkspaceInfo
	err := uiCall(dir, localRequest{Action: wire.UIWorkspaces}, &list)
	return list, err
}

// answerLinkLatency pings the control plane over the link, for a window's
// /status.
func answerLinkLatency(conn net.Conn, session *wire.Session) {
	if session == nil {
		_ = wire.WriteJSONLine(conn, map[string]string{"error": "this machine is not linked to the control plane now"})
		return
	}
	rtt, err := session.Ping()
	if err != nil {
		_ = wire.WriteJSONLine(conn, map[string]string{"error": err.Error()})
		return
	}
	_ = wire.WriteJSONLine(conn, map[string]any{"result": wire.LinkLatencyResult{Millis: float64(rtt) / float64(time.Millisecond)}})
}

// LinkLatency is this machine's round trip to the control plane, which its
// daemon measures over the link.
func LinkLatency(dir string) (time.Duration, error) {
	return wire.LinkLatencyAt(socketPath(dir))
}
