package jara

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/protocol"
)

// /review asks the other agent for a second opinion on the workspace's
// changes, beside the conversation like /btw: the review shows in the
// transcript as a block of its own and reaches the main agent only when
// /review send hands it over.

const chatReviewMethod = "jara/review"

type chatReviewState struct {
	running bool
	last    *agentrouter.ReviewResult // the latest review, for /review send
}

// chatReviewRole labels the transcript block with the reviewer's name.
func chatReviewRole(agent string) string { return "review:" + protocol.AgentDisplayName(agent) }

func (u *chatUI) runChatReviewCommand(args string) error {
	fields := strings.Fields(args)
	agent := ""
	if len(fields) > 0 {
		switch strings.ToLower(fields[0]) {
		case "send":
			return u.sendChatReview()
		case protocol.AgentCodex, protocol.AgentClaude, "claude-code":
			agent, _ = protocol.NormalizeAgent(fields[0])
			args = strings.TrimSpace(strings.TrimPrefix(args, fields[0]))
		}
	}
	switch {
	case !u.threadReady:
		u.print("No conversation is open. Use /resume ID or /new first.\n")
		return nil
	case u.review.running:
		u.print("A review is already running; its findings show here when it ends.\n")
		return nil
	}
	if agent == "" {
		agent = protocol.AgentClaude
		if u.conversationAgent() == protocol.AgentClaude {
			agent = protocol.AgentCodex
		}
	}
	note := "› Reviewing the workspace's uncommitted changes"
	if args != "" {
		note += ", focusing on " + args
	}
	u.printRole(chatReviewRole(agent), note+"…\n")
	id, err := u.c.request(chatReviewMethod, map[string]string{"threadId": u.thread, "agent": agent, "focus": args, "cwd": u.cwd})
	if err != nil {
		return err
	}
	if u.pending == nil {
		u.pending = map[string]chatPending{}
	}
	u.pending[id] = chatPending{method: chatReviewMethod, deadline: time.Now().Add(agentrouter.ReviewTimeout + time.Minute), threadID: u.thread}
	u.review.running = true
	return nil
}

// conversationAgent is the agent running the open conversation.
func (u *chatUI) conversationAgent() string {
	return protocol.AgentForModel(u.effectiveModel)
}

func (u *chatUI) acceptChatReview(m appMessage, p chatPending) {
	u.review.running = false
	if m.Error != nil {
		u.printRole("system", "Review: "+chatText(m.Error.Message)+"\n")
		return
	}
	var result agentrouter.ReviewResult
	if json.Unmarshal(m.Result, &result) != nil {
		u.printRole("system", "Review: the reply could not be read.\n")
		return
	}
	result.Review = strings.TrimSpace(result.Review)
	if result.Review == "" {
		result.Review = "(no findings)"
	}
	u.review.last = &result
	u.printRole(chatReviewRole(result.Agent), chatReviewText(result, p.threadID == u.thread, protocol.AgentDisplayName(u.conversationAgent())))
	u.alertUser("Review ready")
}

func chatReviewText(result agentrouter.ReviewResult, sameConversation bool, mainAgent string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Reviewed the %s · %d %s +%d −%d", result.Scope, result.Files, chatPlural(result.Files, "file", "files"), result.Added, result.Deleted)
	if result.Trimmed {
		b.WriteString(" · the diff was trimmed to fit; the reviewer read the rest itself")
	}
	b.WriteString("\n\n" + result.Review + "\n\n")
	if sameConversation {
		b.WriteString("/review send asks " + mainAgent + " to check and fix these.\n")
	}
	return b.String()
}

func chatPlural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// sendChatReview hands the latest review to the main agent as a prompt.
func (u *chatUI) sendChatReview() error {
	review := u.review.last
	if review == nil {
		u.print("No review to send yet. Use /review first.\n")
		return nil
	}
	u.review.last = nil
	prompt := fmt.Sprintf("%s reviewed the %s as a second opinion. Check each finding against the code: "+
		"fix the ones that are real, and say briefly which you rejected and why.\n\n%s",
		protocol.AgentDisplayName(review.Agent), review.Scope, review.Review)
	_, err := u.line(prompt)
	return err
}
