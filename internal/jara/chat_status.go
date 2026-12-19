package jara

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

func (u *chatUI) currentState() string {
	for _, request := range u.pending {
		switch request.method {
		case "initialize", "thread/start":
			return "starting"
		case "thread/resume":
			return "resuming"
		}
	}
	if len(u.approvals) > 0 || len(u.questionRequests) > 0 {
		return "waiting"
	}
	if u.busy {
		return "running"
	}
	return "idle"
}

// status leads with where and how the conversation runs, then the
// connection and the turn; counters show only when they are not zero.
func (u *chatUI) status() string {
	var b strings.Builder
	where := u.machine
	if where == "" {
		where = "this device"
	}
	runs := "Runs on " + chatText(where)
	if provider := u.providerLabel(); provider != "" {
		runs += " · " + provider
	}
	if u.effectiveModel == "" {
		runs += " · model not reported yet"
	} else {
		runs += " · " + u.effectiveModelLabel()
	}
	if location := u.chatProjectLocation(); location.Path != "" {
		runs += " · " + chatText(location.Path)
		if location.Branch != "" {
			runs += " on " + chatText(location.Branch)
		}
	}
	b.WriteString("Status\n" + runs + "\n")
	connection := u.chatLinkState()
	if !u.startedAt.IsZero() {
		connection += " · session up " + time.Since(u.startedAt).Round(time.Second).String()
	}
	fmt.Fprintf(&b, "Connection: %s\n", connection)
	if latency := u.latencyLine(); latency != "" {
		fmt.Fprintf(&b, "Latency: %s\n", latency)
	}
	state := u.currentState()
	if u.turn != "" && !u.turnStartedAt.IsZero() {
		state += " · turn " + time.Since(u.turnStartedAt).Round(time.Second).String()
	} else if u.busy && state == "running" {
		state += " · turn starting"
	}
	fmt.Fprintf(&b, "State: %s\n", state)
	mode := "Default"
	if u.planMode {
		mode = "Plan"
	}
	currentReasoning := u.effectiveReasoning
	if currentReasoning == "" {
		currentReasoning = "model default"
	}
	fmt.Fprintf(&b, "Mode: %s · Approvals: %s · Reasoning: %s\n", mode, u.approvalModeLabel(), chatReasoningEffortLabel(currentReasoning))
	if u.nextModel != "" {
		fmt.Fprintf(&b, "Next turns model: %s (selected)\n", u.nextModelLabel)
	}
	if u.nextReasoning != "" {
		fmt.Fprintf(&b, "Next turns reasoning: %s (selected)\n", chatReasoningEffortLabel(u.nextReasoning))
	}
	b.WriteString(u.contextStatusLine())
	for _, count := range []struct {
		label string
		count int
	}{{"Queued prompts", len(u.queuedPrompts)}, {"Pending questions", u.pendingQuestionCount()}, {"Pending approvals", len(u.approvals)}} {
		if count.count > 0 {
			fmt.Fprintf(&b, "%s: %d\n", count.label, count.count)
		}
	}
	for i, approval := range u.approvals {
		itemID, _ := chatApprovalSummary(approval)
		fmt.Fprintf(&b, "Pending approval %d:\n%s", i+1, formatChatApproval(approval, u.items[itemID]))
	}
	return b.String()
}

// providerLabel names the agent running the conversation's model: Codex or
// Claude; "" before a model is known.
func (u *chatUI) providerLabel() string {
	switch {
	case u.effectiveModel == "":
		return ""
	case protocol.AgentForModel(u.effectiveModel) == protocol.AgentClaude:
		return "Claude"
	}
	return "Codex"
}

func chatApprovalSummary(m appMessage) (itemID, command string) {
	var request struct {
		ItemID  string `json:"itemId"`
		Command string `json:"command"`
	}
	_ = json.Unmarshal(m.Params, &request)
	return request.ItemID, request.Command
}
