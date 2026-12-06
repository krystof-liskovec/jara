package agentrouter

import (
	"encoding/json"
	"strings"
	"time"
)

// A Codex turn enters the transcript only once Codex takes it: a turn/start
// Codex rejects, for example while another turn runs, must not leave an entry
// that would take the running turn's reply. Codex can report the turn as
// started before it answers the request, so either opens the entry.

// expectTurn holds the user's message of a turn Codex was asked to start.
func (t *Thread) expectTurn(user, agent string) {
	t.pendingTurn = &TranscriptTurn{User: user, Agent: agent, At: time.Now().Unix()}
}

// openPendingTurn records the expected turn now that Codex started it.
func (t *Thread) openPendingTurn() {
	if t.pendingTurn == nil {
		return
	}
	t.Turns = append(t.Turns, *t.pendingTurn)
	t.pendingTurn = nil
	t.Save()
}

// startCodexTurn sends a UI turn/start to Codex and records text as the
// turn's message once Codex accepts it, answering the UI request with Codex's
// response.
func (r *agentRouter) startCodexTurn(id json.RawMessage, thread *Thread, text, agent string, params json.RawMessage) error {
	thread.expectTurn(text, agent)
	return r.callCodex(codexCall{uiID: id, method: "turn/start", callback: func(result, failure json.RawMessage) {
		if failure == nil {
			thread.openPendingTurn()
		} else {
			thread.pendingTurn = nil
		}
		r.finishTurnSelection(id, failure == nil)
		r.send(rpcMessage{ID: id, Result: result, Error: failure})
	}}, params)
}

// steerCodex forwards a message sent into a running Codex turn and adds it to
// the transcript once Codex takes it, so replayed history and agent switches
// keep it. A refused steer is not recorded: the interface sends the message
// again as a turn of its own.
func (r *agentRouter) steerCodex(id json.RawMessage, params json.RawMessage) error {
	var request struct {
		ThreadID string `json:"threadId"`
	}
	_ = json.Unmarshal(params, &request)
	thread := r.threads[request.ThreadID]
	text := turnText(params)
	return r.callCodex(codexCall{uiID: id, method: "turn/steer", callback: func(result, failure json.RawMessage) {
		if failure == nil && thread != nil && text != "" {
			if turn := thread.lastTurn(); turn != nil {
				turn.User = strings.TrimSpace(turn.User + "\n\n" + text)
				thread.Save()
			}
		}
		r.send(rpcMessage{ID: id, Result: result, Error: failure})
	}}, r.codexParams(params))
}
