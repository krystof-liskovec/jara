package jara

import (
	"errors"
	"fmt"
	"os"
	"regexp"
)

// ErrNotHere means a command is not one this package runs; cmd/jara then
// says how to join a control plane.
var ErrNotHere = errors.New("not a session command")

// Run runs the commands machines start this binary with: a workspace's
// session daemon, the agent router it runs, Jara's MCP server and the
// delegated runs it starts, and the client's daemon service.
func Run(args []string) error {
	if len(args) == 0 {
		return ErrNotHere
	}
	switch args[0] {
	case "_chat-daemon":
		var q Request
		if len(args) != 2 || decode(args[1], &q) != nil {
			return fmt.Errorf("invalid session daemon invocation")
		}
		return runChatDaemon(q)
	case "_agent-server":
		return agentServerMain(args[1:])
	case "_mcp":
		return serveMCP(os.Stdin, os.Stdout)
	case "_delegate-run":
		if len(args) != 3 {
			return fmt.Errorf("use jara _delegate-run TASK RUN")
		}
		return runDelegatedTask(args[1], args[2])
	case "daemon":
		return daemonCommand(args[1:])
	}
	return ErrNotHere
}

// nameRE is what a workspace ID may look like.
var nameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
