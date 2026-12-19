package jara

import (
	"encoding/json"
	"strings"

	"krystof.liskovec/jara/internal/wire"
)

// /update asks the control plane to look for newer Codex and Claude Code
// versions now: the window asks its session, which asks its machine, which
// asks the CP. The CP fetches them and every machine installs them at once;
// new sessions start on them, and this one moves to them on /restart.

const chatUpdateMethod = "jara/update"

// machineUpdateAgents asks the CP for newer agents; tests replace it.
var machineUpdateAgents = wire.UpdateAgents

// answerChatUpdate answers a window's jara/update with {"message": …}.
func answerChatUpdate(client *chatDaemonClient, id json.RawMessage) {
	response := map[string]any{"id": id}
	if result, err := machineUpdateAgents(); err != nil {
		response["error"] = map[string]any{"code": -32603, "message": err.Error()}
	} else {
		response["result"] = map[string]string{"message": result.Message}
	}
	if line, err := json.Marshal(response); err == nil {
		_ = client.write(line)
	}
}

func isChatUpdateCommand(line string) bool {
	return strings.TrimSpace(line) == "/update"
}

func (u *chatUI) runChatUpdateCommand() error {
	u.print("Asking the control plane for newer Codex and Claude Code versions; fetching one takes a minute or two…\n")
	return u.request(chatUpdateMethod, map[string]any{})
}

// acceptChatUpdate prints what the control plane did.
func (u *chatUI) acceptChatUpdate(m appMessage) {
	if m.Error != nil {
		u.print("The update failed: " + m.Error.Message + "\n")
		return
	}
	var result struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(m.Result, &result) != nil || result.Message == "" {
		u.print("The control plane updated nothing.\n")
		return
	}
	u.print(result.Message + "\n")
}
