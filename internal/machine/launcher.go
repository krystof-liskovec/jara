package machine

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"golang.org/x/term"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// LauncherCommand is `jara` on a client: the launcher the control plane's
// host shows, through this client's link, with the current folder's
// workspace first. Without a terminal, or with the link down, it opens the
// current folder as `jara open` does.
func LauncherCommand() error {
	dir := Dir()
	c, err := Load(dir)
	if err != nil {
		return err
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return OpenFolderCommand(nil)
	}
	if done, err := prepareWindow(dir); done || err != nil {
		return err
	}
	tellNotices(dir, os.Stderr)
	b := clientBackend(dir, c.Name)
	if cwd, err := os.Getwd(); err == nil {
		b.Select = workspaceAt(dir, cwd)
	}
	if _, err := b.Admin(controlplane.AdminRequest{Command: "machines"}); err != nil {
		fmt.Fprintf(os.Stderr, "The launcher needs the control plane (%v); opening this folder instead.\n", err)
		return OpenFolderCommand(nil)
	}
	return controlplane.Launch(b)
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
