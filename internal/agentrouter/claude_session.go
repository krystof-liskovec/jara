package agentrouter

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

// claudeSession runs one Claude Code conversation in stream-json mode:
// prompts and control requests go to stdin, events come from stdout, and
// permission checks arrive as can_use_tool control requests.
type claudeSession struct {
	r           *agentRouter
	thread      *Thread
	backendID   string
	resume      bool
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	exited      chan struct{} // closed once the running process exited
	stopping    chan struct{} // closed when Jara stops it: its output is dropped
	stderr      *tailBuffer
	model       string
	effort      string
	plan        bool
	mode        string // permission mode the running process uses
	credentials string // the sign-in the running process started with
	account     string // the pool account the running process started with

	compacting    bool        // the running turn is Claude Code's /compact
	contextTokens int64       // tokens in context after the latest model call
	contextWindow int64       // model context window Claude Code reported
	contextUsage  claudeUsage // the latest model call's tokens, for /context

	resolvedModel string            // concrete model Claude Code reported at startup
	mcpServers    []claudeMCPStatus // the MCP servers it reported at startup

	turnID       string
	turnCount    int
	turnStarted  time.Time
	idleSince    time.Time // when the session last finished work (see stopIfIdle)
	tokens       int64
	goalTurn     bool
	crunchTurn   bool // started by crunch, which drives the next turn itself
	usageLimited bool
	queued       []queuedClaudeTurn
	interrupted  bool
	unanswered   bool   // a steered message no model call has started after
	steerText    string // that message
	wakeText     string // a background subagent finished while idle: the turn's label
	wakePrompt   string // and what to tell the main agent if Claude Code does not continue
	reply        strings.Builder
	textItem     string
	blockText    strings.Builder
	itemCount    int
	tools        map[string]*claudeTool
	approvals    map[string]claudeApproval
	controlSeq   int
}

type claudeTool struct {
	id, name string
	input    map[string]any
	item     map[string]any
}

type queuedClaudeTurn struct {
	id                  json.RawMessage
	message, transcript string
	request             claudeTurnRequest
}

// claudeTurnRequest is what a user's turn brings besides its text. It belongs
// to that turn alone: the model and effort are kept only once it starts.
type claudeTurnRequest struct {
	images        []map[string]any
	model, effort string
}

type claudeApproval struct {
	requestID string
	input     map[string]any
	questions []string // AskUserQuestion: the question texts, in order
}

func newClaudeSession(r *agentRouter, thread *Thread, backendID string, resume bool) *claudeSession {
	return &claudeSession{r: r, thread: thread, backendID: backendID, resume: resume, tools: map[string]*claudeTool{}, approvals: map[string]claudeApproval{}}
}

type tailBuffer struct {
	mu   sync.Mutex
	data []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if len(b.data) > 4096 {
		b.data = b.data[len(b.data)-4096:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.data))
}

func (s *claudeSession) startProcess() error {
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--permission-prompt-tool", "stdio"}
	args = append(args, s.r.claudeArgs...)
	if s.resume {
		args = append(args, "--resume", s.backendID)
	} else {
		args = append(args, "--session-id", s.backendID)
	}
	s.model, s.effort = protocol.ClaudeCLIModel(s.thread.Model), s.thread.Effort
	if s.model != "" {
		args = append(args, "--model", s.model)
	}
	if s.effort != "" {
		args = append(args, "--effort", s.effort)
	}
	s.mode = s.permissionMode()
	if s.mode != "default" {
		args = append(args, "--permission-mode", s.mode)
	}
	cmd := exec.Command(protocol.ClaudeExecutable(), args...)
	cmd.Dir = s.thread.CWD
	isolateClaudeProcess(cmd)
	// Forward subagents' messages so they can be viewed. An environment
	// variable, unlike the matching flag, is ignored by older Claude Code.
	cmd.Env = append(claudeEnv(agentEnv(os.Environ())), "CLAUDE_CODE_FORWARD_SUBAGENT_TEXT=1")
	s.credentials = claudeCredentialStamp()
	lentStamp, lentStarted, lent := lendClaude(cmd, cmd.Env)
	if lent {
		s.credentials = lentStamp
		defer lentStarted()
	}
	if account, ok := currentAccount(protocol.AgentClaude); ok {
		s.account = account.ID
	}
	s.stderr = &tailBuffer{}
	cmd.Stderr = s.stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("start Claude Code: %w", err)
	}
	exited, stopping := make(chan struct{}), make(chan struct{})
	s.cmd, s.stdin, s.exited, s.stopping, s.resume = cmd, stdin, exited, stopping, true
	s.markIdle()
	s.armIdleStop(cmd, ClaudeIdleTimeout)
	events := s.r.events
	send := func(event routerEvent) {
		select {
		case events <- event:
		case <-stopping:
		}
	}
	go func() {
		scanner := protocol.NewLineScanner(stdout)
		for scanner.Scan() {
			send(routerEvent{source: "claude", session: s, process: cmd, line: append([]byte(nil), scanner.Bytes()...)})
		}
		err := cmd.Wait()
		close(exited)
		send(routerEvent{source: "claude", session: s, process: cmd, exited: fmt.Errorf("exit: %v", err)})
	}()
	return nil
}

func (s *claudeSession) write(message any) error {
	if s.stdin == nil {
		return fmt.Errorf("Claude Code is not running")
	}
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	_, err = s.stdin.Write(append(data, '\n'))
	return err
}

func (s *claudeSession) control(subtype string, fields map[string]any) {
	s.controlSeq++
	request := map[string]any{"subtype": subtype}
	for key, value := range fields {
		request[key] = value
	}
	_ = s.write(map[string]any{"type": "control_request", "request_id": "jara-" + strconv.Itoa(s.controlSeq), "request": request})
}

// ensureProcess starts Claude Code or adapts the running process to the
// thread's model and effort. Effort has no runtime control, so changing it
// restarts the process on the same session.
func (s *claudeSession) ensureProcess() error {
	model, effort := protocol.ClaudeCLIModel(s.thread.Model), s.thread.Effort
	if s.cmd != nil && (effort != s.effort || model == "" && s.model != "" || s.credentials != s.currentCredentials()) {
		s.stop()
	}
	if s.cmd == nil {
		return s.startProcess()
	}
	if model != s.model {
		s.control("set_model", map[string]any{"model": model})
		s.model, s.resolvedModel = model, ""
	}
	return nil
}

// startTurn sends message as a new turn, which the conversation record shows
// as transcript. The entry is added only once the turn really opens, so a
// queued or rejected message cannot take the running turn's reply.
func (s *claudeSession) startTurn(id json.RawMessage, message, transcript string) error {
	return s.startTurnRecorded(id, message, transcript, true, claudeTurnRequest{})
}

// startRequestedTurn is startTurn for a user's turn with its images and the
// model and effort it chose.
func (s *claudeSession) startRequestedTurn(id json.RawMessage, message, transcript string, request claudeTurnRequest) error {
	return s.startTurnRecorded(id, message, transcript, true, request)
}

// startTurnRecorded is startRequestedTurn; record false adds no transcript
// entry, for a turn that is not part of the exchange, like a compaction.
func (s *claudeSession) startTurnRecorded(id json.RawMessage, message, transcript string, record bool, request claudeTurnRequest) error {
	if s.turnID != "" {
		if s.goalTurn && id != nil {
			// The user's message runs right after the goal continuation.
			s.queued = append(s.queued, queuedClaudeTurn{id: id, message: message, transcript: transcript, request: request})
			return nil
		}
		if id != nil {
			s.r.fail(id, "a Claude Code turn is already running")
		}
		return nil
	}
	if id != nil {
		s.goalTurn = false
		s.crunchTurn = strings.HasPrefix(string(id), `"jara-crunch-`)
	}
	model, effort := s.thread.Model, s.thread.Effort
	if request.model != "" {
		s.thread.Model = request.model
	}
	if request.effort != "" {
		s.thread.Effort = request.effort
	}
	if err := s.ensureProcess(); err != nil {
		s.thread.Model, s.thread.Effort = model, effort
		if id != nil {
			s.r.fail(id, err.Error())
		} else {
			s.r.failUnrequestedTurn(s, transcript, err)
		}
		return nil
	}
	if record {
		s.thread.beginTurn(transcript, protocol.AgentClaude)
	}
	s.openTurn(id)
	content := append([]map[string]any{{"type": "text", "text": message}}, request.images...)
	if err := s.write(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}}); err != nil {
		s.finishTurn("failed", "send prompt to Claude Code: "+err.Error())
	}
	return nil
}

// openTurn starts tracking a turn and announces it; a nil id answers no
// request, as for a turn Claude Code started by itself.
func (s *claudeSession) openTurn(id json.RawMessage) {
	s.turnCount++
	s.turnID = s.backendID + "-turn-" + strconv.Itoa(s.turnCount)
	s.interrupted = false
	s.wakeText, s.wakePrompt = "", "" // this turn takes up any finished background subagent
	s.reply.Reset()
	s.turnStarted, s.tokens = time.Now(), 0
	turn := map[string]any{"id": s.turnID, "status": "inProgress"}
	if id != nil {
		s.r.finishTurnSelection(id, true)
		s.r.reply(id, map[string]any{"turn": turn})
	}
	s.r.notify("turn/started", map[string]any{"threadId": s.thread.ID, "turn": turn})
	for i := range s.thread.Segments {
		if s.thread.Segments[i].BackendID == s.backendID {
			s.thread.Segments[i].Started = true
		}
	}
	s.thread.Save()
}

func (s *claudeSession) interrupt() {
	if s.turnID == "" || s.cmd == nil {
		return
	}
	s.interrupted = true
	s.control("interrupt", nil)
}

// permissionMode maps Plan mode and the thread's approvals reviewer to Claude
// Code's permission modes. Plan mode takes precedence; auto mode lets Claude
// Code's classifier decide approvals instead of asking the user.
func (s *claudeSession) permissionMode() string {
	switch {
	case s.plan:
		return "plan"
	case s.thread.autoApprovals():
		return "auto"
	default:
		return "default"
	}
}

// syncPermissionMode applies a changed permission mode to the running process.
func (s *claudeSession) syncPermissionMode() {
	mode := s.permissionMode()
	if s.cmd != nil && mode != s.mode {
		s.control("set_permission_mode", map[string]any{"mode": mode})
		s.mode = mode
	}
}

func (s *claudeSession) setPlanMode(plan bool) {
	s.plan = plan
	s.syncPermissionMode()
	s.r.notify("thread/settings/updated", map[string]any{"threadId": s.thread.ID, "threadSettings": map[string]any{"collaborationMode": map[string]any{"mode": map[bool]string{true: "plan", false: "default"}[plan]}}})
}

// claudeStopGrace is how long Claude Code gets to exit by itself once its
// input ends.
const claudeStopGrace = 2 * time.Second

// stop ends Claude Code's input, gives it a moment to exit by itself, then
// kills it with its process group, so no MCP server or background command
// it started is left behind.
func (s *claudeSession) stop() {
	if s.cmd != nil && s.cmd.Process != nil {
		close(s.stopping)
		_ = s.stdin.Close()
		select {
		case <-s.exited:
		case <-time.After(claudeStopGrace):
		}
		killClaudeProcess(s.cmd)
	}
	s.cmd, s.stdin = nil, nil
}

func (s *claudeSession) processExited(err error) {
	if s.cmd == nil {
		return // stopped deliberately
	}
	s.cmd, s.stdin = nil, nil
	if s.turnID != "" {
		detail := s.stderr.String()
		if detail == "" && err != nil {
			detail = err.Error()
		}
		s.finishTurn("failed", "Claude Code exited unexpectedly: "+detail)
	}
}

func (s *claudeSession) finishTurn(status, message string) {
	if s.turnID == "" {
		return
	}
	if s.unanswered {
		// Claude Code runs the message next; follow it as a new turn.
		defer s.continueSteeredTurn()
	}
	s.closeTextItem()
	compacted := s.compacting
	s.finishCompaction()
	if turn := s.thread.lastTurn(); turn != nil && s.reply.Len() > 0 && !compacted {
		turn.Reply = s.reply.String()
		turn.Model, turn.Effort, turn.Resolved = s.thread.Model, s.thread.Effort, s.resolvedModel
	}
	s.thread.Save()
	turn := map[string]any{"id": s.turnID, "status": status}
	if message != "" {
		failure := map[string]any{"message": message}
		if s.usageLimited {
			failure["codexErrorInfo"] = "usageLimitExceeded" // lets crunch wait for the reset
		}
		turn["error"] = failure
	}
	for id := range s.approvals {
		delete(s.r.approvals, id)
	}
	s.approvals = map[string]claudeApproval{}
	s.tools = map[string]*claudeTool{}
	s.turnID = ""
	s.markIdle()
	s.r.notify("turn/completed", map[string]any{"threadId": s.thread.ID, "turn": turn})
	if compacted {
		s.goalTurn, s.usageLimited = false, false
		return
	}
	s.r.afterClaudeTurn(s, status, s.reply.String(), s.tokens, time.Since(s.turnStarted))
	s.goalTurn, s.usageLimited = false, false
}
