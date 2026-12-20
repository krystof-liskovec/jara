package machine

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"golang.org/x/term"

	"krystof.liskovec/jara/internal/access"
	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// Hooks cmd/jara fills in from the chat interface.
var (
	// LauncherBehind tells windows that Left and /menu go to the launcher.
	LauncherBehind func(on bool)
	// WentBack reports whether the last window ended asking for it.
	WentBack func() bool
)

// LauncherCommand is `jara` on a client. In a project's folder it starts a
// new conversation there, as `jara new` does, and Left or /menu in it goes
// on to the launcher; elsewhere it opens the launcher: the one the control
// plane's host shows, through this client's link, with the current
// folder's workspace first. Without a terminal it is `jara new`.
func LauncherCommand() error {
	dir := Dir()
	c, err := Load(dir)
	if err != nil {
		return err
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return OpenFolderCommand([]string{"new"})
	}
	cwd, _ := os.Getwd()
	if inProject(dir, cwd) {
		setLauncherBehind(true)
		err := OpenFolderCommand([]string{"new"})
		setLauncherBehind(false)
		if err != nil || WentBack == nil || !WentBack() {
			return err
		}
	} else {
		if done, err := prepareWindow(dir); done || err != nil {
			return err
		}
		tellNotices(dir, os.Stderr)
	}
	b := clientBackend(dir, c.Name)
	b.Select = workspaceAt(dir, cwd)
	if _, err := b.Admin(controlplane.AdminRequest{Command: "machines"}); err != nil {
		return fmt.Errorf("the launcher needs the control plane: %w", err)
	}
	return controlplane.Launch(b)
}

func setLauncherBehind(on bool) {
	if LauncherBehind != nil {
		LauncherBehind(on)
	}
}

// inProject says whether path is in a workspace this client added, or in
// a Git checkout other than the home folder.
func inProject(dir, path string) bool {
	if path == "" {
		return false
	}
	if workspaceAt(dir, path) != "" {
		return true
	}
	top, err := checkpoint.Git(path, "rev-parse", "--show-toplevel")
	home, _ := os.UserHomeDir()
	return err == nil && top != "" && top != home && top != "/"
}

// clientBackend is the launcher on a client named self.
func clientBackend(dir, self string) controlplane.LauncherBackend {
	return controlplane.LauncherBackend{
		Host: self, Self: self,
		Admin: func(r controlplane.AdminRequest) (controlplane.AdminAnswer, error) { return clientAdmin(dir, self, r) },
		Window: func(workspace, on string, open bool) (net.Conn, error) {
			if !open {
				return Window(dir, workspace, false)
			}
			if on == self {
				on = "here"
			}
			return OpenWindow(dir, workspace, on)
		},
		RunWindow: RunWindow,
		Shell: func(machine string) error {
			conn, err := dialAccess(dir, access.Header(machine))
			if err != nil {
				return err
			}
			defer conn.Close()
			return access.Terminal(conn)
		},
	}
}

// shareBackend lets a window opened without the launcher reach the control
// plane as the launcher's do, for /compare.
func shareBackend(dir string) {
	if c, err := Load(dir); err == nil {
		controlplane.SetWindowBackend(clientBackend(dir, c.Name))
	}
}

// clientAdmin runs a launcher's command through the link; this client's
// own folders it lists and adds itself, serving or not.
func clientAdmin(dir, self string, r controlplane.AdminRequest) (controlplane.AdminAnswer, error) {
	var a controlplane.AdminAnswer
	if r.Target == self && r.Command == "folders" {
		a.Folders = offeredFolders(dir)
		return a, nil
	}
	if r.Target == self && r.Command == "folder-add" {
		added, err := Add(dir, AddOptions{Path: r.Path})
		if err != nil {
			return a, err
		}
		a.Workspaces = []controlplane.WorkspaceStatus{{Workspace: cpstore.Workspace{ID: added.Workspace, Name: added.Name}}}
		return a, nil
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return a, err
	}
	if err = uiCall(dir, localRequest{Action: wire.UIAdmin, Admin: raw}, &a); err == nil && a.Error != "" {
		err = errors.New(a.Error)
	}
	return a, err
}

// workspaceAt is the workspace this client added for the folder at path, or
// one containing it; "" when there is none.
func workspaceAt(dir, path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	best := Added{}
	for _, a := range folders(dir) {
		if within(path, a.Path) && len(a.Path) > len(best.Path) {
			best = a
		}
	}
	return best.Name
}
