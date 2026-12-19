package jara

import (
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"
)

type chatDaemonClient struct {
	conn       net.Conn
	reconnects bool // a relay for a client that reconnects after the session stops
	pid        int  // the client process on the other end, 0 when unknown
	restarts   chan<- chatRestartAsk

	// The outbox: lines are written in the order queued by the client's own
	// writer, so a stalled client holds up neither the daemon nor others.
	mu      sync.Mutex
	lines   [][]byte
	closing bool // write what is queued, then stop
	stopped bool // the connection failed or was closed; drop everything
	onFail  func(*chatDaemonClient)
	wake    chan struct{}
	done    chan struct{}
	start   sync.Once
}

const chatDaemonClientWriteTimeout = 10 * time.Second

// write queues line for the client. It fails only once the client's
// connection has failed or been closed.
func (c *chatDaemonClient) write(line []byte) error {
	c.mu.Lock()
	if c.stopped || c.closing {
		c.mu.Unlock()
		return net.ErrClosed
	}
	c.lines = append(c.lines, line)
	c.mu.Unlock()
	c.signal()
	return nil
}

func (c *chatDaemonClient) signal() {
	c.start.Do(func() {
		c.wake = make(chan struct{}, 1)
		c.done = make(chan struct{})
		go c.writeQueued()
	})
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *chatDaemonClient) writeQueued() {
	defer close(c.done)
	for {
		c.mu.Lock()
		for len(c.lines) == 0 && !c.stopped && !c.closing {
			c.mu.Unlock()
			<-c.wake
			c.mu.Lock()
		}
		lines, stopped := c.lines, c.stopped
		c.lines = nil
		if stopped || len(lines) == 0 { // stopped, or closing with nothing left
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()
		for _, line := range lines {
			_ = c.conn.SetWriteDeadline(time.Now().Add(chatDaemonClientWriteTimeout))
			if err := writeChatDaemonLine(c.conn, line); err != nil {
				c.mu.Lock()
				c.stopped, c.lines = true, nil
				onFail := c.onFail
				c.mu.Unlock()
				_ = c.conn.Close()
				if onFail != nil {
					onFail(c)
				}
				return
			}
		}
	}
}

// stop drops what is still queued and closes the connection.
func (c *chatDaemonClient) stop() {
	c.mu.Lock()
	c.stopped, c.lines = true, nil
	c.mu.Unlock()
	c.signal()
	_ = c.conn.Close()
}

// flush writes what is already queued, then closes the connection. Each line
// is bounded by the write timeout, after which the rest is dropped.
func (c *chatDaemonClient) flush() {
	c.mu.Lock()
	c.closing = true
	c.mu.Unlock()
	c.signal()
	<-c.done
	_ = c.conn.Close()
}

// chatClientReconnects reports whether the peer reconnects by itself: every
// window does, through the machine's link; tests replace it.
var chatClientReconnects = func(net.Conn) bool { return true }

type chatDaemonClientHub struct {
	mu       sync.Mutex
	clients  map[*chatDaemonClient]struct{}
	requests *chatDaemonRequestQueue
	notices  [][]byte // told to every window, also those attaching later
	restarts chan chatRestartAsk
}

// chatNoticeMethod tells the windows on a session something, such as that
// offline work on its conversation became a fork. The machine leaves it in
// the session's notices file (chatNotice), which the daemon takes on its
// next tick.
const chatNoticeMethod = "jara/notice"

// chatNoticesKept is how many notices a window attaching later is told.
const chatNoticesKept = 5

// notice tells every window message, now and when it attaches.
func (h *chatDaemonClientHub) notice(message string) {
	line, err := json.Marshal(map[string]any{"method": chatNoticeMethod, "params": map[string]string{"message": message}})
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.notices = append(h.notices, line)
	if len(h.notices) > chatNoticesKept {
		h.notices = h.notices[len(h.notices)-chatNoticesKept:]
	}
	for client := range h.clients {
		_ = client.write(line)
	}
}

func newChatDaemonClientHub(requests *chatDaemonRequestQueue) *chatDaemonClientHub {
	return &chatDaemonClientHub{clients: map[*chatDaemonClient]struct{}{}, requests: requests, restarts: make(chan chatRestartAsk, 4)}
}

func (h *chatDaemonClientHub) attach(conn net.Conn, ready remoteChatServerReady) (*chatDaemonClient, error) {
	client := &chatDaemonClient{conn: conn, reconnects: chatClientReconnects(conn), onFail: h.drop, restarts: h.restarts}
	// The client is not registered yet, so nothing else writes to it; the
	// hub lock is not held while a slow connection takes the ready line.
	_ = conn.SetWriteDeadline(time.Now().Add(chatDaemonClientWriteTimeout))
	if err := writeChatDaemonReady(conn, ready); err != nil {
		_ = conn.Close()
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	// Replayed requests are queued before any later broadcast.
	if err := h.requests.writePending(client); err != nil {
		client.stop()
		return nil, err
	}
	for _, line := range h.notices {
		_ = client.write(line)
	}
	h.clients[client] = struct{}{}
	return client, nil
}

// drop forgets a client whose connection failed.
func (h *chatDaemonClientHub) drop(client *chatDaemonClient) {
	h.mu.Lock()
	delete(h.clients, client)
	h.mu.Unlock()
}

func (h *chatDaemonClientHub) detach(client *chatDaemonClient) {
	h.mu.Lock()
	delete(h.clients, client)
	h.mu.Unlock()
	client.stop()
}

func (h *chatDaemonClientHub) closeAll() {
	h.mu.Lock()
	clients := make([]*chatDaemonClient, 0, len(h.clients))
	for client := range h.clients {
		clients = append(clients, client)
		delete(h.clients, client)
	}
	h.mu.Unlock()
	// The last lines, such as jara/session/ended, reach every client that
	// still takes them; a stalled one holds this up only for the timeout.
	for _, client := range clients {
		client.flush()
	}
}

func (h *chatDaemonClientHub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

func (h *chatDaemonClientHub) reconnecting() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	count := 0
	for client := range h.clients {
		if client.reconnects {
			count++
		}
	}
	return count
}

// stayingPIDs lists the processes of attached clients that do not reconnect by
// themselves, so an update can tell whether their terminals are idle.
func (h *chatDaemonClientHub) stayingPIDs() []int {
	h.mu.Lock()
	defer h.mu.Unlock()
	var pids []int
	for client := range h.clients {
		if !client.reconnects {
			pids = append(pids, client.pid)
		}
	}
	return pids
}

func (h *chatDaemonClientHub) broadcast(line []byte, message appMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if message.Method != "" && len(message.ID) > 0 {
		h.requests.add(message.ID, line)
	}
	if message.Method == "serverRequest/resolved" {
		var resolved struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(message.Params, &resolved) == nil && len(resolved.RequestID) > 0 {
			h.requests.remove(resolved.RequestID)
		}
	}
	// Queuing does not block: each client's writer delivers in this order.
	for client := range h.clients {
		if err := client.write(line); err != nil {
			delete(h.clients, client)
		}
	}
}

type chatDaemonClientRoute struct {
	client     *chatDaemonClient
	originalID json.RawMessage
}

type chatDaemonClientRouter struct {
	mu     sync.Mutex
	next   uint64
	routes map[string]chatDaemonClientRoute
}

func newChatDaemonClientRouter() *chatDaemonClientRouter {
	return &chatDaemonClientRouter{routes: map[string]chatDaemonClientRoute{}}
}

func (r *chatDaemonClientRouter) rewrite(client *chatDaemonClient, line []byte, originalID json.RawMessage) ([]byte, json.RawMessage, error) {
	var message map[string]json.RawMessage
	if err := json.Unmarshal(line, &message); err != nil {
		return nil, nil, err
	}
	r.mu.Lock()
	r.next++
	virtualID, _ := json.Marshal(fmt.Sprintf("jara-client-%d", r.next))
	r.routes[string(virtualID)] = chatDaemonClientRoute{client: client, originalID: append(json.RawMessage(nil), originalID...)}
	r.mu.Unlock()
	message["id"] = virtualID
	rewritten, err := json.Marshal(message)
	if err != nil {
		r.discard(virtualID)
		return nil, nil, err
	}
	return rewritten, virtualID, nil
}

func (r *chatDaemonClientRouter) discard(id json.RawMessage) {
	r.mu.Lock()
	delete(r.routes, string(id))
	r.mu.Unlock()
}

func (r *chatDaemonClientRouter) response(line []byte, id json.RawMessage) (*chatDaemonClient, []byte, bool) {
	r.mu.Lock()
	route, ok := r.routes[string(id)]
	if ok {
		delete(r.routes, string(id))
	}
	r.mu.Unlock()
	if !ok {
		return nil, nil, false
	}
	var message map[string]json.RawMessage
	if json.Unmarshal(line, &message) != nil {
		return route.client, nil, true
	}
	message["id"] = route.originalID
	rewritten, err := json.Marshal(message)
	if err != nil {
		return route.client, nil, true
	}
	return route.client, rewritten, true
}
