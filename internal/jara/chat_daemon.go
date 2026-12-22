package jara

import (
	"encoding/json"
	"errors"
	"fmt"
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
	TurnID string `json:"turn_id,omitempty"`
	// Waiting: the turn waits for an answer, to an approval or a question.
	Waiting         bool `json:"waiting,omitempty"`
	Attached        bool `json:"attached,omitempty"`
	AttachedClients int  `json:"attached_clients,omitempty"`
	// ReconnectingClients counts attached clients that reconnect by themselves.
	ReconnectingClients int `json:"reconnecting_clients,omitempty"`
	// ClientPIDs are the processes of the other attached clients (0 when unknown).
	ClientPIDs []int `json:"client_pids,omitempty"`
	PID        int   `json:"pid"`
	// Machine is the name this machine joined its control plane with.
	Machine string `json:"machine,omitempty"`
	// AgentLaunchers are the agent CLIs the session started with and runs
	// until it ends, by agent; the machine keeps them installed meanwhile.
	AgentLaunchers map[string]string `json:"agent_launchers,omitempty"`
	CreatedAt      int64             `json:"created_at"`
	// Ended: the session ended by itself. The state of one that was cut off
	// says what it was doing.
	Ended bool `json:"ended,omitempty"`
	// opened lists the conversations windows opened in this session.
	opened map[string]bool
}

type chatDaemonPaths struct {
	socket, state, schedules, crunch, pid, start, log string
	cp                                                string // the CP's settings for the session
	notices                                           string // what the windows are to be told: chatNotice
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
	paths := chatDaemonPaths{socket: base + ".sock", state: base + ".json", schedules: base + ".schedules.json", crunch: base + ".crunch.json", pid: base + ".pid", start: base + ".start", log: base + ".log", cp: base + ".cp.json", notices: base + ".notices"}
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

// startSessionDaemon starts the workspace's session daemon unless one runs,
// and connects to it. A start directory serializes concurrent starts.
func startSessionDaemon(q Request) (net.Conn, error) {
	paths, err := chatDaemonPathSet(q.ID)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(chatDaemonStartupTimeout)
	for time.Now().Before(deadline) {
		if conn, dialErr := net.DialTimeout("unix", paths.socket, 250*time.Millisecond); dialErr == nil {
			return conn, nil
		}
		if chatDaemonPID(paths) == 0 {
			if err = os.Mkdir(paths.start, 0700); err == nil {
				conn, startErr := spawnSessionDaemon(q, paths)
				_ = os.Remove(paths.start)
				return conn, startErr
			} else if !os.IsExist(err) {
				return nil, err
			} else if info, statErr := os.Stat(paths.start); statErr == nil && time.Since(info.ModTime()) > time.Minute {
				_ = os.Remove(paths.start)
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, fmt.Errorf("the session did not become ready")
}

func spawnSessionDaemon(q Request, paths chatDaemonPaths) (net.Conn, error) {
	if q.Conversation == "" && !q.New {
		var previous chatDaemonState
		if data, readErr := os.ReadFile(paths.state); readErr == nil && json.Unmarshal(data, &previous) == nil && previous.WorkspaceID == q.ID {
			q.Conversation = previous.Conversation
		}
	}
	for _, stale := range []string{paths.socket, paths.log} {
		if err := os.Remove(stale); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	pid, err := startChatDaemonProcess(q, paths.log)
	if err != nil {
		return nil, err
	}
	if err = fsutil.WritePrivateFile(paths.pid, []byte(strconv.Itoa(pid)+"\n")); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(chatDaemonStartupTimeout)
	for time.Now().Before(deadline) {
		if conn, dialErr := net.DialTimeout("unix", paths.socket, 250*time.Millisecond); dialErr == nil {
			return conn, nil
		}
		if chatDaemonPID(paths) == 0 {
			// The process drops its PID file before its error reaches the log.
			for wait := 0; wait < 10; wait++ {
				if log, readErr := os.ReadFile(paths.log); readErr == nil && len(log) > 0 {
					return nil, fmt.Errorf("the session failed: %s", strings.TrimSpace(string(log)))
				}
				time.Sleep(50 * time.Millisecond)
			}
			return nil, fmt.Errorf("the session exited while starting")
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, fmt.Errorf("the session's start timed out")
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
	deadline := time.Now().Add(chatDaemonStartupTimeout)
	waitChatRestart(id, deadline)
	if chatDaemonPID(paths) == 0 {
		return nil, fmt.Errorf("no persistent Jara session is running for workspace %s", id)
	}
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("unix", paths.socket, 500*time.Millisecond)
		if dialErr == nil {
			return conn, nil
		}
		if chatDaemonPID(paths) == 0 {
			if !chatRestarting(id) {
				return nil, errChatDaemonStopped
			}
			waitChatRestart(id, deadline)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, fmt.Errorf("persistent Jara session did not accept a connection")
}

func writeChatDaemonReady(conn net.Conn, ready remoteChatServerReady) error {
	return json.NewEncoder(conn).Encode(map[string]any{"method": "jara/ready", "params": ready})
}
