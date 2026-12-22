package controlplane

import (
	"slices"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/tui"
	"krystof.liskovec/jara/internal/wire"
)

func TestTheLauncherShowsWhereWorkRunsAndWhereItCanGo(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	machines := []MachineStatus{
		{Machine: cpstore.Machine{ID: "m1", Name: "build-1", Role: cpstore.RoleWorker}, Linked: true},
		{Machine: cpstore.Machine{ID: "m2", Name: "build-2", Role: cpstore.RoleWorker}, Linked: true},
		{Machine: cpstore.Machine{ID: "m3", Name: "laptop", Role: cpstore.RoleClient}, Linked: true},
		{Machine: cpstore.Machine{ID: "m4", Name: "old", Role: cpstore.RoleWorker}},
		{Machine: cpstore.Machine{ID: "m5", Name: "desk", Role: cpstore.RoleClient}, Linked: true},
	}
	d := launcherData{
		Machines: machines,
		Workspaces: []WorkspaceStatus{
			{Workspace: cpstore.Workspace{ID: "wa", Name: "api"}, Lease: &cpstore.Lease{State: cpstore.LeaseRunning}, Machine: "build-1", Linked: true, Session: "busy"},
			{Workspace: cpstore.Workspace{ID: "wb", Name: "web", HomeClient: "m3"}},
		},
		Conversations: map[string][]cpstore.Conversation{"wb": {
			{ID: "c1", Title: "older", UpdatedAt: now.Add(-2 * time.Hour).Unix()},
			{ID: "c2", Title: "  newer\nwork ", UpdatedAt: now.Add(-time.Minute).Unix(), ForkedFrom: "c1"},
		}},
	}
	l, actions := buildLauncher(d, now)
	if len(l.Projects) != 7 || l.Projects[2].Section != "MACHINES" || l.Projects[2].Status != "worker · online" {
		t.Fatalf("projects: %+v", l.Projects)
	}

	api := l.Projects[0]
	if api.Badge != "build-1" || api.Status != "● runs on build-1 · working" {
		t.Fatalf("api: %q %q", api.Badge, api.Status)
	}
	titles := func(p int) (out []string) {
		for _, r := range l.Projects[p].Rows {
			out = append(out, r.Title)
		}
		return out
	}
	if got := titles(0); len(got) != 3 || got[0] != "New conversation" || got[1] != "Move to another machine" || got[2] != "Stop the session" {
		t.Fatalf("api rows: %v", got)
	}
	if api.Rows[0].Ask != nil || actions[0][0][0] != (LauncherAction{Kind: "new", Workspace: "api"}) {
		t.Fatalf("a new conversation where it runs: %+v %+v", api.Rows[0].Ask, actions[0][0])
	}
	if move := actions[0][1]; len(move) != 1 || move[0].On != "build-2" {
		t.Fatalf("api moves to: %+v (not itself, offline workers or other clients' folders)", move)
	}

	web := l.Projects[1]
	if got := titles(1); len(got) != 4 || got[1] != "newer work" || got[2] != "older" || got[3] != "Delete workspace" {
		t.Fatalf("web rows: %v", got)
	}
	if web.Rows[1].Detail != "offline fork · 1 min ago" {
		t.Fatalf("fork detail: %q", web.Rows[1].Detail)
	}
	var on []string
	for _, a := range actions[1][1] {
		if a.Kind != "open" || a.Conversation != "c2" {
			t.Fatalf("opening a conversation: %+v", a)
		}
		on = append(on, a.On)
	}
	if len(on) != 4 || on[0] != "" || on[1] != "build-1" || on[2] != "build-2" || on[3] != "laptop" || len(web.Rows[1].Ask.Options) != 4 {
		t.Fatalf("web starts on %v", on)
	}

	if got := titles(2); len(got) != 2 || got[0] != "api" || got[1] != "Open a shell" || actions[2][0][0].Kind != "open" {
		t.Fatalf("build-1 runs %v", got)
	}
	if l.Projects[6].Title != "desk" || len(l.Projects[6].Rows) != 0 {
		t.Fatalf("desk: %+v", l.Projects[6])
	}
}

// A workspace with a checkpoint offers a worktree, which starts on workers
// only: the home client has the one folder.
func TestTheLauncherOffersAWorktreeOnWorkers(t *testing.T) {
	d := launcherData{
		Machines: []MachineStatus{
			{Machine: cpstore.Machine{ID: "m1", Name: "build-1", Role: cpstore.RoleWorker}, Linked: true},
			{Machine: cpstore.Machine{ID: "m3", Name: "laptop", Role: cpstore.RoleClient}, Linked: true},
		},
		Workspaces: []WorkspaceStatus{
			{Workspace: cpstore.Workspace{ID: "wb", Name: "web", HomeClient: "m3"},
				Lease: &cpstore.Lease{State: cpstore.LeaseReleased, CheckpointSeq: 3}, Machine: "laptop"},
			{Workspace: cpstore.Workspace{ID: "wn", Name: "new"}},
		},
	}
	l, actions := buildLauncher(d, time.Unix(1_800_000_000, 0))
	row := l.Projects[0].Rows[1]
	if row.Title != "New conversation in a new worktree" || len(row.Ask.Options) != 2 {
		t.Fatalf("web's second row: %+v", row)
	}
	want := []LauncherAction{{Kind: "worktree", Workspace: "web"}, {Kind: "worktree", Workspace: "web", On: "build-1"}}
	if got := actions[0][1]; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("worktree actions: %+v", got)
	}
	for _, r := range l.Projects[1].Rows {
		if strings.Contains(r.Title, "worktree") {
			t.Fatal("a workspace without a checkpoint offers a worktree")
		}
	}
}

func TestTheLauncherOffersAServingClientAndItsFolders(t *testing.T) {
	d := launcherData{
		Machines: []MachineStatus{
			{Machine: cpstore.Machine{ID: "m1", Name: "build-1", Role: cpstore.RoleWorker}, Linked: true},
			{Machine: cpstore.Machine{ID: "m2", Name: "pc", Role: cpstore.RoleClient}, Linked: true, Serves: true},
			{Machine: cpstore.Machine{ID: "m3", Name: "laptop", Role: cpstore.RoleClient}, Linked: true},
		},
		Workspaces: []WorkspaceStatus{{Workspace: cpstore.Workspace{ID: "wn", Name: "new"}}},
		Folders:    map[string][]wire.FolderInfo{"pc": {{Path: "/home/me/a"}, {Path: "/home/me/b", Workspace: "b"}}},
	}
	l, actions := buildLauncher(d, time.Unix(1_800_000_000, 0))
	start := actions[0][0]
	var on []string
	for _, a := range start {
		on = append(on, a.On)
	}
	if !slices.Contains(on, "pc") || slices.Contains(on, "laptop") {
		t.Fatalf("new's places: %v", on)
	}
	for i, p := range l.Projects {
		if p.Title != "pc" {
			continue
		}
		row := p.Rows[0]
		if row.Title != "New workspace from a folder here" || len(row.Ask.Options) != 1 {
			t.Fatalf("pc's first row: %+v", row)
		}
		if got := actions[i][0]; len(got) != 1 || got[0] != (LauncherAction{Kind: "folder", On: "pc", Path: "/home/me/a"}) {
			t.Fatalf("pc's folder actions: %+v", got)
		}
		return
	}
	t.Fatal("no machine section for pc")
}

// The sidebar tells a phone at a glance where each workspace runs and
// whether its agent is working, without opening it.
func TestTheLauncherSidebarShowsEachWorkspacesState(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	d := launcherData{
		Machines: []MachineStatus{
			{Machine: cpstore.Machine{ID: "m1", Name: "desktop", Role: cpstore.RoleClient}, Linked: true},
			{Machine: cpstore.Machine{ID: "m2", Name: "box", Role: cpstore.RoleWorker}},
		},
		Workspaces: []WorkspaceStatus{
			{Workspace: cpstore.Workspace{ID: "wa", Name: "api"}, Lease: &cpstore.Lease{State: cpstore.LeaseRunning}, Machine: "desktop", Linked: true, Session: "busy", Pending: 2},
			{Workspace: cpstore.Workspace{ID: "wb", Name: "web"}, Lease: &cpstore.Lease{State: cpstore.LeaseRunning}, Machine: "box"},
			{Workspace: cpstore.Workspace{ID: "wc", Name: "docs"}},
			{Workspace: cpstore.Workspace{ID: "wd", Name: "cli"}, Lease: &cpstore.Lease{State: cpstore.LeaseRunning}, Machine: "desktop", Linked: true, Session: "waiting"},
		},
		Conversations: map[string][]cpstore.Conversation{"wa": {
			{ID: "c1", UpdatedAt: now.Add(-3 * time.Hour).Unix()},
			{ID: "c2", UpdatedAt: now.Add(-2 * time.Minute).Unix()},
		}},
	}
	l, _ := buildLauncher(d, now)
	want := []string{"● desktop · working · 2 queued · 2m", "○ box away", "○ not running", "● desktop · needs you", "● online · client · runs 2", "○ offline · worker · runs 1"}
	for i, brief := range want {
		if l.Projects[i].Brief != brief {
			t.Fatalf("project %d brief = %q, want %q", i, l.Projects[i].Brief, brief)
		}
	}
	if l.Projects[0].StatusTone != tui.ToneBusy {
		t.Fatalf("a working workspace's state is not drawn as busy: %v", l.Projects[0].StatusTone)
	}
	if p := l.Projects[3]; p.StatusTone != tui.ToneWarn || !strings.Contains(p.Status, "needs you") {
		t.Fatalf("a waiting workspace: %q %v", p.Status, p.StatusTone)
	}
}

// A machine that takes work offers its shell, so a worker with nothing
// running on it still has something to choose.
func TestTheLauncherOffersAShellOnMachinesThatTakeWork(t *testing.T) {
	d := launcherData{Self: "pc", Machines: []MachineStatus{
		{Machine: cpstore.Machine{ID: "m1", Name: "jellyfish", Role: cpstore.RoleWorker}, Linked: true},
		{Machine: cpstore.Machine{ID: "m2", Name: "old", Role: cpstore.RoleWorker}},
		{Machine: cpstore.Machine{ID: "m3", Name: "pc", Role: cpstore.RoleClient}, Linked: true, Serves: true},
		{Machine: cpstore.Machine{ID: "m4", Name: "desk", Role: cpstore.RoleClient}, Linked: true, Serves: true},
		{Machine: cpstore.Machine{ID: "m5", Name: "laptop", Role: cpstore.RoleClient}, Linked: true},
	}}
	l, actions := buildLauncher(d, time.Unix(1_800_000_000, 0))
	shells := map[string]bool{}
	for i, p := range l.Projects {
		for j, row := range p.Rows {
			if row.Title == "Open a shell" {
				if got := actions[i][j]; len(got) != 1 || got[0] != (LauncherAction{Kind: "shell", On: p.Title}) {
					t.Fatalf("%s's shell action: %+v", p.Title, got)
				}
				shells[p.Title] = true
			}
		}
	}
	if !shells["jellyfish"] || !shells["desk"] || len(shells) != 2 {
		t.Fatalf("shells offered on %v; want jellyfish and desk", shells)
	}
}
