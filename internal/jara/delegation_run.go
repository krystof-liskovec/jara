package jara

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/wire"
)

// Permission levels for delegated runs. A delegated run has nobody to ask,
// so the runner answers the agent's approval requests from the level, and
// gives Codex the matching sandbox.
const (
	permissionReadOnly = "read-only"
	permissionEdit     = "edit"
	permissionFull     = "full"
)

func validPermission(p string) bool {
	return p == permissionReadOnly || p == permissionEdit || p == permissionFull
}

// delegatedSandbox is the Codex sandbox for a permission level.
func delegatedSandbox(permission string) string {
	switch permission {
	case permissionReadOnly:
		return "read-only"
	case permissionFull:
		return "danger-full-access"
	}
	return "workspace-write"
}

// approvalDecision answers an approval request: read-only allows nothing,
// edit allows file changes, full allows everything.
func approvalDecision(permission, method string) string {
	switch {
	case permission == permissionFull:
		return "accept"
	case permission == permissionEdit && method == "item/fileChange/requestApproval":
		return "accept"
	}
	return "decline"
}

// launchTaskRun starts run as a process of its own session, so it outlives
// the MCP server that started it; this process reaps it when it ends first.
func launchTaskRun(task delegatedTask, run int) (int, error) {
	self, err := os.Executable()
	if err != nil {
		return 0, err
	}
	log, err := os.OpenFile(taskFile(task, "log", run), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return 0, err
	}
	defer log.Close()
	cmd := exec.Command(self, "_delegate-run", task.ID, strconv.Itoa(run))
	cmd.Dir = task.CWD
	cmd.Stdout, cmd.Stderr = log, log
	cmd.Env = append(os.Environ(), "JARA_TASK_ID="+task.ID, "JARA_DELEGATION_DEPTH="+strconv.Itoa(task.Depth))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return 0, fmt.Errorf("start task: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return cmd.Process.Pid, nil
}

// runDelegatedTask is jara _delegate-run ID RUN. It records the outcome even
// when the agent fails, so callers never wait forever.
func runDelegatedTask(id, rawRun string) error {
	run, err := strconv.Atoi(rawRun)
	if err != nil || run < 1 {
		return fmt.Errorf("invalid task run")
	}
	task, err := loadTask(id)
	if err != nil {
		return err
	}
	prompt, err := os.ReadFile(taskFile(task, "prompt", run))
	if err != nil {
		return err
	}
	fmt.Printf("Jara task %s · %s · %s permissions\n%s\n\n", task.ID, protocol.AgentDisplayName(task.Agent), task.Permission, strings.TrimSpace(string(prompt)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, thread, runErr := driveTaskRun(ctx, task, run, string(prompt), os.Stdout)
	status, exitCode := taskSucceeded, 0
	if runErr != nil {
		status, exitCode = taskFailed, 1
		fmt.Println("error:", runErr)
	}
	if result != "" {
		_ = os.WriteFile(taskFile(task, "result", run), []byte(result), 0600)
	}
	_, err = updateTask(id, func(t *delegatedTask) error {
		if t.Status == taskRunning && t.Runs == run {
			t.Status, t.ExitCode = status, exitCode
		}
		if thread != "" {
			t.Session = thread
		}
		return nil
	})
	fmt.Printf("\nJara task %s %s.\n", task.ID, status)
	return err
}

// taskRun follows one turn: the agent's last message is its result.
type taskRun struct {
	mu      sync.Mutex
	thread  string
	turn    string
	result  string
	done    chan error
	log     io.Writer
	ended   bool
	allowed string // the permission level
}

func (r *taskRun) handle(_ context.Context, method string, params json.RawMessage, notification bool) (any, error) {
	if !notification {
		if strings.HasSuffix(method, "/requestApproval") {
			decision := approvalDecision(r.allowed, method)
			fmt.Fprintf(r.log, "(%s: %s)\n", strings.TrimSuffix(strings.TrimPrefix(method, "item/"), "/requestApproval"), decision)
			return map[string]string{"decision": decision}, nil
		}
		return nil, errors.New("a delegated run cannot answer questions; it works from its brief")
	}
	var p struct {
		ThreadID string `json:"threadId"`
		Item     struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Command string `json:"command"`
		} `json:"item"`
		Turn struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"turn"`
	}
	_ = json.Unmarshal(params, &p)
	r.mu.Lock()
	defer r.mu.Unlock()
	if p.ThreadID != "" && r.thread != "" && p.ThreadID != r.thread {
		return nil, nil // another conversation's
	}
	switch method {
	case "item/completed":
		switch p.Item.Type {
		case "agentMessage":
			r.result = p.Item.Text
			fmt.Fprintln(r.log, p.Item.Text)
		case "commandExecution":
			fmt.Fprintln(r.log, "$ "+p.Item.Command)
		case "fileChange":
			fmt.Fprintln(r.log, "(edited files)")
		}
	case "turn/completed":
		if r.ended || r.turn != "" && p.Turn.ID != "" && p.Turn.ID != r.turn {
			return nil, nil
		}
		r.ended = true
		var err error
		switch {
		case p.Turn.Error != nil:
			err = errors.New(p.Turn.Error.Message)
		case p.Turn.Status != "" && p.Turn.Status != "completed":
			err = fmt.Errorf("the turn ended %s", p.Turn.Status)
		}
		r.done <- err
	}
	return nil, nil
}

// driveTaskRun runs one turn of the task through a router of its own and
// returns the agent's final message and the conversation's ID.
func driveTaskRun(ctx context.Context, task delegatedTask, run int, prompt string, log io.Writer) (string, string, error) {
	server, err := sessionAgentServer(Request{Runtime: task.Agent, AgentExplicit: true}, task.CWD)
	if err != nil {
		return "", "", err
	}
	server.Stderr = log
	stdin, err := server.StdinPipe()
	if err != nil {
		return "", "", err
	}
	stdout, err := server.StdoutPipe()
	if err != nil {
		return "", "", err
	}
	if err = server.Start(); err != nil {
		return "", "", fmt.Errorf("start the agent router: %w", err)
	}
	defer func() {
		stdin.Close()
		ended := make(chan struct{})
		go func() { _ = server.Wait(); close(ended) }()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			_ = syscall.Kill(-server.Process.Pid, syscall.SIGKILL)
			<-ended
		}
	}()
	r := &taskRun{done: make(chan error, 1), log: log, allowed: task.Permission}
	conn := wire.NewPlainConn(wire.Pipe(stdout, stdin), r.handle)
	call := func(method string, params, result any) error {
		callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		return conn.Call(callCtx, method, params, result)
	}
	if err = call("initialize", map[string]any{"clientInfo": map[string]string{"name": "jara-task", "title": "Jara delegated task", "version": buildinfo.Version()},
		"capabilities": map[string]bool{"experimentalApi": true}}, nil); err != nil {
		return "", "", fmt.Errorf("initialize the agent router: %w", err)
	}
	_ = conn.Notify("initialized", nil)
	var opened struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	open := map[string]any{"cwd": task.CWD, "sandbox": delegatedSandbox(task.Permission), "approvalPolicy": "never"}
	if task.Model != "" {
		open["model"] = task.Model
	}
	method := "thread/start"
	if run > 1 {
		method, open["threadId"] = "thread/resume", task.Session
	}
	if err = call(method, open, &opened); err != nil {
		return "", "", fmt.Errorf("%s: %w", method, err)
	}
	r.mu.Lock()
	r.thread = opened.Thread.ID
	r.mu.Unlock()
	var started struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	turn := map[string]any{"threadId": opened.Thread.ID, "input": []map[string]string{{"type": "text", "text": prompt}}}
	if err = call("turn/start", turn, &started); err != nil {
		return "", opened.Thread.ID, fmt.Errorf("turn/start: %w", err)
	}
	r.mu.Lock()
	r.turn = started.Turn.ID
	r.mu.Unlock()
	select {
	case err = <-r.done:
	case <-conn.Done():
		err = fmt.Errorf("the agent router stopped: %v", conn.Err())
	case <-ctx.Done():
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = conn.Call(stopCtx, "turn/interrupt", map[string]string{"threadId": opened.Thread.ID, "turnId": started.Turn.ID}, nil)
		cancel()
		err = errors.New("cancelled")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.result, opened.Thread.ID, err
}
