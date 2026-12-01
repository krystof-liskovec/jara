package jara

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

const chatDaemonHandoffTimeout = 8 * time.Second

// requestChatDaemonControl sends jara/handoff (exit if idle with no attached
// clients or pending work) or jara/suspend (also allows clients that reconnect
// by themselves); the daemon ignores the request when it is busy.
func requestChatDaemonControl(paths chatDaemonPaths, method string) error {
	conn, err := net.DialTimeout("unix", paths.socket, 2*time.Second)
	if err != nil {
		return fmt.Errorf("persistent Jara session is not accepting a handoff: %w", err)
	}
	defer conn.Close()
	// The daemon greets every client with jara/ready before it reads; a client
	// that hangs up first makes that write fail and the handoff is never seen.
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err = bufio.NewReader(conn).ReadBytes('\n'); err != nil {
		return fmt.Errorf("persistent Jara session did not answer the handoff: %w", err)
	}
	if err = json.NewEncoder(conn).Encode(map[string]string{"method": method}); err != nil {
		return fmt.Errorf("request Jara session handoff: %w", err)
	}
	return nil
}

func readSavedChatDaemonState(id string, paths chatDaemonPaths) (chatDaemonState, bool, error) {
	data, err := os.ReadFile(paths.state)
	if os.IsNotExist(err) {
		return chatDaemonState{}, false, nil
	}
	if err != nil {
		return chatDaemonState{}, false, err
	}
	var state chatDaemonState
	if err = json.Unmarshal(data, &state); err != nil || state.WorkspaceID != id {
		return chatDaemonState{}, false, nil
	}
	state.CWD = strings.TrimSpace(state.CWD)
	return state, true, nil
}
