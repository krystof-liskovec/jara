package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"time"

	"krystof.liskovec/jara/internal/access"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/tui"
	"krystof.liskovec/jara/internal/wire"
)

// LauncherBackend is where a launcher reads and acts: the control plane's
// own socket on its host, or a client's link to it.
type LauncherBackend struct {
	Host string // the title's place: "control plane", or the client's name
	// Self is the machine running the launcher; "" on the control plane's
	// host. Its folders are listed even when it does not serve.
	Self  string
	Admin func(AdminRequest) (AdminAnswer, error)
	// Window opens a window on workspace, starting it on on (a machine's
	// name, or "" for the control plane's choice) when open.
	Window func(workspace, on string, open bool) (net.Conn, error)
	// Select is the workspace to show first, by name.
	Select string
	// RunWindow runs a window; nil runs RunWindow.
	RunWindow func(conn net.Conn, reconnect func() (net.Conn, error), conversation string, newConversation bool) error
	// Shell runs a login shell on the machine named machine until it ends.
	Shell func(machine string) error
}

// HostBackend is the launcher on the control plane's host.
func HostBackend(home string) LauncherBackend {
	return LauncherBackend{
		Host:  "control plane",
		Admin: func(r AdminRequest) (AdminAnswer, error) { return Admin(home, r) },
		Window: func(workspace, on string, open bool) (net.Conn, error) {
			if open {
				return WindowOn(home, workspace, on)
			}
			return Window(home, workspace, false)
		},
		Shell: func(machine string) error {
			conn, err := DialAccess(home, access.Header(machine))
			if err != nil {
				return err
			}
			defer conn.Close()
			return access.Terminal(conn)
		},
	}
}

// LauncherCommands are the owner commands a launcher uses; a client's link
// serves only these.
var LauncherCommands = map[string]bool{
	"workspaces": true, "conversations": true, "machines": true, "folders": true,
	"stop": true, "workspace-delete": true, "folder-add": true, "workspace-branch": true, "search": true,
	"workspace-add": true, "siblings": true, "sibling-changes": true,
}

// loadLauncher reads what the launcher shows.
func loadLauncher(b LauncherBackend) (launcherData, error) {
	d := launcherData{Conversations: map[string][]cpstore.Conversation{}, Self: b.Self}
	a, err := b.Admin(AdminRequest{Command: "workspaces"})
	if err != nil {
		return d, err
	}
	d.Workspaces = groupSiblings(a.Workspaces)
	for _, ws := range d.Workspaces {
		c, err := b.Admin(AdminRequest{Command: "conversations", Target: ws.ID})
		if err != nil {
			return d, err
		}
		d.Conversations[ws.ID] = c.Conversations
	}
	// An older control plane has no siblings to tell.
	if g, err := b.Admin(AdminRequest{Command: "siblings"}); err == nil {
		d.Siblings = g.Siblings
	}
	m, err := b.Admin(AdminRequest{Command: "machines"})
	d.Machines = m.Machines
	d.Folders = map[string][]wire.FolderInfo{}
	for _, machine := range d.Machines {
		if machine.Serves || (b.Self != "" && machine.Name == b.Self) {
			if f, err := b.Admin(AdminRequest{Command: "folders", Target: machine.Name}); err == nil {
				d.Folders[machine.Name] = f.Folders
			}
		}
	}
	return d, err
}

func launch(home string) error { return Launch(HostBackend(home)) }

// windowBackend is how windows in this process reach the control plane.
var windowBackend atomic.Pointer[LauncherBackend]

// SetWindowBackend lets this process's windows act on other workspaces
// through b, as /compare does.
func SetWindowBackend(b LauncherBackend) { windowBackend.Store(&b) }

// WindowBackend is the backend SetWindowBackend set, or nil.
func WindowBackend() *LauncherBackend { return windowBackend.Load() }

// Launch runs the launcher on b until its user leaves it.
func Launch(b LauncherBackend) error {
	SetWindowBackend(b)
	notice := ""
	side, row, focus := 0, 0, false
	selectFirst := b.Select
	for {
		var data launcherData
		err := working("Loading workspaces and machines", func() (err error) {
			data, err = loadLauncher(b)
			return err
		})
		if errors.Is(err, tui.ErrLeft) || errors.Is(err, tui.ErrQuit) {
			return nil
		}
		if err != nil {
			return err
		}
		l, actions := buildLauncher(data, time.Now())
		l.Host = b.Host
		if selectFirst != "" {
			for i, p := range l.Projects {
				if p.Section == "" && p.Title == selectFirst {
					side = i
				}
			}
			selectFirst = ""
		}
		l.Side, l.Row, l.FocusRows, l.Notice, l.SearchAll = side, row, focus, notice, true
		notice = ""
		choice, err := tui.Launch(l, tui.Options{})
		if errors.Is(err, io.EOF) || errors.Is(err, tui.ErrQuit) {
			return nil
		}
		if err != nil {
			return err
		}
		side, row, focus = choice.Side, max(0, choice.Row), choice.Kind == tui.ChoseRow
		if choice.Kind == tui.ChoseSearch {
			found, err := searchConversations(b, data, l, actions, choice.Query)
			if errors.Is(err, tui.ErrQuit) {
				return nil // Ctrl-C in the results leaves, as in the launcher
			}
			if QuitError != nil && errors.Is(err, QuitError) {
				return err
			}
			notice = found.notice
			if err != nil {
				notice = err.Error()
			}
			if found.selected {
				side, row, focus = found.side, found.row, found.focus
			}
			continue
		}
		if choice.Kind == tui.ChoseMore && choice.More == moreNewFromURL {
			if notice, err = newWorkspaceFromURL(b, data); err != nil {
				if errors.Is(err, tui.ErrQuit) {
					return nil
				}
				if QuitError != nil && errors.Is(err, QuitError) {
					return err
				}
				notice = err.Error()
			}
			continue
		}
		if choice.Kind != tui.ChoseRow {
			continue // Refresh, the only other entry
		}
		acts := actions[choice.Project][choice.Row]
		if choice.Option >= len(acts) {
			continue
		}
		if notice, err = acts[choice.Option].Do(b); err != nil {
			if errors.Is(err, tui.ErrQuit) {
				return nil
			}
			if QuitError != nil && errors.Is(err, QuitError) {
				return err
			}
			notice = err.Error()
		}
	}
}

// Do does the action, returning a notice for the launcher.
func (a LauncherAction) Do(b LauncherBackend) (string, error) {
	notice, err := a.do(b)
	if errors.Is(err, tui.ErrLeft) {
		return "That goes on without this screen; Refresh shows how it went.", nil
	}
	return notice, err
}

func (a LauncherAction) do(b LauncherBackend) (string, error) {
	switch a.Kind {
	case "stop":
		if _, err := b.ask("Stopping "+a.Workspace, AdminRequest{Command: "stop", Target: a.Workspace}); err != nil {
			return "", err
		}
		return "Stopped " + a.Workspace + ".", nil
	case "delete":
		if _, err := b.ask("Deleting "+a.Workspace, AdminRequest{Command: "workspace-delete", Target: a.Workspace}); err != nil {
			return "", err
		}
		return "Deleted " + a.Workspace + " with its conversations and checkpoints.", nil
	case "shell":
		if b.Shell == nil {
			return "", errors.New("this launcher cannot open a shell")
		}
		if err := b.Shell(a.On); err != nil {
			return "", fmt.Errorf("the shell on %s: %w", a.On, err)
		}
		return "Left the shell on " + a.On + ".", nil
	case "move":
		if _, err := b.ask("Stopping "+a.Workspace+" to move it", AdminRequest{Command: "stop", Target: a.Workspace}); err != nil {
			return "", err
		}
	case "folder":
		added, err := b.ask("Adding "+a.Path, AdminRequest{Command: "folder-add", Target: a.On, Path: a.Path})
		if err != nil {
			return "", err
		}
		a.Workspace, a.Kind, a.On = added.Workspaces[0].Name, "new", ""
	case "worktree":
		branched, err := b.ask("Making a worktree of "+a.Workspace, AdminRequest{Command: "workspace-branch", Target: a.Workspace})
		if err != nil {
			return "", err
		}
		a.Workspace, a.Kind = branched.Workspaces[0].Name, "new"
	}
	LauncherBehind(true)
	defer LauncherBehind(false)
	run := b.RunWindow
	if run == nil {
		run = RunWindow
	}
	if run == nil {
		return "", errors.New("this build of Jara has no chat interface")
	}
	conn, err := b.open(a.Workspace, a.On)
	if err != nil {
		return "", err
	}
	reconnect := func() (net.Conn, error) { return b.Window(a.Workspace, a.On, false) }
	return "", run(conn, reconnect, a.Conversation, a.Kind == "new")
}

// serveClientAdmin runs a launcher's owner command for a client: the
// owner's own machine, so it may do what the launcher on the control
// plane's host does, and no more.
func (s *Server) serveClientAdmin(ctx context.Context, l *link, in *wire.Incoming, raw json.RawMessage) {
	var r AdminRequest
	if err := json.Unmarshal(raw, &r); err != nil || !(LauncherCommands[r.Command] || clientSetsClaudeToken(r)) {
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "a client's launcher cannot run %q", r.Command))
		return
	}
	if in.Accept() != nil {
		in.Close()
		return
	}
	defer in.Close()
	answer := AdminAnswer{}
	if err := s.admin(ctx, r, &answer); err != nil {
		answer.Error = err.Error()
	} else if clientSetsClaudeToken(r) {
		s.log.Printf("%s: set the Claude Code token (jara auth claude)", l.machine.Name)
	} else if r.Command == "stop" || r.Command == "workspace-delete" || r.Command == "folder-add" || r.Command == "workspace-branch" || r.Command == "workspace-add" {
		s.log.Printf("%s: %s %s", l.machine.Name, r.Command, r.Target)
	}
	_ = wire.WriteJSONLine(in, answer)
}
