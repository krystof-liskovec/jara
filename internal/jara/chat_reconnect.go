package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"time"
)

// A local client reaches its persistent session through an SSH relay. When
// that connection drops (a network change, or an update stopping an idle
// session), the interface reconnects with backoff instead of exiting, then
// resumes the conversation. Prompts sent meanwhile wait in the queue.

// chatReconnector opens a new connection to the session, resuming thread.
type chatReconnector func(thread string) (*appConnection, remoteChatServerReady, error)

type chatReconnectResult struct {
	conn  *appConnection
	ready remoteChatServerReady
	err   error
	retry time.Duration // delay before the next attempt after err
}

type chatReconnectState struct {
	reconnect     chatReconnector
	reconnectRuns chan chatReconnectResult // nil while connected
	reconnectStop chan struct{}
	sessionEnded  bool   // the session stopped on purpose; do not restart it
	moveNotice    string // shown once a move to another place connects
	// reconnectFailures counts failed attempts since the connection
	// dropped; the header shows the session offline once one failed.
	reconnectFailures int
	reconnectEvent    [2]string // the kind and label of the divider after the resumed history
}

var chatReconnectDelays = []time.Duration{
	500 * time.Millisecond, time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second,
}

// offlineChatConnection stands in while reconnecting: writes are discarded
// and it never delivers messages or errors.
func offlineChatConnection() *appConnection {
	return &appConnection{
		input: chatNopWriteCloser{io.Discard}, encoder: json.NewEncoder(io.Discard),
		messages: make(chan appMessage), errors: make(chan error), stop: make(chan struct{}),
	}
}

type chatNopWriteCloser struct{ io.Writer }

func (chatNopWriteCloser) Close() error { return nil }

func (u *chatUI) chatOffline() bool { return u.reconnectRuns != nil }

// connectionLost starts reconnecting and reports whether the interface should
// keep running.
func (u *chatUI) connectionLost(cause error) bool {
	if u.reconnect == nil {
		return false
	}
	// The reader queues every message before reporting the error, so the
	// session's final messages, such as jara/session/ended, are all here.
	for drained := false; !drained; {
		select {
		case message := <-u.c.messages:
			_ = u.event(message)
		default:
			drained = true
		}
	}
	if u.sessionEnded {
		return false
	}
	if u.restarting {
		u.startReconnect(u.reconnect, "Restarting", "restarting", "")
		return true
	}
	u.startReconnect(u.reconnect, "Reconnecting", "connection lost",
		"Reconnecting ("+chatText(cause.Error())+"); prompts you send wait in the queue. /quit stops waiting.")
	return true
}

// startReconnect leaves the current connection and connects again with
// connect, retrying with backoff. The transcript marks the moment with a
// divider labeled event, detail below it.
func (u *chatUI) startReconnect(connect chatReconnector, label, event, detail string) {
	old := u.c
	go old.close()
	u.c = offlineChatConnection()
	u.settleLostRequests()
	u.pending = map[string]chatPending{}
	u.pendingTurnModels = map[string]chatTurnRequest{}
	u.items = map[string]json.RawMessage{}
	u.chatTurnState = chatTurnState{busy: true}
	u.setActivityLabel(label)
	u.printEvent(chatEventNote, event, detail)
	u.reconnectFailures = 0
	u.reconnectRuns = make(chan chatReconnectResult, 1)
	u.reconnectStop = make(chan struct{})
	go runChatReconnect(connect, u.thread, u.reconnectRuns, u.reconnectStop)
}

// settleLostRequests settles the requests the lost connection will never
// answer, so nothing waits on them: subagents are read again, prompts already
// taken from the queue or sent to steer go back to the front of it, and model
// and session lookups report the failure.
func (u *chatUI) settleLostRequests() {
	lost := errors.New("the connection to the Jara session was lost")
	for _, pending := range maps.Clone(u.pending) {
		switch {
		case strings.HasPrefix(pending.action, "agent:") || strings.HasPrefix(pending.action, "agentstatus:"):
			_, agentID, _ := strings.Cut(pending.action, ":")
			if agent := u.agentByID[agentID]; agent != nil && pending.method == "thread/read" {
				agent.reading, agent.stale = false, true
			}
		case pending.method == "turn/start" || pending.method == "turn/steer":
			u.requeueLostPrompt(pending)
		case pending.method == "model/list" && pending.action == chatModelRefresh:
			u.modelRefresh = nil
		case pending.method == "model/list":
			u.failChatModelRequest(lost)
		case pending.method == "thread/list":
			u.failChatSessionRequest(lost)
		}
	}
}

// requeueLostPrompt puts a prompt whose turn/start or turn/steer got no reply
// back at the front of this window's queue, which runs once the conversation
// is open again.
func (u *chatUI) requeueLostPrompt(pending chatPending) {
	if pending.queuedPrompt == "" {
		return
	}
	entry := u.newQueuedPrompt(pending.threadID, pending.queuedPrompt)
	entry.images = pending.queuedImages
	u.queuedPrompts = append([]chatQueuedPrompt{entry}, u.queuedPrompts...)
}

func runChatReconnect(reconnect chatReconnector, thread string, results chan<- chatReconnectResult, stop <-chan struct{}) {
	for attempt := 0; ; attempt++ {
		delay := chatReconnectDelays[min(attempt, len(chatReconnectDelays)-1)]
		select {
		case <-stop:
			return
		case <-time.After(delay):
		}
		conn, ready, err := reconnect(thread)
		result := chatReconnectResult{conn: conn, ready: ready, err: err}
		if err != nil {
			result.retry = chatReconnectDelays[min(attempt+1, len(chatReconnectDelays)-1)]
		}
		select {
		case results <- result:
		case <-stop:
			if conn != nil {
				conn.close()
			}
			return
		}
		if err == nil {
			return
		}
	}
}

// acceptReconnect applies one reconnect attempt.
func (u *chatUI) acceptReconnect(result chatReconnectResult) error {
	if result.err != nil {
		u.reconnectFailures++
		u.setActivityLabel(fmt.Sprintf("Reconnecting (retry in %s)", result.retry.Round(time.Second)))
		return nil
	}
	u.adoptReconnect(result)
	return u.initializeChatServer()
}

// adoptReconnect takes the state of the session the window reconnected to,
// which may now run on another machine.
func (u *chatUI) adoptReconnect(result chatReconnectResult) {
	u.reconnectRuns, u.reconnectStop = nil, nil
	u.reconnectFailures = 0
	u.c = result.conn
	u.connected = result.ready.Initialized
	u.attachedTurnActive = result.ready.ActiveTurn
	if u.attachedTurnActive {
		u.turn = result.ready.TurnID // so /cancel and steering reach it
	}
	u.sharedTurnSelection = result.ready.TurnSelection
	u.resumeAtStart = false
	if u.thread == "" {
		u.thread = result.ready.Conversation
	}
	// Resuming reloads the whole history. Until it arrives the transcript
	// stays on screen, dimmed, rather than flashing empty.
	if transcript, ok := u.out.(interface{ MarkChatStale() }); ok {
		transcript.MarkChatStale()
	}
	u.reconnectEvent = [2]string{chatEventNote, "reconnected"}
	if result.ready.Machine != "" && u.machine != "" && result.ready.Machine != u.machine {
		u.reconnectEvent = [2]string{chatEventMove, "moved to " + chatText(result.ready.Machine)}
	} else if u.restarting {
		u.reconnectEvent = [2]string{chatEventNote, restartedEvent(changedChatAgents(u.agentsRunning, result.ready.Agents))}
	}
	u.restarting = false
	u.agentsRunning, u.agentsNewer = result.ready.Agents, result.ready.NewerAgents
	// The conversation may now run on another machine, with its checkout
	// at another path.
	if result.ready.CWD != "" {
		u.cwd = result.ready.CWD
	}
	if result.ready.Machine != "" {
		u.machine = result.ready.Machine // shown next to the controls
	}
	u.project = chatProjectStatus{}
	if result.ready.Notice != "" {
		u.afterHistory = result.ready.Notice + "\n"
	}
	if u.moveNotice != "" {
		u.afterHistory, u.moveNotice = u.moveNotice+"\n", ""
	}
}

// stopReconnecting ends a reconnect loop when the interface exits.
func (u *chatUI) stopReconnecting() {
	if u.reconnectStop != nil {
		close(u.reconnectStop)
		u.reconnectRuns, u.reconnectStop = nil, nil
	}
}
