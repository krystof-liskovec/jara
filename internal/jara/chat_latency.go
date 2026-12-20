package jara

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

// /status shows where a window's time goes. The window times jara/ping,
// which the session answers at once: the whole round trip. The session's
// machine pings the control plane over its link (jara/link-latency), and a
// client pings it over its own; the status prints once all three are in,
// or after chatLatencyWait.
const (
	chatPingMethod        = "jara/ping"
	chatLinkLatencyMethod = "jara/link-latency"
	chatLatencyWait       = 3 * time.Second
)

// sessionLinkLatency is the session's machine's link round trip; tests
// replace it.
var sessionLinkLatency = wire.LinkLatency

// chatLatency is one measurement for /status.
type chatLatency struct {
	prompt                        string // printed after the status
	started                       time.Time
	pingID, linkID                string
	total, worker, local          time.Duration
	hasTotal, hasWorker, hasLocal bool
	waitPing, waitLink, waitLocal bool
}

// answerChatLatency answers the session's part of a measurement; false
// for any other message.
func answerChatLatency(message appMessage, client *chatDaemonClient) bool {
	switch message.Method {
	case chatPingMethod:
		if len(message.ID) > 0 {
			writeChatDaemonResult(client, message.ID, struct{}{}, nil)
		}
	case chatLinkLatencyMethod:
		if len(message.ID) > 0 {
			go func(id json.RawMessage) {
				rtt, err := sessionLinkLatency()
				writeChatDaemonResult(client, id, wire.LinkLatencyResult{Millis: float64(rtt) / float64(time.Millisecond)}, err)
			}(message.ID)
		}
	default:
		return false
	}
	return true
}

func writeChatDaemonResult(client *chatDaemonClient, id json.RawMessage, result any, err error) {
	response := map[string]any{"id": id}
	if err != nil {
		response["error"] = map[string]any{"code": -32603, "message": err.Error()}
	} else {
		response["result"] = result
	}
	if line, marshalErr := json.Marshal(response); marshalErr == nil {
		_ = client.write(line)
	}
}

// showStatus prints /status followed by prompt, measuring the latency
// first when the window talks to a session.
func (u *chatUI) showStatus(prompt string) error {
	if !u.persistentSession || u.chatOffline() || u.latency != nil {
		if !u.infoPanel {
			u.print("\n" + u.status() + prompt)
		}
		return nil
	}
	l := &chatLatency{prompt: prompt, started: time.Now(), waitPing: true, waitLink: true}
	deadline := l.started.Add(chatLatencyWait)
	var err error
	if l.pingID, err = u.c.request(chatPingMethod, map[string]any{}); err != nil {
		return err
	}
	u.pending[l.pingID] = chatPending{method: chatPingMethod, deadline: deadline}
	if l.linkID, err = u.c.request(chatLinkLatencyMethod, map[string]any{}); err != nil {
		return err
	}
	u.pending[l.linkID] = chatPending{method: chatLinkLatencyMethod, deadline: deadline}
	u.latency = l
	if measure := u.windowLinkLatency; measure != nil {
		l.waitLocal = true
		if u.background == nil {
			u.background = make(chan func(), 4)
		}
		background := u.background
		go func() {
			rtt, err := measure()
			background <- func() {
				l.waitLocal = false
				l.local, l.hasLocal = rtt, err == nil
				u.finishLatency(l)
			}
		}()
	}
	return nil
}

// acceptChatLatency takes a reply to a measurement; false for any other.
func (u *chatUI) acceptChatLatency(m appMessage, p chatPending) bool {
	l := u.latency
	switch {
	case p.method != chatPingMethod && p.method != chatLinkLatencyMethod:
		return false
	case l == nil:
	case string(m.ID) == l.pingID:
		// An old session answers it with an error, after the same trip.
		l.waitPing, l.total, l.hasTotal = false, time.Since(l.started), true
	case string(m.ID) == l.linkID:
		l.waitLink = false
		var result wire.LinkLatencyResult
		if m.Error == nil && json.Unmarshal(m.Result, &result) == nil {
			l.worker, l.hasWorker = time.Duration(result.Millis*float64(time.Millisecond)), true
		}
	}
	u.finishLatency(l)
	return true
}

// expireChatLatency gives up on a reply that did not come in time.
func (u *chatUI) expireChatLatency(id string, p chatPending) bool {
	if p.method != chatPingMethod && p.method != chatLinkLatencyMethod {
		return false
	}
	delete(u.pending, id)
	if l := u.latency; l != nil {
		if id == l.pingID {
			l.waitPing = false
		} else if id == l.linkID {
			l.waitLink = false
		}
		u.finishLatency(l)
	}
	return true
}

// finishLatency prints the status once l has nothing left to wait for.
func (u *chatUI) finishLatency(l *chatLatency) {
	if l == nil || u.latency != l || l.waitPing || l.waitLink || l.waitLocal {
		return
	}
	u.latency, u.lastLatency = nil, l
	if u.infoPanel {
		return // the panel's Status tab shows it until it closes
	}
	u.print("\n" + u.status() + l.prompt)
	u.lastLatency = nil
}

// latencyLine is the status's latency, e.g. "61 ms round trip · this
// device ↔ control plane 28 ms · control plane ↔ jellyfish 31 ms".
func (u *chatUI) latencyLine() string {
	l := u.lastLatency
	if l == nil {
		return ""
	}
	var parts []string
	if l.hasTotal {
		parts = append(parts, chatMillis(l.total)+" round trip")
	} else {
		parts = append(parts, fmt.Sprintf("no answer within %s", chatLatencyWait))
	}
	if l.hasLocal {
		parts = append(parts, "this device ↔ control plane "+chatMillis(l.local))
	}
	if l.hasWorker {
		where := u.machine
		if where == "" {
			where = "the session's machine"
		}
		parts = append(parts, "control plane ↔ "+chatText(where)+" "+chatMillis(l.worker))
	}
	return strings.Join(parts, " · ")
}

func chatMillis(d time.Duration) string {
	if d < time.Millisecond {
		return "<1 ms"
	}
	return fmt.Sprintf("%d ms", d.Round(time.Millisecond).Milliseconds())
}
