package jara

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"krystof.liskovec/jara/internal/tui"
)

// The launcher is the home screen of `jara connect` on a terminal: projects
// beside their conversations, where each one runs, and a choice of machine
// for new conversations. Without a terminal, browseProjects' menus remain.

// projectRunner says where a workspace's agent runs now.
type projectRunner struct {
	device string // the device holding the workspace, if any
	online bool   // that device's link is up
	host   bool   // this host's own session runs it
	busy   bool   // a turn is running
	thread string // the conversation it has open
}

func readProjectRunner(id string) projectRunner {
	var r projectRunner
	if id == "" {
		return r
	}
	if paths, err := runnerPathSet(id); err == nil {
		if lease, exists, _ := loadRunnerLease(paths, id); exists && lease.Owner != "" {
			r.device, r.online, r.busy, r.thread = lease.Owner, lease.online(), lease.Busy, lease.Conversation
			return r
		}
	}
	if state, running := readChatDaemonState(id); running {
		r.host, r.busy, r.thread = true, state.ActiveTurn, state.Conversation
	}
	return r
}

// badge, tone and status describe r in the sidebar and the project header.
func (r projectRunner) describe() (badge string, tone tui.Tone, status string) {
	activity := "idle"
	if r.busy {
		activity = "working"
	}
	switch {
	case r.device != "" && r.online:
		tone = tui.ToneLocal
		if r.busy {
			tone = tui.ToneBusy
		}
		return r.device, tone, "● runs on " + r.device + " · " + activity
	case r.device != "":
		return r.device + " ⏾", tui.ToneMuted, "○ " + r.device + " is offline · opening a conversation continues it here"
	case r.host:
		tone = tui.ToneRemote
		if r.busy {
			tone = tui.ToneBusy
		}
		return "host", tone, "◐ runs on this host · " + activity
	}
	return "", tui.ToneMuted, ""
}

// projectPlace is a machine a new conversation can run on.
type projectPlace struct {
	place  string // runnerHub, or a device name
	folder string // the device's folder of the workspace
}

// launcherHostName is this host's name as the client named it (jara setup,
// jara remote add), or its system host name.
func launcherHostName() string {
	if name := loadHostName().Name; name != "" {
		return name
	}
	host, _ := os.Hostname()
	return host
}

// projectPlaces lists where a new conversation in p may run: the device
// running it first, then this host, then other linked devices that have the
// folder. Each is named by its machine, with its role beside it.
func projectPlaces(p conversationProject, r projectRunner, devices []deviceInfo) ([]projectPlace, []tui.Item) {
	host := launcherHostName()
	if host == "" {
		host = "This host"
	}
	hostItem := tui.Item{Icon: "◐", Title: host, Badge: "this host", Detail: "Starts here, on the host you are connected to", Tone: tui.ToneRemote}
	if r.device != "" && r.online {
		hostItem.Detail = r.device + " hands it over first, after its turn"
	}
	if p.Workspace.ID == "" {
		return []projectPlace{{place: runnerHub}}, []tui.Item{hostItem}
	}
	var places []projectPlace
	var items []tui.Item
	add := func(device, folder, badge, detail string) {
		places = append(places, projectPlace{place: device, folder: folder})
		items = append(items, tui.Item{Icon: "●", Title: device, Badge: badge, Detail: detail, Tone: tui.ToneLocal})
	}
	if r.device != "" && r.online {
		add(r.device, "", "runs it now", "Starts there; you follow it from here")
	}
	places = append(places, projectPlace{place: runnerHub})
	items = append(items, hostItem)
	for _, device := range devices {
		if device.Name == r.device || device.Error != "" {
			continue
		}
		for _, folder := range device.Folders {
			if folder.Workspace == p.Workspace.ID {
				add(device.Name, folder.Folder, "device", "Takes the workspace over; starts in "+folder.Folder)
				break
			}
		}
	}
	return places, items
}

// placeNames lists items' titles as "a, b or c".
func placeNames(items []tui.Item) string {
	names := make([]string, len(items))
	for i, item := range items {
		names[i] = item.Title
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// projectLauncherEntry pairs a launcher entry (a project or a device) with
// the menu items its rows open, and for rows that ask a question, what each
// answer opens.
type projectLauncherEntry struct {
	rows    []menuItem
	answers [][]menuItem
}

func buildProjectLauncher(data projectBrowserData) (tui.Launcher, []projectLauncherEntry) {
	devices := hubDevices()
	launcher := tui.Launcher{Host: launcherHostName()}
	var entries []projectLauncherEntry
	for _, p := range data.Projects {
		p.Threads = mergeDeviceConversations(p)
		runner := readProjectRunner(p.Workspace.ID)
		badge, tone, status := runner.describe()
		places, placeItems := projectPlaces(p, runner, devices)
		rows := append(newConversationRows(p), projectConversationRows(p, runner)...)
		rows = append(rows, deleteProjectRow(p)...)
		project := tui.Project{Item: tui.Item{Icon: "◆", Title: projectName(p), Detail: projectDetail(p), Badge: badge, Tone: tone},
			Status: status, StatusTone: tone}
		answers := make([][]menuItem, len(rows))
		for i, row := range rows {
			item := menuTUIItems([]menuItem{row})[0]
			if row.Kind == "new" {
				item.Detail = "Default provider · on " + placeNames(placeItems)
				if len(places) > 1 {
					item.Ask = &tui.Question{Prompt: "Run the new conversation on…", Options: placeItems}
					for _, place := range places {
						answer := row
						answer.Place, answer.Group = place.place, place.folder
						answers[i] = append(answers[i], answer)
					}
				}
			}
			if row.Kind == deleteProjectKind {
				item.Ask, item.Tone, answers[i] = deleteProjectQuestion(p), tui.ToneWarn, deleteProjectAnswers(row)
			}
			if row.Kind == "conversation" && row.Action != "" && row.Action == runner.thread {
				item.Badge, item.Tone = badge, tone
			}
			project.Rows = append(project.Rows, item)
		}
		launcher.Projects = append(launcher.Projects, project)
		entries = append(entries, projectLauncherEntry{rows: rows, answers: answers})
	}
	deviceProjects, deviceEntries := launcherDevices(data.Projects, devices)
	launcher.Projects = append(launcher.Projects, deviceProjects...)
	return launcher, append(entries, deviceEntries...)
}

// mergeDeviceConversations adds the conversations devices checkpointed to
// this host that its own history lacks, such as ones started on a laptop.
func mergeDeviceConversations(p conversationProject) []Conversation {
	if p.Workspace.ID == "" {
		return p.Threads
	}
	known := map[string]bool{}
	for _, c := range p.Threads {
		known[c.ID] = true
	}
	threads := p.Threads
	for _, c := range checkpointedConversations(p.Workspace.ID, p.Workspace.Path) {
		if !known[c.ID] {
			threads = append(threads, c)
		}
	}
	sortConversations(threads)
	return threads
}

// projectConversationRows lists p's conversations, newest first, with the
// provider, age and whether one is working.
func projectConversationRows(p conversationProject, runner projectRunner) []menuItem {
	var rows []menuItem
	for _, c := range p.Threads {
		title := strings.TrimSpace(c.Name)
		if title == "" {
			title = strings.Join(strings.Fields(c.Preview), " ")
		}
		if title == "" {
			title = "Untitled conversation"
		}
		detail := c.Agent
		if c.Status.Type == "active" || runner.busy && runner.thread == c.ID {
			detail += " · working"
		}
		detail += " · " + conversationAge(c.Updated)
		rows = append(rows, menuItem{Title: title, Detail: strings.TrimPrefix(detail, " · "), Workspace: p.Workspace.ID, Path: c.CWD, Kind: "conversation", Action: c.ID, Agent: c.Agent})
	}
	return rows
}

// launcherAt is where the launcher's selection was, so coming back to it
// after a conversation lands on the same project and row.
var launcherAt struct {
	side, row int
	focusRows bool
}

// browseProjectLauncher runs the launcher until something is chosen.
func browseProjectLauncher(notice string) (menuItem, error) {
	at := &launcherAt
	for {
		data, err := loadProjectBrowser()
		if err != nil {
			return menuItem{}, err
		}
		launcher, entries := buildProjectLauncher(data)
		more := launcherMoreEntries()
		for _, entry := range more {
			launcher.More = append(launcher.More, menuTUIItems([]menuItem{entry})[0])
		}
		launcher.Side, launcher.Row, launcher.FocusRows, launcher.Notice = at.side, at.row, at.focusRows, notice
		notice = ""
		choice, err := tui.Launch(launcher, tui.Options{})
		if errors.Is(err, tui.ErrQuit) {
			return menuItem{}, ErrUIQuit
		}
		if err != nil {
			return menuItem{}, err
		}
		at.side, at.row, at.focusRows = choice.Side, max(0, choice.Row), choice.Kind == tui.ChoseRow
		var chosen menuItem
		switch choice.Kind {
		case tui.ChoseRefresh:
			continue
		case tui.ChoseMore:
			chosen, err = openLauncherMore(more[choice.More])
		case tui.ChoseRow:
			entry := entries[choice.Project]
			chosen = entry.rows[choice.Row]
			if answers := entry.answers[choice.Row]; choice.Option < len(answers) {
				chosen = answers[choice.Option]
			}
		}
		if chosen.Kind == deleteProjectKind {
			name := launcher.Projects[choice.Project].Title
			if notice, err = deleteHostProject(chosen.Workspace, name); err != nil {
				notice = err.Error()
			} else {
				at.row, at.focusRows = 0, false
			}
			continue
		}
		if errors.Is(err, io.EOF) || err == nil && chosen.Kind == "" {
			continue
		}
		if err != nil && !errors.Is(err, ErrUIQuit) {
			notice, err = err.Error(), nil
			continue
		}
		return chosen, err
	}
}

// launcherMoreEntries are the sidebar's entries below the projects.
// Devices are listed in the sidebar's own section (launcherDevices).
func launcherMoreEntries() []menuItem {
	var more []menuItem
	if hosts := otherNetworkHosts(); len(hosts) > 0 {
		more = append(more, menuItem{Title: "Other hosts", Detail: fmt.Sprintf("%d hosts", len(hosts)), Kind: "hosts"})
	}
	return append(more, blankProjectEntry, browseRepositoriesEntry, menuItem{Title: "Diagnostics", Detail: "Host health", Kind: "diagnostics"},
		menuItem{Title: "Refresh projects", Detail: "Reload conversations", Kind: "refresh"})
}

func openLauncherMore(entry menuItem) (menuItem, error) {
	switch entry.Kind {
	case "diagnostics":
		return menuItem{}, showHostDiagnostics()
	case blankProjectEntry.Kind:
		return newBlankProjectFromBrowser()
	case browseRepositoriesEntry.Kind:
		return browseHostRepositories()
	case "hosts":
		return browseNetworkHosts()
	}
	return menuItem{}, nil
}
