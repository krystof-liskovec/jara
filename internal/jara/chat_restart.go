package jara

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"krystof.liskovec/jara/internal/machine"
)

// The window learns from its session which agent versions it runs and
// which newer ones the machine installed since (jara/ready, jara/agents);
// while they differ, the controls row shows a notice such as
// "Codex 0.180.0 ready · /restart". /restart restarts the session on the
// same machine with the same conversation; the window reconnects through
// its reconnect path and marks the moment with a divider naming the
// versions it now runs.

// chatAgentState is the window's view of its session's agent versions.
type chatAgentState struct {
	agentsRunning map[string]string // agent → version the session runs
	agentsNewer   map[string]string // agent → version ready for a restart
	restarting    bool              // this window asked for /restart
}

func isChatRestartCommand(line string) bool { return strings.TrimSpace(line) == "/restart" }

// runChatRestartCommand asks the session to restart, unless a turn runs.
func (u *chatUI) runChatRestartCommand() error {
	if u.busy || u.attachedTurnActive {
		u.print("A turn is running: wait for it to finish or /cancel it, then /restart.\n")
		return nil
	}
	if u.chatOffline() {
		u.print("The session is not connected; /restart once it is.\n")
		return nil
	}
	if len(u.agentsNewer) > 0 {
		u.print("Restarting the session on " + chatAgentList(u.agentsNewer) + "…\n")
	} else {
		u.print("Restarting the session…\n")
	}
	return u.request(chatRestartMethod, map[string]any{})
}

// acceptChatRestart takes the session's answer: a refusal is shown; once
// accepted, the session ends and the window reconnects to its successor.
func (u *chatUI) acceptChatRestart(m appMessage) {
	if m.Error != nil {
		u.print("The session did not restart: " + chatText(m.Error.Message) + "\n")
		return
	}
	u.restarting = true
}

// acceptChatAgents takes a jara/agents notification.
func (u *chatUI) acceptChatAgents(params json.RawMessage) {
	var p struct {
		Agents map[string]string `json:"agents"`
		Newer  map[string]string `json:"newer"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	u.setChatAgents(p.Agents, p.Newer)
}

// setChatAgents records the session's agents, and tells about newer ones
// once in the transcript too: short screens show no controls row.
func (u *chatUI) setChatAgents(running, newer map[string]string) {
	before := u.agentsNewer
	u.agentsRunning, u.agentsNewer = running, newer
	if len(newer) > 0 && !maps.Equal(before, newer) && u.threadReady {
		u.printRole("progress", "\n"+chatAgentList(newer)+" installed on this machine; /restart moves the session to it.\n")
	}
}

// chatAgentNotice is the controls row's notice of newer agents, "" when
// none; narrow screens get the short form.
func chatAgentNotice(newer map[string]string, narrow bool) string {
	if len(newer) == 0 {
		return ""
	}
	if narrow {
		return "update · /restart"
	}
	return chatAgentList(newer) + " ready · /restart"
}

// chatAgentList names agent versions: "Claude Code 2.1.300, Codex 0.180.0".
func chatAgentList(versions map[string]string) string {
	var parts []string
	for _, agent := range slices.Sorted(maps.Keys(versions)) {
		parts = append(parts, machine.AgentName(agent)+" "+chatText(versions[agent]))
	}
	return strings.Join(parts, ", ")
}

// restartedEvent labels the divider after a restart.
func restartedEvent(running map[string]string) string {
	if len(running) == 0 {
		return "restarted"
	}
	return "restarted on " + chatAgentList(running)
}

// changedChatAgents lists the versions that changed from before to after,
// or all of after when none did.
func changedChatAgents(before, after map[string]string) map[string]string {
	changed := map[string]string{}
	for agent, version := range after {
		if before[agent] != version {
			changed[agent] = version
		}
	}
	if len(changed) == 0 {
		return after
	}
	return changed
}
