package jara

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/tui"
)

// The launcher lists every device linked to this host (jara device allow)
// in its own sidebar section, offline ones too, so a sleeping computer is
// visibly asleep rather than missing. A device's rows are the folders it has
// opened with Jara that are not already projects here: those are reached
// through their project, whose New conversation offers the device as a place.

// forgetDevicesAfter hides devices whose link has been down this long.
const forgetDevicesAfter = 30 * 24 * time.Hour

// knownDeviceRecords lists the devices linked to this host, online or not,
// by name.
func knownDeviceRecords() []deviceRecord {
	entries, _ := os.ReadDir(deviceHubDir())
	var records []deviceRecord
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok {
			continue
		}
		record, found := loadDeviceRecord(name)
		if found && (record.online() || time.Since(time.Unix(record.LastSeen, 0)) < forgetDevicesAfter) {
			records = append(records, record)
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Name < records[j].Name })
	return records
}

// launcherDevices builds the DEVICES section: one entry per known device,
// with the folders it has opened that projects do not already cover.
func launcherDevices(projects []conversationProject, devices []deviceInfo) ([]tui.Project, []projectLauncherEntry) {
	onHost := map[string]bool{}
	for _, p := range projects {
		if p.Workspace.ID != "" {
			onHost[p.Workspace.ID] = true
		}
	}
	online := map[string]deviceInfo{}
	for _, device := range devices {
		online[device.Name] = device
	}
	var out []tui.Project
	var entries []projectLauncherEntry
	for _, record := range knownDeviceRecords() {
		device, up := online[record.Name]
		if !up {
			out = append(out, offlineDeviceEntry(record))
			entries = append(entries, projectLauncherEntry{})
			continue
		}
		project, entry := onlineDeviceEntry(device, onHost)
		out = append(out, project)
		entries = append(entries, entry)
	}
	return out, entries
}

func offlineDeviceEntry(record deviceRecord) tui.Project {
	seen := "a while ago"
	if record.LastSeen > 0 {
		seen = lastSeenAge(time.Unix(record.LastSeen, 0)) + " ago"
	}
	return tui.Project{Item: tui.Item{Icon: "⇄", Title: record.Name, Badge: "⏾ " + strings.TrimSuffix(seen, " ago"), Tone: tui.ToneMuted},
		Section: "DEVICES", Status: "⏾ offline · last seen " + seen, StatusTone: tui.ToneMuted,
		Empty: record.Name + " is offline: asleep, shut down, or its Jara daemon is not running. Projects it ran continue on this host, " +
			"and it takes them back when it returns."}
}

func onlineDeviceEntry(device deviceInfo, onHost map[string]bool) (tui.Project, projectLauncherEntry) {
	project := tui.Project{Item: tui.Item{Icon: "⇄", Title: device.Name, Badge: "online", Tone: tui.ToneLocal},
		Section: "DEVICES", Status: "● online", StatusTone: tui.ToneLocal}
	if device.Error != "" {
		project.Badge, project.Tone = "no answer", tui.ToneWarn
		project.Status, project.StatusTone = "● online, but not answering", tui.ToneWarn
		project.Empty = "Could not list its folders: " + device.Error + ". Ctrl-R tries again."
		return project, projectLauncherEntry{}
	}
	var entry projectLauncherEntry
	covered := 0
	for _, folder := range device.Folders {
		if folder.Busy {
			project.Badge, project.Tone = "working", tui.ToneBusy
		}
		if folder.Workspace != "" && onHost[folder.Workspace] {
			covered++
			continue
		}
		row, item, answers := deviceFolderRow(device.Name, folder)
		entry.rows = append(entry.rows, row)
		entry.answers = append(entry.answers, answers)
		project.Rows = append(project.Rows, item)
	}
	switch covered {
	case 0:
	case 1:
		project.Status += " · 1 more folder is a project above"
	default:
		project.Status += fmt.Sprintf(" · %d more folders are projects above", covered)
	}
	if len(project.Rows) == 0 {
		project.Empty = device.Name + " has not opened a folder with Jara yet; run jara in one there first."
		if covered > 0 {
			project.Empty = "Every folder " + device.Name + " has opened with Jara is a project above. " +
				"Choose the project, then New conversation, to run one on " + device.Name + "."
		}
	}
	return project, entry
}

// deviceFolderRow is a device folder's launcher row: what Enter opens, how it
// looks, and the answers to the question it asks first, if any.
func deviceFolderRow(device string, folder deviceFolder) (menuItem, tui.Item, []menuItem) {
	name := filepath.Base(folder.Folder)
	row := menuItem{Title: name, Kind: "device-session", Group: device, Path: folder.Folder}
	item := tui.Item{Icon: "◇", Title: name, Detail: "starts its session there · " + folder.Folder}
	switch {
	case folder.Busy:
		item.Badge, item.Tone, item.Detail = "working", tui.ToneBusy, "running · "+folder.Folder
	case folder.Running:
		item.Badge, item.Tone, item.Detail = "running", tui.ToneLocal, "running · "+folder.Folder
	case folder.Remote != "":
		item.Detail = "attached to " + folder.Remote + " · " + folder.Folder
	}
	prompt, answers := deviceFolderQuestion(device, folder, row)
	if len(answers) > 0 {
		item.Ask = &tui.Question{Prompt: prompt, Options: menuTUIItems(answers)}
	}
	return row, item, answers
}

// deviceFolderQuestion is what opening a device folder asks first: join its
// running session or start a new conversation in it, or, when starting it
// takes a workspace over from a host, whether to. A local folder that is not
// running asks nothing; open is what it opens.
func deviceFolderQuestion(device string, folder deviceFolder, open menuItem) (string, []menuItem) {
	name := filepath.Base(folder.Folder)
	if folder.Running {
		join, fresh := open, open
		join.Title, join.Detail = "Join the running session", "Continue the conversation open there"
		fresh.Title, fresh.Detail, fresh.Action = "New conversation", "In the running session", "new"
		return name + " on " + device, []menuItem{join, fresh}
	}
	if folder.Remote == "" {
		return "", nil
	}
	start := open
	start.Title, start.Detail = "Start on "+device, "Its conversations continue there"
	return "Start " + name + " on " + device + "? It takes the workspace over from " + folder.Remote + ".", []menuItem{start}
}

// lastSeenAge says how long ago at was, roughly: 5m, 3h, 2d.
func lastSeenAge(at time.Time) string {
	age := time.Since(at)
	switch {
	case age < time.Hour:
		return fmt.Sprintf("%dm", max(1, int(age.Minutes())))
	case age < 24*time.Hour:
		return fmt.Sprintf("%dh", int(age.Hours()))
	}
	return fmt.Sprintf("%dd", int(age.Hours()/24))
}
