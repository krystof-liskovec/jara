package jara

import (
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/tui"
)

func TestLauncherListsDevicesWithTheirOwnFolders(t *testing.T) {
	runnerTestHomes(t)
	now := time.Now()
	for _, record := range []deviceRecord{
		{Name: "desktop", Link: "a", LastSeen: now.Unix()},
		{Name: "laptop", Link: "b", LastSeen: now.Add(-3 * time.Hour).Unix(), Closed: true},
		{Name: "old", Link: "c", LastSeen: now.Add(-60 * 24 * time.Hour).Unix(), Closed: true},
	} {
		if err := fsutil.WriteJSON(deviceRecordPath(record.Name), record); err != nil {
			t.Fatal(err)
		}
	}
	projects := []conversationProject{{Workspace: Workspace{ID: "ws1"}}}
	devices := []deviceInfo{{Name: "desktop", Folders: []deviceFolder{
		{Folder: "/src/jara", Workspace: "ws1", Remote: "jellyfish"}, // a project here: not repeated
		{Folder: "/src/scratch", Running: true, Busy: true},
		{Folder: "/src/api", Remote: "other", Workspace: "ws9"},
		{Folder: "/src/notes"},
	}}}
	entries, opens := launcherDevices(projects, devices)
	if len(entries) != 2 || len(opens) != 2 {
		t.Fatalf("devices = %+v (a device unseen for 60 days should be hidden)", entries)
	}
	desktop, laptop := entries[0], entries[1]
	if desktop.Section != "DEVICES" || desktop.Badge != "working" || desktop.Status != "● online · 1 more folder is a project above" {
		t.Fatalf("desktop = %+v", desktop)
	}
	if len(desktop.Rows) != 3 || desktop.Rows[0].Title != "scratch" || desktop.Rows[0].Ask == nil || len(desktop.Rows[0].Ask.Options) != 2 {
		t.Fatalf("desktop rows = %+v", desktop.Rows)
	}
	// Joining or starting fresh in the running session.
	if fresh := opens[0].answers[0][1]; fresh.Kind != "device-session" || fresh.Action != "new" || fresh.Group != "desktop" || fresh.Path != "/src/scratch" {
		t.Fatalf("new conversation answer = %+v", fresh)
	}
	// Starting an attached folder takes its workspace over: it asks first.
	api := desktop.Rows[1]
	if api.Ask == nil || api.Ask.Prompt != "Start api on desktop? It takes the workspace over from other." || api.Ask.Options[0].Title != "Start on desktop" {
		t.Fatalf("attached folder = %+v", api)
	}
	// A local folder that is not running opens directly.
	if notes := desktop.Rows[2]; notes.Ask != nil || opens[0].answers[2] != nil || opens[0].rows[2].Path != "/src/notes" {
		t.Fatalf("local folder = %+v", notes)
	}
	if laptop.Badge != "⏾ 3h" || laptop.Tone != tui.ToneMuted || laptop.Status != "⏾ offline · last seen 3h ago" || !strings.Contains(laptop.Empty, "laptop is offline") {
		t.Fatalf("laptop = %+v", laptop)
	}
}

func TestLauncherExplainsDevicesWithNothingToList(t *testing.T) {
	onHost := map[string]bool{"ws1": true}
	covered, _ := onlineDeviceEntry(deviceInfo{Name: "desktop", Folders: []deviceFolder{{Folder: "/src/jara", Workspace: "ws1"}}}, onHost)
	if len(covered.Rows) != 0 || !strings.Contains(covered.Empty, "is a project above") {
		t.Fatalf("covered device = %+v", covered)
	}
	fresh, _ := onlineDeviceEntry(deviceInfo{Name: "desktop"}, onHost)
	if !strings.Contains(fresh.Empty, "has not opened a folder") {
		t.Fatalf("device without folders = %+v", fresh)
	}
	broken, _ := onlineDeviceEntry(deviceInfo{Name: "desktop", Error: "did not answer"}, onHost)
	if broken.Badge != "no answer" || !strings.Contains(broken.Empty, "did not answer") {
		t.Fatalf("unavailable device = %+v", broken)
	}
}
