package jara

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

type chatLoopOptions struct {
	cwd, id, workspaceLabel string
	machine                 string // where the session runs, shown next to the controls
	persistentSession       bool
	sharedTurnSelection     bool
	initialized             bool
	attachedTurnActive      bool
	attachedTurn            string // the running turn, when the session knows it
	resumeAtStart           bool
	resumeLatest            bool
	reconnect               chatReconnector               // nil when a lost connection ends the interface
	linkLatency             func() (time.Duration, error) // this device's link, for /status
	notice                  string                        // shown in the transcript once it loads
	agents, newerAgents     map[string]string             // the session's agent versions, and newer ones ready
}

func chatLoopWithOptions(c *appConnection, input io.Reader, output io.Writer, options chatLoopOptions) error {
	u := &chatUI{
		c: c, out: output, cwd: options.cwd, thread: options.id, busy: true, startedAt: time.Now(),
		workspaceLabel: options.workspaceLabel, machine: options.machine,
		persistentSession:   options.persistentSession,
		sharedTurnSelection: options.sharedTurnSelection,
		connected:           options.initialized,
		attachedTurnActive:  options.attachedTurnActive,
		resumeAtStart:       options.resumeAtStart, resumeLatest: options.resumeLatest,
		pending: map[string]chatPending{}, pendingTurnModels: map[string]chatTurnRequest{},
		items: map[string]json.RawMessage{}, windowLinkLatency: options.linkLatency,
		statusHidden: loadChatStatusLine(),
	}
	if options.attachedTurnActive {
		u.turn = options.attachedTurn // so /cancel and steering reach it
	}
	u.agentsRunning, u.agentsNewer = options.agents, options.newerAgents
	if options.notice != "" {
		u.afterHistory = options.notice + "\n"
	}
	u.reconnect = options.reconnect
	defer func() {
		u.stopReconnecting()
		if u.c != c {
			u.c.close() // the caller closes the connection it passed in
		}
	}()
	if terminalIn, terminalOut, ok := chatInteractiveFiles(input, output); ok {
		return chatTerminalLoop(u, terminalIn, terminalOut)
	}
	return chatPlainLoop(u, input, output)
}

func chatPlainLoop(u *chatUI, input io.Reader, output io.Writer) error {
	u.out = output
	u.print("Jara conversation · /help for commands · Ctrl-C cancels a turn; while idle it stops the session\n")
	if err := u.initializeChatServer(); err != nil {
		return err
	}
	lines := make(chan string)
	inputErrors := make(chan error, 1)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		scanner := protocol.NewLineScanner(input)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-stop:
				return
			}
		}
		inputErrors <- scanner.Err()
	}()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt)
	defer signal.Stop(signals)
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	for {
		select {
		case message := <-u.c.messages:
			if err := u.event(message); err != nil {
				return err
			}
		case err := <-u.c.errors:
			if !u.connectionLost(err) {
				return fmt.Errorf("Codex app-server disconnected: %w", err)
			}
		case result := <-u.reconnectRuns:
			if err := u.acceptReconnect(result); err != nil {
				return err
			}
		case apply := <-u.background:
			apply()
		case line := <-lines:
			quit, err := u.line(line)
			if err != nil {
				return err
			}
			if quit {
				return nil
			}
		case err := <-inputErrors:
			return err
		case <-signals:
			if u.agentTurnActive() || (u.busy && !u.persistentSession) {
				if err := u.interrupt(); err != nil {
					return err
				}
			} else {
				if err := u.stopIdleSession(); err != nil {
					return err
				}
				return nil
			}
		case now := <-timer.C:
			if _, err := u.autoApproveExpired(now); err != nil {
				return err
			}
			for id, pending := range u.pending {
				if now.After(pending.deadline) {
					if err := u.expireChatRequest(id, pending); err != nil {
						return err
					}
				}
			}
		}
	}
}
