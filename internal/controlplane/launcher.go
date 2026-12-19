package controlplane

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strings"
	"time"

	"golang.org/x/term"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/tui"
	"krystof.liskovec/jara/internal/wire"
)

// The launcher is what `jara cp connect` shows on a terminal, the screen a
// phone sees: the workspaces beside their conversations, where each runs,
// and the machines. Everything it does goes through the control plane.

// QuitError is what the chat interface returns when its user quits Jara;
// cmd/jara sets it.
var QuitError error

// launcherData is what the launcher shows.
type launcherData struct {
	Workspaces    []WorkspaceStatus
	Conversations map[string][]cpstore.Conversation // by workspace ID
	Machines      []MachineStatus
	Folders       map[string][]wire.FolderInfo // what each serving client offers, by name
}

// LauncherAction is what choosing a row (and answering its question) does.
type LauncherAction struct {
	Kind         string // open, new, worktree, folder, move, stop, delete, refresh
	Workspace    string // its name
	Conversation string
	On           string // the machine to start it on; "" lets the CP place it
	Path         string // folder: the serving client's folder to add
}

// a place a workspace can start on.
type place struct{ name, title, detail string }

// places are where ws can start: placement, linked workers, and its home
// client when linked.
func (d launcherData) places(ws WorkspaceStatus, except string) []place {
	out := []place{}
	if except == "" {
		out = append(out, place{"", "Where the control plane places it", "the worker with the fewest sessions"})
	}
	for _, m := range d.Machines {
		if !m.Linked || m.Name == except || m.RevokedAt != 0 {
			continue
		}
		switch {
		case m.Role == cpstore.RoleWorker:
			out = append(out, place{m.Name, m.Name, "worker"})
		case m.ID == ws.HomeClient:
			out = append(out, place{m.Name, m.Name, "in its own folder"})
		case m.Serves:
			out = append(out, place{m.Name, m.Name, "client, serves as a worker"})
		}
	}
	return out
}

// isWorker says whether the machine named name takes a worker's work: a
// worker, or a client that serves as one.
func (d launcherData) isWorker(name string) bool {
	for _, m := range d.Machines {
		if m.Name == name {
			return m.Role == cpstore.RoleWorker || m.Serves
		}
	}
	return false
}

func placeQuestion(prompt string, places []place) *tui.Question {
	q := &tui.Question{Prompt: prompt}
	for _, p := range places {
		q.Options = append(q.Options, tui.Item{Icon: "▸", Title: p.title, Detail: p.detail})
	}
	return q
}

// running reports where ws runs, if it does.
func running(ws WorkspaceStatus) (machine string, ok bool) {
	if ws.Lease == nil || !ws.Lease.Active() {
		return "", false
	}
	return ws.Machine, true
}

func age(unix int64, now time.Time) string {
	d := now.Sub(time.Unix(unix, 0))
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d d ago", int(d.Hours()/24))
}

// shortAge is age for the sidebar's narrow state line: "now", "2m", "3h",
// "4d".
func shortAge(unix int64, now time.Time) string {
	d := now.Sub(time.Unix(unix, 0))
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// brief is ws's state for the sidebar, short enough for a phone: where it
// runs, whether a turn is running, queued work, and its last activity.
func brief(ws WorkspaceStatus, conversations []cpstore.Conversation, now time.Time) string {
	machine, on := running(ws)
	parts := []string{"○ not running"}
	switch {
	case on && ws.Linked && ws.Session == "busy":
		parts = []string{"● " + machine, "working"}
	case on && ws.Linked:
		parts = []string{"● " + machine, "idle"}
	case on:
		parts = []string{"○ " + machine + " away"}
	}
	if ws.Pending > 0 {
		parts = append(parts, fmt.Sprintf("%d queued", ws.Pending))
	}
	var last int64
	for _, c := range conversations {
		last = max(last, c.UpdatedAt)
	}
	if last > 0 {
		parts = append(parts, shortAge(last, now))
	}
	return strings.Join(parts, " · ")
}

// buildLauncher lays the data out; actions[project][row] holds one action
// per answer of the row's question, or one for a row without a question.
func buildLauncher(d launcherData, now time.Time) (tui.Launcher, [][][]LauncherAction) {
	l := tui.Launcher{Host: "control plane"}
	var actions [][][]LauncherAction
	for _, ws := range d.Workspaces {
		p := tui.Project{Item: tui.Item{Icon: "◆", Title: ws.Name, Detail: ws.Origin}, Empty: "No conversations yet"}
		var rows [][]LauncherAction
		add := func(item tui.Item, acts ...LauncherAction) {
			p.Rows = append(p.Rows, item)
			rows = append(rows, acts)
		}
		machine, on := running(ws)
		activity := "idle"
		if ws.Session == "busy" {
			activity = "working"
		}
		var open func(conversation string, isNew bool) []LauncherAction
		switch {
		case on && ws.Linked:
			p.Badge, p.Tone, p.StatusTone = machine, tui.ToneLocal, tui.ToneLocal
			if ws.Session == "busy" {
				p.Tone, p.StatusTone = tui.ToneBusy, tui.ToneBusy
			}
			p.Status = "● runs on " + machine + " · " + activity
		case on:
			p.Badge, p.Tone, p.StatusTone = machine+" ⏾", tui.ToneMuted, tui.ToneWarn
			p.Status = "○ " + machine + " is away · the control plane moves its work when needed"
		default:
			p.Status = "not running"
		}
		p.Brief = brief(ws, d.Conversations[ws.ID], now)
		places := d.places(ws, "")
		open = func(conversation string, isNew bool) []LauncherAction {
			kind := "open"
			if isNew {
				kind = "new"
			}
			if on {
				return []LauncherAction{{Kind: kind, Workspace: ws.Name, Conversation: conversation}}
			}
			var acts []LauncherAction
			for _, pl := range places {
				acts = append(acts, LauncherAction{Kind: kind, Workspace: ws.Name, Conversation: conversation, On: pl.name})
			}
			return acts
		}
		ask := func(prompt string) *tui.Question {
			if on || len(places) < 2 {
				return nil
			}
			return placeQuestion(prompt, places)
		}
		newDetail := "on " + machine
		if !on {
			newDetail = "starts it"
		}
		add(tui.Item{Icon: "+", Title: "New conversation", Detail: newDetail, Tone: tui.ToneAccent, Ask: ask("Start it on…")}, open("", true)...)
		if ws.Lease != nil && ws.Lease.CheckpointSeq > 0 {
			// A worktree runs on workers: the home client has one folder.
			var workers []place
			for _, pl := range places {
				if pl.name == "" || d.isWorker(pl.name) {
					workers = append(workers, pl)
				}
			}
			var acts []LauncherAction
			for _, pl := range workers {
				acts = append(acts, LauncherAction{Kind: "worktree", Workspace: ws.Name, On: pl.name})
			}
			var question *tui.Question
			if len(workers) > 1 {
				question = placeQuestion("Start the worktree on…", workers)
			}
			if len(acts) > 0 {
				add(tui.Item{Icon: "⑂", Title: "New conversation in a new worktree", Detail: "a workspace of its own, on a new branch",
					Ask: question}, acts...)
			}
		}
		conversations := append([]cpstore.Conversation(nil), d.Conversations[ws.ID]...)
		sort.SliceStable(conversations, func(i, j int) bool { return conversations[i].UpdatedAt > conversations[j].UpdatedAt })
		for _, c := range conversations {
			title := strings.Join(strings.Fields(c.Title), " ")
			if title == "" {
				title = "Untitled conversation"
			}
			detail := age(c.UpdatedAt, now)
			if c.ForkedFrom != "" {
				detail = "offline fork · " + detail
			}
			add(tui.Item{Icon: "·", Title: title, Detail: detail, Ask: ask("Start it on…")}, open(c.ID, false)...)
		}
		if on {
			if targets := d.places(ws, machine); len(targets) > 0 {
				var acts []LauncherAction
				for _, t := range targets {
					acts = append(acts, LauncherAction{Kind: "move", Workspace: ws.Name, On: t.name})
				}
				add(tui.Item{Icon: "→", Title: "Move to another machine", Detail: "stops it here, continues there",
					Ask: placeQuestion("Move it to…", targets)}, acts...)
			}
			warn := "Its session ends; queued work waits for the next start."
			if ws.Session == "busy" {
				warn = "A turn is running and stops now."
			}
			add(tui.Item{Icon: "■", Title: "Stop the session", Detail: warn, Tone: tui.ToneWarn,
				Ask: &tui.Question{Prompt: "Stop " + ws.Name + "? " + warn, Options: []tui.Item{{Icon: "■", Title: "Stop it"}}}},
				LauncherAction{Kind: "stop", Workspace: ws.Name})
		} else {
			add(tui.Item{Icon: "×", Title: "Delete workspace", Detail: "with its conversations and checkpoints", Tone: tui.ToneWarn,
				Ask: &tui.Question{Prompt: "Delete " + ws.Name + " with its conversations and checkpoints? They cannot be recovered.",
					Options: []tui.Item{{Icon: "×", Title: "Delete it"}}}},
				LauncherAction{Kind: "delete", Workspace: ws.Name})
		}
		l.Projects = append(l.Projects, p)
		actions = append(actions, rows)
	}
	for _, m := range d.Machines {
		if m.RevokedAt != 0 {
			continue
		}
		state, tone := "offline", tui.ToneMuted
		if m.Linked {
			state, tone = "online", tui.ToneLocal
		}
		status := m.Role + " · " + state
		runs := 0
		for _, ws := range d.Workspaces {
			if machine, on := running(ws); on && machine == m.Name {
				runs++
			}
		}
		mark := "○ "
		if m.Linked {
			mark = "● "
		}
		short := mark + state + " · " + m.Role
		if runs > 0 {
			short += fmt.Sprintf(" · runs %d", runs)
		}
		if m.JaraVersion != "" {
			status += " · Jara " + m.JaraVersion
		}
		if m.Serves {
			status += " · serves as a worker"
		}
		p := tui.Project{Item: tui.Item{Icon: "▣", Title: m.Name, Detail: m.Role, Badge: state, Tone: tone}, Section: "MACHINES",
			Status: status, StatusTone: tone, Brief: short, Empty: "Nothing runs here"}
		var rows [][]LauncherAction
		if offered := d.newFolders(m.Name); len(offered) > 0 {
			q := &tui.Question{Prompt: "A new workspace from which folder on " + m.Name + "?"}
			var acts []LauncherAction
			for _, f := range offered {
				q.Options = append(q.Options, tui.Item{Icon: "▸", Title: f.Path})
				acts = append(acts, LauncherAction{Kind: "folder", On: m.Name, Path: f.Path})
			}
			p.Rows = append(p.Rows, tui.Item{Icon: "+", Title: "New workspace from a folder here", Detail: "one of its Git checkouts",
				Tone: tui.ToneAccent, Ask: q})
			rows = append(rows, acts)
		}
		for _, ws := range d.Workspaces {
			if machine, on := running(ws); on && machine == m.Name {
				p.Rows = append(p.Rows, tui.Item{Icon: "◆", Title: ws.Name, Detail: ws.Session})
				rows = append(rows, []LauncherAction{{Kind: "open", Workspace: ws.Name}})
			}
		}
		l.Projects = append(l.Projects, p)
		actions = append(actions, rows)
	}
	l.More = []tui.Item{{Icon: "↻", Title: "Refresh", Detail: "reload workspaces and machines"}}
	return l, actions
}

// loadLauncher reads what the launcher shows from the control plane.
func loadLauncher(home string) (launcherData, error) {
	d := launcherData{Conversations: map[string][]cpstore.Conversation{}}
	a, err := Admin(home, AdminRequest{Command: "workspaces"})
	if err != nil {
		return d, err
	}
	d.Workspaces = a.Workspaces
	for _, ws := range d.Workspaces {
		c, err := Admin(home, AdminRequest{Command: "conversations", Target: ws.ID})
		if err != nil {
			return d, err
		}
		d.Conversations[ws.ID] = c.Conversations
	}
	m, err := Admin(home, AdminRequest{Command: "machines"})
	d.Machines = m.Machines
	d.Folders = map[string][]wire.FolderInfo{}
	for _, machine := range d.Machines {
		if machine.Serves {
			if f, err := Admin(home, AdminRequest{Command: "folders", Target: machine.Name}); err == nil {
				d.Folders[machine.Name] = f.Folders
			}
		}
	}
	return d, err
}

// newFolders are the folders the serving client named name offers that are
// not workspaces yet.
func (d launcherData) newFolders(name string) []wire.FolderInfo {
	var out []wire.FolderInfo
	for _, f := range d.Folders[name] {
		if f.Workspace == "" {
			out = append(out, f)
		}
	}
	return out
}

// launch runs the launcher until its user leaves it.
func launch(home string) error {
	notice := ""
	side, row, focus := 0, 0, false
	for {
		data, err := loadLauncher(home)
		if err != nil {
			return err
		}
		l, actions := buildLauncher(data, time.Now())
		l.Side, l.Row, l.FocusRows, l.Notice = side, row, focus, notice
		notice = ""
		choice, err := tui.Launch(l, tui.Options{})
		if errors.Is(err, io.EOF) || errors.Is(err, tui.ErrQuit) {
			return nil
		}
		if err != nil {
			return err
		}
		side, row, focus = choice.Side, max(0, choice.Row), choice.Kind == tui.ChoseRow
		if choice.Kind != tui.ChoseRow {
			continue // Refresh, the only other entry
		}
		acts := actions[choice.Project][choice.Row]
		if choice.Option >= len(acts) {
			continue
		}
		if notice, err = acts[choice.Option].Do(home); err != nil {
			if QuitError != nil && errors.Is(err, QuitError) {
				return err
			}
			notice = err.Error()
		}
	}
}

// Do does the action, returning a notice for the launcher.
func (a LauncherAction) Do(home string) (string, error) {
	switch a.Kind {
	case "stop":
		if _, err := Admin(home, AdminRequest{Command: "stop", Target: a.Workspace}); err != nil {
			return "", err
		}
		return "Stopped " + a.Workspace + ".", nil
	case "delete":
		if _, err := Admin(home, AdminRequest{Command: "workspace-delete", Target: a.Workspace}); err != nil {
			return "", err
		}
		return "Deleted " + a.Workspace + " with its conversations and checkpoints.", nil
	case "move":
		if _, err := Admin(home, AdminRequest{Command: "stop", Target: a.Workspace}); err != nil {
			return "", err
		}
	case "folder":
		added, err := Admin(home, AdminRequest{Command: "folder-add", Target: a.On, Path: a.Path})
		if err != nil {
			return "", err
		}
		a.Workspace, a.Kind, a.On = added.Workspaces[0].Name, "new", ""
	case "worktree":
		branched, err := Admin(home, AdminRequest{Command: "workspace-branch", Target: a.Workspace})
		if err != nil {
			return "", err
		}
		a.Workspace, a.Kind = branched.Workspaces[0].Name, "new"
	}
	LauncherBehind(true)
	defer LauncherBehind(false)
	err := runWindow(func(open bool) (net.Conn, error) {
		if open {
			return WindowOn(home, a.Workspace, a.On)
		}
		return Window(home, a.Workspace, false)
	}, a.Conversation, a.Kind == "new")
	return "", err
}

// interactive reports whether the launcher can run here.
func interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}
