package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
)

const chatDaemonStartupTimeout = 3 * time.Minute

type chatDaemonState struct {
	WorkspaceID  string `json:"workspace_id"`
	Workspace    string `json:"workspace"`
	CWD          string `json:"cwd"`
	Conversation string `json:"conversation,omitempty"`
	Agent        string `json:"agent,omitempty"` // the conversation's runtime, from its model
	Initialized  bool   `json:"initialized,omitempty"`
	ThreadLoaded bool   `json:"thread_loaded,omitempty"`
	ActiveTurn   bool   `json:"active_turn,omitempty"`
	// TurnThread is the conversation the running turn belongs to.
	TurnThread string `json:"turn_thread,omitempty"`
	// TurnID is the running turn, once its turn/started arrived, so a window
	// attaching mid-turn can interrupt it.
	TurnID          string `json:"turn_id,omitempty"`
	Attached        bool   `json:"attached,omitempty"`
	AttachedClients int    `json:"attached_clients,omitempty"`
	// ReconnectingClients counts attached clients that reconnect by themselves.
	ReconnectingClients int `json:"reconnecting_clients,omitempty"`
	// ClientPIDs are the processes of the other attached clients (0 when unknown).
	ClientPIDs []int `json:"client_pids,omitempty"`
	PID        int   `json:"pid"`
	CreatedAt  int64 `json:"created_at"`
	// opened lists the conversations windows opened in this session.
	opened map[string]bool
}

type chatDaemonPaths struct {
	socket, state, schedules, crunch, pid, start, log string
	cp                                                string // the CP's settings for the session
}

func chatDaemonPathSet(id string) (chatDaemonPaths, error) {
	if !nameRE.MatchString(id) {
		return chatDaemonPaths{}, fmt.Errorf("invalid workspace ID")
	}
	dir := filepath.Join(fsutil.DataRoot(), "chat")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return chatDaemonPaths{}, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return chatDaemonPaths{}, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return chatDaemonPaths{}, fmt.Errorf("chat session directory is unsafe")
	}
	base := filepath.Join(dir, id)
	paths := chatDaemonPaths{socket: base + ".sock", state: base + ".json", schedules: base + ".schedules.json", crunch: base + ".crunch.json", pid: base + ".pid", start: base + ".start", log: base + ".log", cp: base + ".cp.json"}
	if len(paths.socket) >= 100 {
		return chatDaemonPaths{}, fmt.Errorf("Jara data path is too long for a local chat socket")
	}
	return paths, nil
}

func chatDaemonPID(paths chatDaemonPaths) int {
	raw, err := os.ReadFile(paths.pid)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid < 2 || !chatProcessExists(pid) {
		_ = os.Remove(paths.pid)
		return 0
	}
	return pid
}

func readChatDaemonState(id string) (chatDaemonState, bool) {
	paths, err := chatDaemonPathSet(id)
	if err != nil {
		return chatDaemonState{}, false
	}
	pid := chatDaemonPID(paths)
	if pid == 0 {
		return chatDaemonState{}, false
	}
	var state chatDaemonState
	data, err := os.ReadFile(paths.state)
	if err != nil || json.Unmarshal(data, &state) != nil || state.WorkspaceID != id || state.PID != pid {
		return chatDaemonState{}, false
	}
	return state, true
}

func chatDaemonRunning(id string) bool {
	paths, err := chatDaemonPathSet(id)
	return err == nil && chatDaemonPID(paths) != 0
}

func validateExistingChatDaemonRequest(request Request) error {
	if request.Worktree {
		return fmt.Errorf("close the persistent Jara session before starting a separate worktree session")
	}
	state, ok := readChatDaemonState(request.ID)
	if request.New && ok && state.ActiveTurn {
		return fmt.Errorf("a turn is already running in this workspace; wait for it to finish before starting another")
	}
	return nil
}

func recoverChatDaemonWorkspaceLock(id string) error {
	workspace, err := workspacePath(id)
	if err != nil {
		return err
	}
	gate, err := lockLifecycle()
	if err != nil {
		return err
	}
	defer gate()
	lock := workspace + ".lock"
	recovered, err := recoverWorkspaceLock(lock)
	if err != nil {
		return err
	}
	if !recovered {
		return fmt.Errorf("workspace operation is active or its lock is too recent to recover: %s", lock)
	}
	return nil
}

func chatDaemonSessions() []Session {
	dir := filepath.Join(fsutil.DataRoot(), "chat")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Session
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		state, ok := readChatDaemonState(id)
		if !ok {
			continue
		}
		name := "jara-chat-" + strings.TrimPrefix(id, "w-")
		if len(name) > 24 {
			name = name[:24]
		}
		activity := "idle"
		if state.ActiveTurn {
			activity = "running"
		}
		attached := state.AttachedClients
		if attached == 0 && state.Attached {
			attached = 1
		}
		session := Session{Name: name, Workspace: id, ChatDaemon: true, CreatedAt: state.CreatedAt, Conversation: state.Conversation, Attached: attached, AgentState: activity}
		if info, err := entry.Info(); err == nil {
			session.LastAttach = info.ModTime().Unix() // the state file changes on attach and turn events
		}
		out = append(out, session)
	}
	return out
}

func ensureChatDaemon(q Request) (net.Conn, bool, error) {
	paths, err := chatDaemonPathSet(q.ID)
	if err != nil {
		return nil, false, err
	}
	if conn, dialErr := net.DialTimeout("unix", paths.socket, 250*time.Millisecond); dialErr == nil {
		if err = validateExistingChatDaemonRequest(q); err != nil {
			_ = conn.Close()
			return nil, false, err
		}
		return conn, false, nil
	}
	deadline := time.Now().Add(chatDaemonStartupTimeout)
	for time.Now().Before(deadline) {
		if conn, dialErr := net.DialTimeout("unix", paths.socket, 250*time.Millisecond); dialErr == nil {
			if err = validateExistingChatDaemonRequest(q); err != nil {
				_ = conn.Close()
				return nil, false, err
			}
			return conn, false, nil
		}
		pid := chatDaemonPID(paths)
		if pid == 0 {
			if err = os.Mkdir(paths.start, 0700); err == nil {
				conn, managed, startErr := startChatDaemon(q, paths)
				_ = os.Remove(paths.start)
				return conn, managed, startErr
			} else if !os.IsExist(err) {
				return nil, false, err
			} else if info, statErr := os.Stat(paths.start); statErr == nil && time.Since(info.ModTime()) > time.Minute {
				_ = os.Remove(paths.start)
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if log, readErr := os.ReadFile(paths.log); readErr == nil && len(log) > 0 {
		return nil, false, fmt.Errorf("remote chat service did not start: %s", strings.TrimSpace(string(log)))
	}
	return nil, false, fmt.Errorf("remote chat service did not become ready")
}

func startChatDaemon(q Request, paths chatDaemonPaths) (net.Conn, bool, error) {
	if err := recoverChatDaemonWorkspaceLock(q.ID); err != nil {
		return nil, false, err
	}
	active, err := activeSessions()
	if err != nil {
		return nil, false, err
	}
	for _, session := range active {
		if session.Workspace == q.ID && !session.ChatDaemon {
			return nil, true, nil
		}
	}
	if q.Conversation == "" && !q.New && !q.Resume && !q.ResumeLatest {
		var previous chatDaemonState
		if data, readErr := os.ReadFile(paths.state); readErr == nil && json.Unmarshal(data, &previous) == nil && previous.WorkspaceID == q.ID {
			q.Conversation = previous.Conversation
		}
	}
	if err = os.Remove(paths.socket); err != nil && !os.IsNotExist(err) {
		return nil, false, err
	}
	if err = os.Remove(paths.log); err != nil && !os.IsNotExist(err) {
		return nil, false, err
	}
	pid, err := startChatDaemonProcess(q, paths.log)
	if err != nil {
		return nil, false, err
	}
	if err = fsutil.WritePrivateFile(paths.pid, []byte(strconv.Itoa(pid)+"\n")); err != nil {
		return nil, false, err
	}
	deadline := time.Now().Add(chatDaemonStartupTimeout)
	for time.Now().Before(deadline) {
		if conn, dialErr := net.DialTimeout("unix", paths.socket, 250*time.Millisecond); dialErr == nil {
			return conn, false, nil
		}
		if chatDaemonPID(paths) == 0 {
			// The process drops its PID file before its error reaches the log.
			for wait := 0; wait < 10; wait++ {
				if log, readErr := os.ReadFile(paths.log); readErr == nil && len(log) > 0 {
					return nil, false, fmt.Errorf("remote chat service failed: %s", strings.TrimSpace(string(log)))
				}
				time.Sleep(50 * time.Millisecond)
			}
			return nil, false, fmt.Errorf("remote chat service exited during startup")
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, false, fmt.Errorf("remote chat service startup timed out")
}

// errChatDaemonStopped means the session's process exited while a client
// waited for it. A session that ends (/quit) closes its socket at once but
// may live on for a few seconds to hand its work over.
var errChatDaemonStopped = errors.New("the persistent Jara session stopped")

func connectExistingChatDaemon(id string) (net.Conn, error) {
	paths, err := chatDaemonPathSet(id)
	if err != nil {
		return nil, err
	}
	if chatDaemonPID(paths) == 0 {
		return nil, fmt.Errorf("no persistent Jara session is running for workspace %s", id)
	}
	deadline := time.Now().Add(chatDaemonStartupTimeout)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("unix", paths.socket, 500*time.Millisecond)
		if dialErr == nil {
			return conn, nil
		}
		if chatDaemonPID(paths) == 0 {
			return nil, errChatDaemonStopped
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, fmt.Errorf("persistent Jara session did not accept a connection")
}

func proxyChatDaemon(conn net.Conn) error {
	defer conn.Close()
	input := make(chan error, 1)
	output := make(chan error, 1)
	go func() {
		_, err := io.Copy(conn, os.Stdin)
		input <- err
	}()
	go func() {
		_, err := io.Copy(os.Stdout, conn)
		output <- err
	}()
	var err error
	select {
	case err = <-output:
		// The session closed this client (for example, it handed the
		// workspace to another machine). Exit now so the client sees the end
		// instead of waiting for input that will not come.
	case err = <-input:
		_ = conn.Close()
		if other := <-output; err == nil {
			err = other
		}
	}
	if err != nil && !strings.Contains(err.Error(), "closed network connection") {
		return err
	}
	return nil
}

func writeChatDaemonReady(conn net.Conn, ready remoteChatServerReady) error {
	return json.NewEncoder(conn).Encode(map[string]any{"method": "jara/ready", "params": ready})
}
