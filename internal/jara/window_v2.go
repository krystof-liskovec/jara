package jara

import (
	"fmt"
	"net"
	"os"
	"time"
)

// RunWindow runs Jara's chat interface on a v2 window: a connection the
// control plane carries to a workspace's session daemon. reconnect opens a
// new window when the session closes this one (it moved, or restarted). It
// shows conversation, or the session's current one when that is empty, or
// starts a new one with newConversation.
func RunWindow(conn net.Conn, reconnect func() (net.Conn, error), conversation string, newConversation bool) error {
	return RunLinkedWindow(conn, reconnect, conversation, newConversation, nil)
}

// RunLinkedWindow is RunWindow on a client, whose /status also shows the
// round trip linkLatency measures to the control plane.
func RunLinkedWindow(conn net.Conn, reconnect func() (net.Conn, error), conversation string, newConversation bool, linkLatency func() (time.Duration, error)) error {
	app := startChatConnection(conn)
	defer app.close()
	ready, err := awaitRemoteChatReady(app)
	if err != nil {
		return err
	}
	if ready.CWD == "" {
		return fmt.Errorf("the session returned no workspace path")
	}
	if conversation == "" && !newConversation {
		conversation = ready.Conversation
	}
	options := chatLoopOptions{
		cwd: ready.CWD, id: conversation, workspaceLabel: ready.Workspace, machine: ready.Machine,
		persistentSession: true, initialized: ready.Initialized, attachedTurnActive: ready.ActiveTurn, attachedTurn: ready.TurnID,
		sharedTurnSelection: ready.TurnSelection, linkLatency: linkLatency,
		agents: ready.Agents, newerAgents: ready.NewerAgents,
	}
	if reconnect != nil {
		options.reconnect = func(string) (*appConnection, remoteChatServerReady, error) {
			next, err := reconnect()
			if err != nil {
				return nil, remoteChatServerReady{}, err
			}
			app := startChatConnection(next)
			ready, err := awaitRemoteChatReady(app)
			if err == nil && ready.CWD == "" {
				err = fmt.Errorf("the session returned no workspace path")
			}
			if err != nil {
				app.close()
				return nil, remoteChatServerReady{}, err
			}
			return app, ready, nil
		}
	}
	return chatLoopWithOptions(app, os.Stdin, os.Stdout, options)
}
