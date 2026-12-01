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

// projectPlaces lists where a new conversation in p may run: the device
// running it first, then this host, then other linked devices that have the
// folder. The Jara interface is needed to run on a device.
func projectPlaces(p conversationProject, r projectRunner, devices []deviceInfo, jaraUI bool) ([]projectPlace, []tui.Item) {
	host, _ := os.Hostname()
	hostItem := tui.Item{Icon: "◐", Title: "This host" + hostSuffix(host), Detail: "Runs here; it moves back to a device that took it over", Tone: tui.ToneRemote}
	if r.device != "" && r.online {
		hostItem.Detail = r.device + " hands the workspace over first, after any running turn"
	}
	if !jaraUI || p.Workspace.ID == "" {
		return []projectPlace{{place: runnerHub}}, []tui.Item{hostItem}
	}
	var places []projectPlace
	var items []tui.Item
	add := func(device, folder, detail string) {
		places = append(places, projectPlace{place: device, folder: folder})
		items = append(items, tui.Item{Icon: "●", Title: device, Detail: detail, Tone: tui.ToneLocal})
	}
	if r.device != "" && r.online {
		add(r.device, "", "Runs there, where the workspace is now; you follow it from here")
	}
	places = append(places, projectPlace{place: runnerHub})
	items = append(items, hostItem)
	for _, device := range devices {
		if device.Name == r.device || device.Error != "" {
			continue
		}
		for _, folder := range device.Folders {
			if folder.Workspace == p.Workspace.ID {
				add(device.Name, folder.Folder, "Runs in "+folder.Folder+" there; you follow it from here")
				break
			}
		}
	}
	return places, items
}

func hostSuffix(host string) string {
	if host == "" {
		return ""
	}
	return " (" + host + ")"
}

// projectLauncherEntry pairs a launcher project with the menu items its rows
// open and the machines its new conversations may run on.
type projectLauncherEntry struct {
	project conversationProject
	rows    []menuItem
	places  []projectPlace
}

func buildProjectLauncher(data projectBrowserData, jaraUI bool) (tui.Launcher, []projectLauncherEntry) {
	host, _ := os.Hostname()
	var devices []deviceInfo
	if jaraUI {
		devices = hubDevices()
	}
	launcher := tui.Launcher{Host: host}
	var entries []projectLauncherEntry
	for _, p := range data.Projects {
		p.Threads = mergeDeviceConversations(p)
		runner := readProjectRunner(p.Workspace.ID)
		badge, tone, status := runner.describe()
		places, placeItems := projectPlaces(p, runner, devices, jaraUI)
		rows := append(newConversationRows(p), projectConversationRows(p, data.Terminals, runner)...)
		if len(p.Terminals) > 0 {
			rows = append(rows, menuItem{Title: "Project terminals", Detail: fmt.Sprintf("%d terminals", len(p.Terminals)), Kind: "terminals"})
		}
		if p.HistoryError != nil {
			rows = append(rows, menuItem{Title: "Open Codex history", Detail: "History unavailable: " + p.HistoryError.Error(), Kind: "history"})
		}
		project := tui.Project{Item: tui.Item{Icon: "◆", Title: projectName(p), Detail: projectDetail(p), Badge: badge, Tone: tone},
			Status: status, StatusTone: tone, Places: placeItems, NewRow: -1}
		for i, row := range rows {
			item := menuTUIItems([]menuItem{row})[0]
			if row.Kind == "new" {
				if project.NewRow < 0 {
					project.NewRow = i
				}
				item.AskPlace = true
				if len(places) > 1 {
					item.Detail = "Asks where to run it"
				} else if r := runner; r.device != "" && r.online {
					item.Detail = "Runs on " + r.device
				}
			}
			if row.Kind == "conversation" && row.Action != "" && row.Action == runner.thread {
				item.Badge, item.Tone = badge, tone
			}
			project.Rows = append(project.Rows, item)
		}
		launcher.Projects = append(launcher.Projects, project)
		entries = append(entries, projectLauncherEntry{project: p, rows: rows, places: places})
	}
	return launcher, entries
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
// agent, age, live terminals and whether one is working.
func projectConversationRows(p conversationProject, terminals []Session, runner projectRunner) []menuItem {
	var rows []menuItem
	for _, c := range p.Threads {
		title := strings.TrimSpace(c.Name)
		if title == "" {
			title = strings.Join(strings.Fields(c.Preview), " ")
		}
		if title == "" {
			title = "Untitled conversation"
		}
		live := 0
		for _, t := range terminals {
			if t.Conversation == c.ID && !t.Dead {
				live++
			}
		}
		detail := c.Agent
		if live > 0 {
			detail += fmt.Sprintf(" · %d live", live)
		}
		if c.Status.Type == "active" || runner.busy && runner.thread == c.ID {
			detail += " · working"
		}
		detail += " · " + conversationAge(c.Updated)
		rows = append(rows, menuItem{Title: title, Detail: strings.TrimPrefix(detail, " · "), Workspace: p.Workspace.ID, Path: c.CWD, Kind: "conversation", Action: c.ID, Agent: c.Agent})
	}
	return rows
}

// browseProjectLauncher runs the launcher until something is chosen. jaraUI
// offers running new conversations on devices.
func browseProjectLauncher(jaraUI bool) (menuItem, error) {
	side, row, focusRows, notice := 0, 0, false, ""
	for {
		data, err := loadProjectBrowser()
		if err != nil {
			return menuItem{}, err
		}
		launcher, entries := buildProjectLauncher(data, jaraUI)
		more := launcherMoreEntries(data)
		for _, entry := range more {
			launcher.More = append(launcher.More, menuTUIItems([]menuItem{entry})[0])
		}
		launcher.Side, launcher.Row, launcher.FocusRows, launcher.Notice = side, row, focusRows, notice
		notice = ""
		choice, err := tui.Launch(launcher, tui.Options{})
		if errors.Is(err, tui.ErrQuit) {
			return menuItem{}, ErrUIQuit
		}
		if err != nil {
			return menuItem{}, err
		}
		side, row, focusRows = choice.Side, max(0, choice.Row), choice.Kind == tui.ChoseRow
		var chosen menuItem
		switch choice.Kind {
		case tui.ChoseRefresh:
			continue
		case tui.ChoseMore:
			chosen, err = openLauncherMore(more[choice.More], data)
		case tui.ChoseRow:
			entry := entries[choice.Project]
			chosen, err = resolveProjectRow(entry.project, data.Terminals, entry.rows[choice.Row])
			if err == nil && chosen.Kind == "new" && choice.Place < len(entry.places) {
				place := entry.places[choice.Place]
				chosen.Place, chosen.Group = place.place, place.folder
			}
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
func launcherMoreEntries(data projectBrowserData) []menuItem {
	var more []menuItem
	if devices := onlineDeviceNames(); len(devices) > 0 {
		more = append(more, menuItem{Title: "Devices", Detail: strings.Join(devices, ", "), Kind: "devices"})
	}
	if hosts := otherNetworkHosts(); len(hosts) > 0 {
		more = append(more, menuItem{Title: "Other hosts", Detail: fmt.Sprintf("%d hosts", len(hosts)), Kind: "hosts"})
	}
	detail := "Codex's native picker"
	if data.HistoryError != nil {
		detail = "History unavailable"
	}
	return append(more, menuItem{Title: "All Codex conversations", Detail: detail, Kind: "history"},
		menuItem{Title: "Terminals", Detail: fmt.Sprintf("%d terminal records", len(data.Terminals)), Kind: "terminals"},
		menuItem{Title: "Diagnostics", Detail: "Host health", Kind: "diagnostics"})
}

func openLauncherMore(entry menuItem, data projectBrowserData) (menuItem, error) {
	switch entry.Kind {
	case "history":
		return entry, nil
	case "diagnostics":
		return menuItem{}, showHostDiagnostics()
	case "terminals":
		return browseTerminals("Terminals", data.Terminals)
	case "devices":
		return browseDevices()
	case "hosts":
		return browseNetworkHosts()
	}
	return menuItem{}, nil
}

// resolveProjectRow turns a chosen row into what remoteOpen opens: a live
// terminal of a conversation is attached rather than resumed again.
func resolveProjectRow(p conversationProject, terminals []Session, row menuItem) (menuItem, error) {
	switch row.Kind {
	case "terminals":
		return browseTerminals(projectName(p)+" · terminals", p.Terminals)
	case "conversation":
		var live []Session
		for _, t := range terminals {
			if t.Conversation == row.Action && !t.Dead {
				live = append(live, t)
			}
		}
		if len(live) == 1 {
			return sessionItem(p.Workspace, live[0], 1), nil
		}
		if len(live) > 0 {
			return browseTerminals("Live terminals", live)
		}
	}
	return row, nil
}
