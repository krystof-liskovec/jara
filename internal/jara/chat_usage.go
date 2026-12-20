package jara

import (
	"encoding/json"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/usage"
	"krystof.liskovec/jara/internal/wire"
)

// /usage shows the usage limits of the logins the control plane lends: the
// window asks its session, which asks its machine, which asks the CP.

const chatUsageMethod = "jara/usage"

// machineUsage reads the CP's usage report; tests replace it.
var machineUsage = wire.MachineUsage

// answerChatUsage answers a window's jara/usage with {"report": usage.Report}.
func answerChatUsage(client *chatDaemonClient, id json.RawMessage) {
	response := map[string]any{"id": id}
	if raw, err := machineUsage(); err != nil {
		response["error"] = map[string]any{"code": -32603, "message": err.Error()}
	} else {
		response["result"] = map[string]json.RawMessage{"report": raw}
	}
	if line, err := json.Marshal(response); err == nil {
		_ = client.write(line)
	}
}

func isChatUsageCommand(line string) bool {
	return strings.TrimSpace(line) == "/usage"
}

func (u *chatUI) runChatUsageCommand() error {
	if !u.infoPanel {
		u.print("Asking the control plane for usage limits…\n")
	}
	return u.request(chatUsageMethod, map[string]any{})
}

// acceptChatUsage prints the report, or why there is none.
func (u *chatUI) acceptChatUsage(m appMessage) {
	if m.Error != nil {
		if text := "Usage limits are not available: " + m.Error.Message + "\n"; !u.noteInfoReport("usage", text) {
			u.print(text)
		}
		return
	}
	var result struct {
		Report usage.Report `json:"report"`
	}
	if json.Unmarshal(m.Result, &result) != nil {
		u.print("The control plane sent an unreadable usage report.\n")
		return
	}
	if text := usage.Format(result.Report, time.Now()); !u.noteInfoReport("usage", text) {
		u.print(text)
	}
}
