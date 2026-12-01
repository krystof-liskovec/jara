package jara

import "fmt"

type earlyClientAction struct {
	action, remoteName, port string
	remote                   Remote
	target, bind             *string
	forwards, reverses       portSpecs
	forwardTarget            *string
	reverseTarget            *string
	localBind                *string
	remoteBind               *string
	openSession              func(Request) error
}

// run performs actions that need a remote but no workspace. It reports
// whether action was one of them, so the caller stops instead of going on to
// open the folder's workspace.
func (action earlyClientAction) run() (bool, error) {
	switch action.action {
	case "doctor":
		return true, doctor(action.remoteName, action.remote)
	case "forward", "reverse":
		return true, forward(action.remote, action.action, action.port, *action.target, *action.bind)
	case "tunnel":
		forwards, err := parsePortSpecs(action.forwards)
		if err != nil {
			return true, fmt.Errorf("--forward: %w", err)
		}
		reverses, err := parsePortSpecs(action.reverses)
		if err != nil {
			return true, fmt.Errorf("--reverse: %w", err)
		}
		return true, openTunnel(action.remote, forwards, reverses, *action.forwardTarget, *action.reverseTarget, *action.localBind, *action.remoteBind)
	case "sessions":
		return true, action.openSession(Request{})
	}
	return false, nil
}
