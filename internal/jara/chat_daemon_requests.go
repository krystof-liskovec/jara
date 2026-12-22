package jara

import (
	"encoding/json"
	"slices"
	"sync"
)

// chatDaemonRequestQueue holds what the agent asked and no window answered
// yet: approvals and questions, replayed to windows that attach later.
type chatDaemonRequestQueue struct {
	mu    sync.Mutex
	byID  map[string][]byte
	order []string
	// changed runs, without the lock, after a client answered a request.
	changed func()
}

// waiting reports whether a request has no answer yet.
func (q *chatDaemonRequestQueue) waiting() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.byID) > 0
}

func newChatDaemonRequestQueue() *chatDaemonRequestQueue {
	return &chatDaemonRequestQueue{byID: map[string][]byte{}}
}

func (q *chatDaemonRequestQueue) add(id json.RawMessage, line []byte) {
	key := string(id)
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.byID[key]; !ok {
		q.order = append(q.order, key)
	}
	q.byID[key] = append([]byte(nil), line...)
}

// claim takes a request a client answered; only the first answer counts.
func (q *chatDaemonRequestQueue) claim(id json.RawMessage) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.forgetLocked(string(id))
}

// remove drops a request the app-server settled itself, so it is not
// replayed to clients that attach later.
func (q *chatDaemonRequestQueue) remove(id json.RawMessage) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.forgetLocked(string(id))
}

func (q *chatDaemonRequestQueue) forgetLocked(key string) bool {
	if _, ok := q.byID[key]; !ok {
		return false
	}
	delete(q.byID, key)
	q.order = slices.DeleteFunc(q.order, func(queued string) bool { return queued == key })
	return true
}

func (q *chatDaemonRequestQueue) writePending(client *chatDaemonClient) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	seen := map[string]bool{}
	for _, id := range q.order {
		if seen[id] {
			continue
		}
		seen[id] = true
		if line, ok := q.byID[id]; ok {
			if err := client.write(line); err != nil {
				return err
			}
		}
	}
	return nil
}
