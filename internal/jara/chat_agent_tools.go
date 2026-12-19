package jara

// The agent tools: /review (a second opinion from the other agent), the
// pinned task list, /context. Their commands and replies
// register here so the shared dispatchers stay short.

// chatAgentTools is the state these tools keep in the interface.
type chatAgentTools struct {
	review   chatReviewState
	taskPlan chatTaskPlan
	tokens   chatTokenBreakdown // the latest token usage, for /context
}

// chatToolReply handles the reply to a request a tool made, and gives up
// on one that got no reply in time.
type chatToolReply struct {
	accept func(u *chatUI, m appMessage, p chatPending)
	expire func(u *chatUI, p chatPending)
}

var chatToolReplies = map[string]chatToolReply{}

func init() {
	chatExtraCommands["/review"] = (*chatUI).runChatReviewCommand
	chatExtraCommands["/context"] = func(u *chatUI, _ string) error { u.printRole("system", u.contextReport()); return nil }
	chatExtraCommands["/tasks"] = func(u *chatUI, _ string) error { u.toggleTaskPlan(); return nil }
	chatToolReplies[chatReviewMethod] = chatToolReply{accept: (*chatUI).acceptChatReview, expire: func(u *chatUI, _ chatPending) {
		u.review.running = false
		u.printRole("system", "The review got no reply in time.\n")
	}}
}

// acceptChatToolReply handles a reply to a tool's request; false for others.
func (u *chatUI) acceptChatToolReply(m appMessage, p chatPending) bool {
	handler, ok := chatToolReplies[p.method]
	if ok {
		handler.accept(u, m, p)
	}
	return ok
}

// expireChatToolRequest drops a tool's request that got no reply in time.
func (u *chatUI) expireChatToolRequest(id string, p chatPending) bool {
	handler, ok := chatToolReplies[p.method]
	if !ok {
		return false
	}
	delete(u.pending, id)
	if handler.expire != nil {
		handler.expire(u, p)
	}
	return true
}
