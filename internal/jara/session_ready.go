package jara

import (
	"encoding/json"
	"fmt"
)

// remoteChatServerReady is the session daemon's jara/ready message: the
// first thing a window reads.
type remoteChatServerReady struct {
	CWD            string `json:"cwd"`
	Workspace      string `json:"workspace"`
	Conversation   string `json:"conversation,omitempty"`
	Initialized    bool   `json:"initialized,omitempty"`
	ActiveTurn     bool   `json:"active_turn,omitempty"`
	TurnID         string `json:"turn_id,omitempty"` // the running turn, when known
	TurnSelection  bool   `json:"turn_selection,omitempty"`
	Error          string `json:"error,omitempty"`
	ManagedSession bool   `json:"managed_session,omitempty"`
	Machine        string `json:"machine,omitempty"` // the machine running the session
	// Agents are the agent versions the session runs; NewerAgents those the
	// machine installed since, which a /restart moves it to.
	Agents      map[string]string `json:"agents,omitempty"`
	NewerAgents map[string]string `json:"newer_agents,omitempty"`
	Notice      string            `json:"-"` // shown after reconnecting
}

func awaitRemoteChatReady(connection *appConnection) (remoteChatServerReady, error) {
	select {
	case message := <-connection.messages:
		return decodeRemoteChatReady(message)
	case err := <-connection.errors:
		select {
		case message := <-connection.messages:
			return decodeRemoteChatReady(message)
		default:
		}
		return remoteChatServerReady{}, fmt.Errorf("the session ended while starting: %w", err)
	}
}

func decodeRemoteChatReady(message appMessage) (remoteChatServerReady, error) {
	if message.Method == "jara/error" {
		var failure struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(message.Params, &failure); err != nil {
			return remoteChatServerReady{}, fmt.Errorf("decode the session's error: %w", err)
		}
		return remoteChatServerReady{}, fmt.Errorf("session: %s", chatText(failure.Message))
	}
	if message.Method != "jara/ready" {
		return remoteChatServerReady{}, fmt.Errorf("the session did not say where it runs")
	}
	var ready remoteChatServerReady
	if err := json.Unmarshal(message.Params, &ready); err != nil {
		return ready, fmt.Errorf("decode the session's metadata: %w", err)
	}
	if ready.Error != "" {
		return ready, fmt.Errorf("session: %s", chatText(ready.Error))
	}
	return ready, nil
}
