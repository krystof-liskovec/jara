package jara

import (
	"errors"
	"sync/atomic"
)

// ErrUIQuit exits every menu level. io.EOF means return to the parent menu.
var ErrUIQuit = errors.New("close interface")

// terminalGone is set when a conversation window ended because its terminal
// went away (the SSH connection dropped, a hangup), so nothing returns to
// the launcher on it.
var terminalGone atomic.Bool

// launcherBehind is set while a conversation window runs from the control
// plane's or a client's launcher (jara cp connect, jara), which shows again when the window
// ends: /menu and Left on an empty input then go back to it.
var launcherBehind atomic.Bool

// SetLauncherBehind is controlplane.LauncherBehind.
func SetLauncherBehind(on bool) { launcherBehind.Store(on) }

// wentBack is set when a window ended because its user asked for the
// launcher (/menu, or Left on an empty input).
var wentBack atomic.Bool

// WentBack reports whether the last window ended asking for the launcher,
// and forgets it.
func WentBack() bool { return wentBack.Swap(false) }
