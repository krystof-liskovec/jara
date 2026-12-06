package jara

import (
	"errors"
	"os/exec"
	"sync/atomic"
)

// ErrUIQuit exits every menu level. io.EOF means return to the parent menu.
var ErrUIQuit = errors.New("close interface")

// terminalGone is set when a conversation window ended because its terminal
// went away (the SSH connection dropped, a hangup), so nothing returns to
// the launcher on it.
var terminalGone atomic.Bool

// launcherBehind is set while a conversation window runs from jara
// connect's launcher, which shows again when the window ends: /menu and
// Left on an empty input then go back to it.
var launcherBehind atomic.Bool

func remoteMenuResult(err error) error {
	var exited *exec.ExitError
	if errors.As(err, &exited) && exited.ExitCode() == 130 {
		return ErrUIQuit
	}
	return err
}
