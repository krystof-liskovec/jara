package jara

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/protocol"
)

// offlineBudget bounds the final checkpoint of a session stopped while it
// works; the Jara daemon waits longer than this for its sessions to stop.
const offlineBudget = 15 * time.Second

// runLocalRunnerDaemon is `jara _runner-daemon`: the persistent conversation
// service of a workspace whose agent runs on this device. It is the remote
// host's chat daemon, run against the local checkout with the local agent
// CLIs. A workspace attached to a remote also gets a checkpoint after every
// turn and a tunnel that lets other devices attach through the remote host;
// a local-only workspace (no RemoteName) runs without either.
func runLocalRunnerDaemon(q Request) error {
	attached := q.RemoteName != ""
	if q.UserInterface != "jara" || q.Runner == "" || q.Root == "" || attached && !nameRE.MatchString(q.Workspace) {
		return fmt.Errorf("invalid local runner request")
	}
	paths, err := chatDaemonPathSet(q.ID)
	if err != nil {
		return err
	}
	if err = waitForChatDaemonPID(paths); err != nil {
		return err
	}
	defer removeChatDaemonPID(paths, os.Getpid())
	var remote Remote
	if attached {
		config, err := readConfig()
		if err != nil {
			return err
		}
		var ok bool
		if remote, ok = config.Remotes[q.RemoteName]; !ok {
			return fmt.Errorf("remote %s is not configured", q.RemoteName)
		}
	}
	cwd := filepath.Join(q.Root, filepath.FromSlash(q.Subdir))
	if !pathWithin(q.Root, cwd) {
		return fmt.Errorf("working directory is outside the checkout")
	}
	server, err := localRunnerAgentServer(q, cwd)
	if err != nil {
		return err
	}
	input, err := server.StdinPipe()
	if err != nil {
		return err
	}
	output, err := server.StdoutPipe()
	if err != nil {
		input.Close()
		return err
	}
	server.Stderr = os.Stderr
	if err = server.Start(); err != nil {
		input.Close()
		return fmt.Errorf("start local Codex app-server: %w", err)
	}
	stopServer := func() { input.Close(); killPersistentChatProcess(server); _ = server.Wait() }
	_ = os.Remove(paths.socket)
	listener, err := net.Listen("unix", paths.socket)
	if err != nil {
		stopServer()
		return err
	}
	defer os.Remove(paths.socket)
	if err = os.Chmod(paths.socket, 0600); err != nil {
		listener.Close()
		stopServer()
		return err
	}
	schedules, err := newChatScheduleManager(paths.schedules)
	if err != nil {
		listener.Close()
		stopServer()
		return fmt.Errorf("load scheduled prompts: %w", err)
	}
	crunch, err := newChatCrunchManager(paths.crunch)
	if err != nil {
		listener.Close()
		stopServer()
		return fmt.Errorf("load crunch task: %w", err)
	}
	if q.Continue != "" && q.Conversation != "" {
		// Work interrupted when this device last stopped continues first.
		if _, err = schedules.add(q.Conversation, q.Continue, time.Now().Add(time.Second)); err != nil {
			listener.Close()
			stopServer()
			return err
		}
	}
	state := chatDaemonState{WorkspaceID: q.ID, Workspace: filepath.Base(q.Root), CWD: cwd, Conversation: q.Conversation, PID: os.Getpid(), CreatedAt: time.Now().UnixNano()}
	if err = writeChatDaemonState(paths, state); err != nil {
		listener.Close()
		stopServer()
		return err
	}
	current := func() chatDaemonState {
		saved, _, _ := readSavedChatDaemonState(q.ID, paths)
		return saved
	}
	if !attached && q.Epoch > 0 {
		// A v2 client's folder under a control plane lease: the control
		// plane continues interrupted work elsewhere and stops the session.
		hooks := chatDaemonRunnerHooks{keepIdle: true}
		if q.Headless {
			hooks.bootstrap = q.Conversation
		}
		return serveChatDaemon(listener, server, input, output, paths, schedules, crunch, &state, hooks)
	}
	if !attached {
		// Nothing else can continue a local-only folder's work: record what
		// was running for the Jara daemon, or the next window, to continue.
		hooks := chatDaemonRunnerHooks{interrupted: func(stopped chatDaemonState, _ bool) {
			if err := saveDaemonResume(q, stopped); err != nil {
				fmt.Fprintln(os.Stderr, "Could not record the interrupted work:", err)
			}
		}}
		if q.Headless {
			hooks.bootstrap = q.Conversation
		}
		return serveChatDaemon(listener, server, input, output, paths, schedules, crunch, &state, hooks)
	}
	status := func() runnerHeartbeat {
		saved := current()
		return runnerHeartbeat{Busy: saved.ActiveTurn, Pending: schedules.hasPending() || crunch.hasPending(), Conversation: saved.Conversation}
	}
	runner := newLocalRunner(remote, q, paths, status)
	go runner.linkLoop(paths.socket)
	go runner.midTurnCheckpoints(current)
	go runner.idleSyncs(current)
	go watchSleep(runner.stop, func(shutdown bool) { runner.goingToSleep(current(), shutdown, sleepBudget) })
	// Conversations this device had before it was attached, or kept while
	// another machine ran the workspace, reach the host without waiting for
	// a turn.
	if hasUnsentThreads(q.ID, q.Root) {
		runner.checkpointLater(state)
	}
	hooks := runner.hooks()
	// Stopped while working (shutdown, logout, the Jara daemon stopping):
	// the remote host continues at once instead of the work being dropped.
	hooks.interrupted = func(stopped chatDaemonState, pending bool) {
		runner.goOffline(stopped, runnerHeartbeat{Busy: stopped.ActiveTurn, Pending: pending,
			Conversation: stopped.Conversation, Shutdown: true}, offlineBudget)
	}
	var signaled atomic.Bool
	hooks.signaled = func() { signaled.Store(true) }
	if q.Headless {
		// The daemon took the conversation back: keep it loaded and running
		// here, as if a window had opened it and detached.
		hooks.bootstrap, hooks.keepIdle = q.Conversation, true
	}
	result := serveChatDaemon(listener, server, input, output, paths, schedules, crunch, &state, hooks)
	runner.stopLink()
	if !runner.isLost() && !runner.released {
		// The session ended here (for example /quit): save the final state and
		// free the workspace so any device, or the remote host, continues it.
		final, _, _ := readSavedChatDaemonState(q.ID, paths)
		if err = runner.handOver(final); err != nil {
			fmt.Fprintln(os.Stderr, "The workspace stays assigned to this device:", err)
		} else if signaled.Load() {
			// Shut down or logged out while idle: this device is still the
			// conversation's home, so its daemon takes it back after boot.
			if err = saveRunnerReclaim(q); err != nil {
				fmt.Fprintln(os.Stderr, "Could not record the workspace to take back:", err)
			}
		}
	}
	return result
}

// localRunnerAgentServer starts Jara's agent router over the local Codex
// app-server, with the local Claude Code CLI when installed.
func localRunnerAgentServer(q Request, cwd string) (*exec.Cmd, error) {
	codex, err := exec.LookPath(protocol.CodexExecutable())
	if err != nil {
		return nil, fmt.Errorf("Jara needs the Codex CLI on PATH (Claude Code runs through it too); install it: %w", err)
	}
	codexArgs, err := configuredCodexArgs(q.CodexArgs)
	if err != nil {
		return nil, err
	}
	runtime := codexChatRuntime
	runtime.binary = codex
	binary, args, err := runtime.command(codexArgs)
	if err != nil {
		return nil, err
	}
	binary, args = agentServerCommand(binary, args, q.Runtime, q.AgentExplicit, q.AgentArgs)
	server := exec.Command(binary, args...)
	server.Dir = cwd
	server.Env = append(os.Environ(), agentrouter.PortableThreadsEnv+"=1")
	if os.Getenv("JARA_CLAUDE_BIN") == "" {
		if claude, lookErr := exec.LookPath("claude"); lookErr == nil {
			server.Env = append(server.Env, "JARA_CLAUDE_BIN="+claude)
		}
	}
	isolatePersistentChatProcess(server)
	return server, nil
}

// startLocalRunnerDaemon starts `jara _runner-daemon` and connects to it.
func startLocalRunnerDaemon(q Request) (net.Conn, error) {
	paths, err := chatDaemonPathSet(q.ID)
	if err != nil {
		return nil, err
	}
	if conn, dialErr := net.DialTimeout("unix", paths.socket, 250*time.Millisecond); dialErr == nil {
		return conn, nil
	}
	_ = os.Remove(paths.socket)
	pid, err := startChatDaemonProcess(q, paths.log)
	if err != nil {
		return nil, err
	}
	if err = fsutil.WritePrivateFile(paths.pid, []byte(fmt.Sprintf("%d\n", pid))); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(chatDaemonStartupTimeout)
	for time.Now().Before(deadline) {
		if conn, dialErr := net.DialTimeout("unix", paths.socket, 250*time.Millisecond); dialErr == nil {
			return conn, nil
		}
		if chatDaemonPID(paths) == 0 {
			log, _ := os.ReadFile(paths.log)
			return nil, fmt.Errorf("local agent session failed to start: %s", strings.TrimSpace(string(log)))
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, fmt.Errorf("local agent session startup timed out")
}
