package jara

import (
	"encoding/json"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/tui"
)

func TestLauncherShowsWhereProjectsRunAndOffersPlaces(t *testing.T) {
	runnerTestHomes(t)
	path := makeRunnerWorkspace(t, "ws1")
	paths, err := runnerPathSet("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = claimRunner(Request{ID: "ws1", Runner: "laptop"}, paths); err != nil {
		t.Fatal(err)
	}
	// The laptop checkpointed a conversation the host never ran.
	thread, _ := json.Marshal(agentrouter.Thread{ID: "codex-laptop-1", Created: 10, Updated: 20,
		Segments: []agentrouter.ThreadSegment{{Agent: "claude"}}, Turns: []agentrouter.TranscriptTurn{{User: "  Fix the sync lockout  "}}})
	if err = fsutil.WriteJSON(paths.thread("codex-laptop-1"), runnerBundle{ThreadID: "codex-laptop-1", Thread: thread, Writer: "laptop", At: 30}); err != nil {
		t.Fatal(err)
	}
	if _, err = updateRunnerLease(paths, "ws1", func(lease *runnerLease) error {
		lease.Busy, lease.Conversation, lease.LastSeen = true, "codex-laptop-1", time.Now().Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	project := conversationProject{Workspace: Workspace{ID: "ws1", Path: path, Ready: true}, Path: path,
		Threads: []Conversation{{ID: "host-1", Preview: "older", Updated: 5}}}
	devices := []deviceInfo{{Name: "desktop", Folders: []deviceFolder{{Folder: "/src/jara", Workspace: "ws1"}}},
		{Name: "tablet", Folders: []deviceFolder{{Folder: "/src/other", Workspace: "ws2"}}}}

	runner := readProjectRunner("ws1")
	badge, tone, status := runner.describe()
	if badge != "laptop" || tone != tui.ToneBusy || status != "● runs on laptop · working" {
		t.Fatalf("describe = %q %v %q", badge, tone, status)
	}
	places, items := projectPlaces(project, runner, devices, true)
	if len(places) != 3 || places[0].place != "laptop" || places[1].place != runnerHub || places[2].place != "desktop" || places[2].folder != "/src/jara" {
		t.Fatalf("places = %+v", places)
	}
	if items[1].Detail != "laptop hands the workspace over first, after any running turn" {
		t.Fatalf("host place detail = %q", items[1].Detail)
	}
	if places, _ = projectPlaces(project, runner, devices, false); len(places) != 1 || places[0].place != runnerHub {
		t.Fatalf("a terminal interface runs only on the host: %+v", places)
	}

	threads := mergeDeviceConversations(project)
	if len(threads) != 2 || threads[0].ID != "codex-laptop-1" || threads[0].Preview != "Fix the sync lockout" || threads[0].Agent != "claude" || threads[0].CWD != path {
		t.Fatalf("merged conversations = %+v", threads)
	}
	project.Threads = threads
	rows := projectConversationRows(project, nil, runner)
	if rows[0].Detail != "claude · working · "+conversationAge(30) || rows[0].Action != "codex-laptop-1" || rows[0].Workspace != "ws1" {
		t.Fatalf("conversation row = %+v", rows[0])
	}
}

func TestLauncherDescribesOfflineDevicesAndTheHost(t *testing.T) {
	if badge, tone, status := (projectRunner{device: "laptop"}).describe(); badge != "laptop ⏾" || tone != tui.ToneMuted ||
		status != "○ laptop is offline · opening a conversation continues it here" {
		t.Fatalf("offline device = %q %v %q", badge, tone, status)
	}
	if badge, tone, status := (projectRunner{host: true}).describe(); badge != "host" || tone != tui.ToneRemote || status != "◐ runs on this host · idle" {
		t.Fatalf("host = %q %v %q", badge, tone, status)
	}
	if badge, _, status := (projectRunner{}).describe(); badge != "" || status != "" {
		t.Fatalf("not running = %q %q", badge, status)
	}
}

func TestNewConversationOnHostWaitsForABusyDevice(t *testing.T) {
	runnerTestHomes(t)
	makeRunnerWorkspace(t, "ws1")
	paths, err := runnerPathSet("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = claimRunner(Request{ID: "ws1", Runner: "laptop"}, paths); err != nil {
		t.Fatal(err)
	}
	held, err := updateRunnerLease(paths, "ws1", func(lease *runnerLease) error {
		lease.Busy, lease.LastSeen = true, time.Now().Unix()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	handOverPoll = 20 * time.Millisecond
	t.Cleanup(func() { handOverPoll = time.Second })
	released := make(chan struct{})
	go func() {
		time.Sleep(150 * time.Millisecond)
		_, _ = updateRunnerLease(paths, "ws1", func(lease *runnerLease) error {
			lease.Owner, lease.Busy = "", false // the turn ended; the laptop hands over
			return nil
		})
		close(released)
	}()
	if err = waitForHandOver(paths, "ws1", held); err != nil {
		t.Fatal(err)
	}
	select {
	case <-released:
	default:
		t.Fatal("stopped waiting before the device handed over")
	}
}
