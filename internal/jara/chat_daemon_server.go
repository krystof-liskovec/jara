package jara

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/machine"
	"krystof.liskovec/jara/internal/protocol"
)

// runChatDaemon is `jara _chat-daemon`: a workspace's session under a
// control plane lease, on a worker or in a client's folder. It runs the
// agent router over the machine's Codex and Claude Code CLIs in q.Root, and
// serves windows on its socket. The control plane continues interrupted work
// elsewhere, so the session keeps nothing to resume itself.
func runChatDaemon(q Request) error {
	err := serveChatDaemonSession(q)
	if errors.Is(err, errChatDaemonRestart) { // this one ended: start its successor
		return restartChatDaemon(q)
	}
	if paths, pathErr := chatDaemonPathSet(q.ID); pathErr == nil {
		_ = os.Remove(chatRestartMarker(paths))
	}
	return err
}

func serveChatDaemonSession(q Request) error {
	if q.UserInterface != "jara" || !nameRE.MatchString(q.ID) || !filepath.IsAbs(q.Root) {
		return fmt.Errorf("invalid session request")
	}
	paths, err := chatDaemonPathSet(q.ID)
	if err != nil {
		return err
	}
	if err = applySessionConfig(paths); err != nil {
		return err
	}
	name := q.Workspace
	if name == "" {
		name = filepath.Base(q.Root)
	}
	_ = os.Setenv(workspaceEnv, name) // the agents' delegated tasks belong to it
	defer stopWorkspaceTasks(name)    // and end with the session on this machine
	_ = os.Setenv(sessionSocketEnv, paths.socket)
	if err = waitForChatDaemonPID(paths); err != nil {
		return err
	}
	defer removeChatDaemonPID(paths, os.Getpid())
	if info, statErr := os.Lstat(q.Root); statErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("the workspace's folder is unavailable: %s", q.Root)
	}
	server, err := sessionAgentServer(q, q.Root)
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
		return fmt.Errorf("start the agent router: %w", err)
	}
	stopServer := func() { input.Close(); killPersistentChatProcess(server); _ = server.Wait() }
	_ = os.Remove(paths.socket)
	listener, err := net.Listen("unix", paths.socket)
	if err != nil {
		stopServer()
		return err
	}
	defer os.Remove(paths.socket)
	fail := func(err error) error { listener.Close(); stopServer(); return err }
	if err = os.Chmod(paths.socket, 0600); err != nil {
		return fail(err)
	}
	schedules, err := newChatScheduleManager(paths.schedules)
	if err != nil {
		return fail(fmt.Errorf("load scheduled prompts: %w", err))
	}
	crunch, err := newChatCrunchManager(paths.crunch)
	if err != nil {
		return fail(fmt.Errorf("load crunch task: %w", err))
	}
	if q.Continue != "" && q.Conversation != "" {
		// A turn interrupted elsewhere continues first (a failover).
		if _, err = schedules.add(q.Conversation, q.Continue, time.Now().Add(time.Second)); err != nil {
			return fail(err)
		}
	}
	state := chatDaemonState{WorkspaceID: q.ID, Workspace: name, CWD: q.Root, Conversation: q.Conversation, PID: os.Getpid(), CreatedAt: time.Now().UnixNano(),
		AgentLaunchers: machine.RunningAgents()}
	if joined, loadErr := machine.Load(machine.Dir()); loadErr == nil {
		state.Machine = joined.Name
	}
	if err = writeChatDaemonState(paths, state); err != nil {
		return fail(err)
	}
	hooks := chatDaemonRunnerHooks{keepIdle: true}
	if q.Headless {
		hooks.bootstrap = q.Conversation // load it, so a continuation starts without a window
	}
	return serveChatDaemon(listener, server, input, output, paths, schedules, crunch, &state, hooks)
}

// sessionAgentServer starts Jara's agent router over this machine's Codex
// app-server, with Claude Code when it is installed.
func sessionAgentServer(q Request, cwd string) (*exec.Cmd, error) {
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

func waitForChatDaemonPID(paths chatDaemonPaths) error {
	defer os.Remove(paths.start)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if chatDaemonPID(paths) == os.Getpid() {
			_ = os.Remove(paths.start)
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("the session's launcher did not register its process")
}
