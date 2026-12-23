package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The Git-workflow commands (/undo, /redo, /commit, /pr, /test) ask the
// session, which runs next to the agent in the workspace, to act there; so
// they work the same on a worker and on a client. Each registers the
// session's handler for its requests and the window's for the replies.

const chatGitTimeout = 2 * time.Minute

// chatWorkflowHandler answers one request method in the session.
type chatWorkflowHandler struct {
	refuseBusy bool // not while a turn runs
	handle     func(env chatWorkflowEnv, params json.RawMessage) (any, error)
}

var chatWorkflowHandlers = map[string]chatWorkflowHandler{}

func chatWorkflowRequest(method string) bool {
	_, ok := chatWorkflowHandlers[method]
	return ok
}

// chatWorkflowEnv is what a request needs from the session's state.
type chatWorkflowEnv struct {
	paths          chatDaemonPaths
	cwd, workspace string
	name           string // the workspace's, which its delegated tasks go by
	busy           bool   // a turn, a scheduled prompt or a crunch is running
}

// handleChatWorkflowRequest answers one request; it runs off the client's
// reader, as tests and pushes take a while.
func handleChatWorkflowRequest(message appMessage, client *chatDaemonClient, env chatWorkflowEnv) {
	result, err := env.handle(message.Method, message.Params)
	writeChatDaemonResult(client, message.ID, result, err)
}

var errChatTurnRunning = errors.New("a turn is running; wait for it to finish")

func (env chatWorkflowEnv) handle(method string, params json.RawMessage) (any, error) {
	handler, ok := chatWorkflowHandlers[method]
	switch {
	case !ok:
		return nil, fmt.Errorf("unknown method %s", method)
	case handler.refuseBusy && env.busy:
		return nil, errChatTurnRunning
	}
	return handler.handle(env, params)
}

// chatWorkflowReply takes a reply in the window; what names the request
// when no reply comes in time.
type chatWorkflowReply struct {
	what   string
	accept func(u *chatUI, m appMessage, p chatPending)
}

var chatWorkflowReplies = map[string]chatWorkflowReply{}

// acceptChatWorkflowResponse handles replies to the workflow requests.
func (u *chatUI) acceptChatWorkflowResponse(m appMessage, p chatPending) bool {
	reply, ok := chatWorkflowReplies[p.method]
	if ok {
		reply.accept(u, m, p)
	}
	return ok
}

// expireChatWorkflowRequest gives up on a reply that did not come in time.
func (u *chatUI) expireChatWorkflowRequest(id string, p chatPending) bool {
	reply, ok := chatWorkflowReplies[p.method]
	if ok {
		delete(u.pending, id)
		u.printRole("system", reply.what+": no reply in time.\n")
	}
	return ok
}

// chatWorkflowReady says whether a workflow command can run now.
func (u *chatUI) chatWorkflowReady(what string) bool {
	switch {
	case !u.persistentSession:
		u.printRole("system", what+" works in a Jara session.\n")
		return false
	case u.busy:
		u.printRole("system", "A turn is running. Use /cancel or wait for it to finish.\n")
		return false
	}
	return true
}
