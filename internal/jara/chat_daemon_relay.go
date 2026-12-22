package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/protocol"
)

func serveChatDaemon(listener net.Listener, server *exec.Cmd, input io.WriteCloser, output io.Reader, paths chatDaemonPaths, schedules *chatScheduleManager, crunch *chatCrunchManager, initial *chatDaemonState, hooks ...chatDaemonRunnerHooks) error {
	var runner chatDaemonRunnerHooks
	if len(hooks) > 0 {
		runner = hooks[0]
	}
	if j := journal.Open(journal.Root(), initial.WorkspaceID); j != nil {
		input, output = journalChatDaemon(j, input, output) // a v2 machine's session
	}
	var inputMu, stateMu, stateWriteMu, pendingMu sync.Mutex
	state := *initial
	pending := map[string]string{}
	requests := newChatDaemonRequestQueue()
	clients := newChatDaemonClientHub(requests)
	router := newChatDaemonClientRouter()
	preserveDetachedIdle := false
	serverDone := make(chan error, 1)
	clientClosed := make(chan chatDaemonClientClosed, 32)
	accepted := make(chan net.Conn, 16)
	idleSignal := make(chan struct{}, 1)
	acceptErrors := make(chan error, 1)
	var shutdown atomic.Bool
	scheduleTicker := time.NewTicker(time.Second)
	defer scheduleTicker.Stop()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, chatDaemonTerminationSignals()...)
	defer signal.Stop(signals)
	stopAccept := make(chan struct{})
	schedules.onQueue = func(line []byte) { clients.broadcast(line, appMessage{Method: "jara/queue/updated"}) }
	schedules.onPrompt = func(line []byte) { clients.broadcast(line, appMessage{Method: "jara/prompt/started"}) }
	schedules.limits.onWait = func(message string) {
		if line, err := json.Marshal(map[string]any{"method": chatNoticeMethod, "params": map[string]string{"message": message}}); err == nil {
			clients.broadcast(line, appMessage{Method: chatNoticeMethod}) // the windows attached now; later ones see the queue
		}
	}
	schedules.onStart = func(thread, requestID string) {
		// A queued or scheduled prompt runs as if typed in its conversation.
		// Its request is tracked so a rejected start clears the busy turn.
		pendingMu.Lock()
		pending[strconv.Quote(requestID)] = "turn/start"
		pendingMu.Unlock()
		stateMu.Lock()
		state.startConversationTurn(thread)
		stateMu.Unlock()
	}
	if runner.bootstrap != "" {
		// No window opened this session: initialize the agent and load the
		// conversation so scheduled and continued turns can start.
		bootstrapChatDaemon(input, runner.bootstrap, &state, pending)
	}

	writeState := func() {
		stateWriteMu.Lock()
		stateMu.Lock()
		snapshot := state
		stateMu.Unlock()
		_ = writeChatDaemonState(paths, snapshot)
		stateWriteMu.Unlock()
	}
	noteWaiting := func() {
		stateMu.Lock()
		waiting := requests.waiting()
		changed := state.Waiting != waiting
		state.Waiting = waiting
		stateMu.Unlock()
		if changed {
			writeState()
		}
	}
	requests.changed = noteWaiting
	setAttachedCount := func() {
		stateWriteMu.Lock()
		// The hub's lock is not taken under stateMu.
		count, reconnecting, pids := clients.count(), clients.reconnecting(), clients.stayingPIDs()
		stateMu.Lock()
		state.AttachedClients = count
		state.ReconnectingClients = reconnecting
		state.ClientPIDs = pids
		state.Attached = count > 0
		snapshot := state
		stateMu.Unlock()
		_ = writeChatDaemonState(paths, snapshot)
		stateWriteMu.Unlock()
	}
	agents := newChatAgentWatch(initial.AgentLaunchers)
	compactor := newChatIdleCompactor()
	compactor.begin = func(requestID string, notice []byte) {
		pendingMu.Lock()
		pending[strconv.Quote(requestID)] = "thread/compact/start"
		pendingMu.Unlock()
		stateMu.Lock()
		state.ActiveTurn, state.TurnThread, state.TurnID = true, state.Conversation, ""
		stateMu.Unlock()
		writeState()
		clients.broadcast(notice, appMessage{Method: "jara/idleCompaction/started"})
	}
	isDetachedAndIdle := func() bool {
		stateMu.Lock()
		idle := !state.ActiveTurn
		stateMu.Unlock()
		return clients.count() == 0 && idle && len(accepted) == 0 && !preserveDetachedIdle && !runner.keepIdle && !schedules.hasPending() && !crunch.hasPending()
	}

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				acceptErrors <- err
				return
			}
			select {
			case accepted <- conn:
			case <-stopAccept:
				_ = conn.Close()
				return
			}
		}
	}()
	go func() {
		scanner := protocol.NewLineScanner(output)
		for scanner.Scan() {
			line := append([]byte(nil), scanner.Bytes()...)
			var message appMessage
			hasMessage := json.Unmarshal(line, &message) == nil
			changed := applyChatDaemonEvent(line, &state, &stateMu, &pending, &pendingMu)
			if changed {
				writeState()
				stateMu.Lock()
				idle := !state.ActiveTurn
				stateMu.Unlock()
				if idle {
					select {
					case idleSignal <- struct{}{}:
					default:
					}
				}
			}
			if hasMessage {
				stateMu.Lock()
				workspace, conversation := state.Workspace, state.Conversation
				stateMu.Unlock()
				chatPush.observe(message, workspace, conversation)
				compactor.observe(message, conversation)
				observeChatUndoTurn(paths, message, &state, &stateMu)
				schedules.handleAppMessage(message)
				isCrunchBusy := func() bool {
					stateMu.Lock()
					busy := state.ActiveTurn || !state.ThreadLoaded
					stateMu.Unlock()
					return busy || schedules.running() || compactor.running()
				}
				crunch.handleAppMessage(message, input, &inputMu, isCrunchBusy)
			}
			if hasMessage && len(message.ID) > 0 && message.Method == "" {
				if client, response, ok := router.response(line, message.ID); ok {
					if response != nil {
						_ = client.write(response)
					}
					continue
				}
			}
			clients.broadcast(line, message)
			noteWaiting()
		}
		err := scanner.Err()
		if err == nil {
			err = io.EOF
		}
		if waitErr := server.Wait(); err == io.EOF {
			err = waitErr
		}
		serverDone <- err
	}()

	var result error
	serverExited := false
	cutOff := false    // a signal ended the session, whatever it was doing
	reconnect := false // tells attached clients whether to reconnect after shutdown
	restart := false   // the session starts again once it ended
	restartNow := func() {
		markChatRestart(paths) // before the PID file goes
		restart, reconnect = true, true
		shutdown.Store(true)
	}
running:
	for {
		select {
		case conn := <-accepted:
			stateMu.Lock()
			ready := remoteChatServerReady{
				CWD: state.CWD, Workspace: state.Workspace, Conversation: state.Conversation, Machine: state.Machine,
				Initialized: state.Initialized, ActiveTurn: state.ActiveTurn, TurnID: state.TurnID, TurnSelection: true,
				Agents: agents.runningVersions(), NewerAgents: agents.newer,
			}
			stateMu.Unlock()
			client, err := clients.attach(conn, ready)
			if err != nil {
				continue
			}
			if queued := schedules.queuedPrompts(); len(queued) > 0 {
				_ = client.write(chatQueueNotification(queued))
			}
			preserveDetachedIdle = false
			setAttachedCount()
			go readChatDaemonClient(client, input, &inputMu, &state, &stateMu, &stateWriteMu, paths, pending, &pendingMu, router, requests, schedules, crunch, clientClosed)
		case event := <-clientClosed:
			clients.detach(event.client)
			setAttachedCount()
			if event.handoff {
				// The session moves to another machine: the windows still
				// attached (a phone, say) reconnect and follow it there.
				stateMu.Lock()
				idle := !state.ActiveTurn
				stateMu.Unlock()
				if idle && clients.count() <= clients.reconnecting() && !schedules.hasPending() && !crunch.hasPending() {
					reconnect = true
					shutdown.Store(true)
					break running
				}
			}
			if event.suspend {
				// Updates may stop a session whose remaining clients all
				// reconnect by themselves; closing them starts that reconnect.
				// For an update, clients in idle terminals are let go as well.
				stateMu.Lock()
				idle := !state.ActiveTurn
				stateMu.Unlock()
				stoppable := clients.reconnecting()
				if idle && clients.count() <= stoppable && !schedules.hasPending() && !crunch.hasPending() {
					reconnect = true
					shutdown.Store(true)
					break running
				}
			}
			if event.stop {
				_ = schedules.cancelPending()
				crunch.stopAll(input, &inputMu)
				shutdown.Store(true)
				break running
			}
			if event.close && clients.count() == 0 && !schedules.hasPending() && !crunch.hasPending() {
				shutdown.Store(true)
				break running
			}
			stateMu.Lock()
			preserveDetachedIdle = (event.detach || event.disconnected || event.handoff || event.suspend) && clients.count() == 0
			stateMu.Unlock()
			if !event.detach && isDetachedAndIdle() {
				shutdown.Store(true)
				break running
			}
		case ask := <-clients.restarts:
			stateMu.Lock()
			active := state.ActiveTurn
			stateMu.Unlock()
			refusal := chatRestartRefusal(active, schedules, crunch, compactor)
			answerChatRestart(ask, refusal)
			if refusal == "" {
				restartNow()
				break running
			}
		case <-idleSignal:
			if isDetachedAndIdle() {
				shutdown.Store(true)
				break running
			}
		case <-scheduleTicker.C:
			for _, message := range takeChatNotices(paths) {
				clients.notice(message)
			}
			stateMu.Lock()
			snapshot := state
			stateMu.Unlock()
			isScheduleBusy := func() bool {
				stateMu.Lock()
				busy := state.ActiveTurn || !state.ThreadLoaded
				stateMu.Unlock()
				return busy || crunch.hasPending() || compactor.running()
			}
			if err := schedules.startDue(input, &inputMu, isScheduleBusy); err != nil {
				fmt.Fprintf(os.Stderr, "Jara scheduled prompt failed to start: %v\n", err)
			}
			if err := schedules.checkLimits(input, &inputMu, isScheduleBusy); err != nil {
				fmt.Fprintf(os.Stderr, "Jara could not ask about the usage limit: %v\n", err)
			}
			isCrunchBusy := func() bool {
				stateMu.Lock()
				busy := state.ActiveTurn || !state.ThreadLoaded
				stateMu.Unlock()
				return busy || schedules.running() || compactor.running()
			}
			if err := crunch.tick(input, &inputMu, isCrunchBusy); err != nil {
				fmt.Fprintf(os.Stderr, "Jara crunch task failed to start: %v\n", err)
			}
			isCompactBusy := func() bool {
				stateMu.Lock()
				busy := state.ActiveTurn || !state.ThreadLoaded
				stateMu.Unlock()
				return busy || schedules.running() || crunch.hasPending()
			}
			if err := compactor.tick(input, &inputMu, snapshot.Agent, isCompactBusy); err != nil {
				fmt.Fprintf(os.Stderr, "Jara idle compaction failed to start: %v\n", err)
			}
			if isDetachedAndIdle() {
				shutdown.Store(true)
				break running
			}
			if agents.poll(time.Now()) {
				clients.broadcast(agents.notification(), appMessage{Method: chatAgentsMethod})
			}
			// Unattended and idle on older agents: restart onto the new ones.
			if len(agents.newer) > 0 && clients.count() == 0 && len(accepted) == 0 &&
				chatRestartRefusal(snapshot.ActiveTurn, schedules, crunch, compactor) == "" &&
				restartsUnattended(schedules, time.Now(), snapshot.Workspace) {
				restartNow()
				break running
			}
		case err := <-serverDone:
			serverExited = true
			if err != nil && !errors.Is(err, io.EOF) {
				result = fmt.Errorf("Codex app-server stopped: %w", err)
			}
			break running
		case err := <-acceptErrors:
			if err != nil && !shutdown.Load() {
				result = fmt.Errorf("chat session listener stopped: %w", err)
			}
			break running
		case <-signals:
			reconnect, cutOff = true, true
			shutdown.Store(true)
			break running
		}
	}

	close(stopAccept)
	_ = listener.Close()
	if ended, err := json.Marshal(map[string]any{"method": "jara/session/ended", "params": map[string]bool{"reconnect": reconnect}}); err == nil {
		clients.broadcast(ended, appMessage{Method: "jara/session/ended"})
	}
	clients.closeAll()
	for {
		select {
		case conn := <-accepted:
			_ = conn.Close()
		default:
			goto drained
		}
	}
drained:
	_ = input.Close()
	if !serverExited {
		select {
		case <-serverDone:
		case <-time.After(2 * time.Second):
			killPersistentChatProcess(server)
			<-serverDone
		}
	}
	stateWriteMu.Lock()
	stateMu.Lock()
	if !cutOff {
		state.ActiveTurn, state.TurnThread, state.TurnID = false, "", ""
		state.Ended = true
	}
	state.Attached = false
	state.AttachedClients = 0
	state.ClientPIDs = nil
	snapshot := state
	stateMu.Unlock()
	_ = writeChatDaemonState(paths, snapshot)
	stateWriteMu.Unlock()
	if restart && result == nil {
		return errChatDaemonRestart
	}
	return result
}

// chatDaemonRunnerHooks say how a session under a control plane lease runs.
type chatDaemonRunnerHooks struct {
	bootstrap string // conversation to load without a window
	keepIdle  bool   // keep running idle with no window attached
}

// bootstrapChatDaemon starts a session no window has opened yet. Responses
// to these requests update the daemon state like a window's would.
func bootstrapChatDaemon(input io.Writer, thread string, state *chatDaemonState, pending map[string]string) {
	resume := map[string]any{"threadId": thread, "approvalsReviewer": protocol.AutoReviewer}
	if state.CWD != "" {
		resume["cwd"] = state.CWD
	}
	requests := []map[string]any{
		{"id": "jara-bootstrap-initialize", "method": "initialize", "params": chatInitializeParams()},
		{"method": "initialized"},
		{"id": "jara-bootstrap-resume", "method": "thread/resume", "params": resume},
	}
	pending[`"jara-bootstrap-initialize"`] = "initialize"
	pending[`"jara-bootstrap-resume"`] = "thread/resume"
	for _, request := range requests {
		if line, err := json.Marshal(request); err == nil {
			_, _ = input.Write(append(line, '\n'))
		}
	}
	state.Initialized = true
}
