package controlplane

import (
	"testing"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
)

func TestOneRepositoryUnderItsURLs(t *testing.T) {
	const want = "git.example.com/me/app"
	for _, origin := range []string{
		"git@git.example.com:me/app.git", "git.example.com:me/app", "ssh://git@git.example.com:2222/me/app.git",
		"https://git.example.com/me/app", "https://user:token@Git.Example.com:3000/Me/App.git/",
	} {
		if got := repositoryKey(origin); got != want {
			t.Errorf("%s is %q", origin, got)
		}
	}
	if sameRepository("", "") {
		t.Error("two folders without an origin are one repository")
	}
	if sameRepository("git@a.com:me/app", "git@b.com:me/app") || sameRepository("/srv/app", "/srv/other") {
		t.Error("different repositories are the same")
	}
	if !sameRepository("/srv/app.git", "/srv/app") {
		t.Error("a path with and without .git differs")
	}
}

func TestTheLauncherGroupsARepositorysWorkspaces(t *testing.T) {
	list := groupSiblings([]WorkspaceStatus{
		{Workspace: cpstore.Workspace{ID: "1", Name: "app", Origin: "git@h.com:me/app.git"}},
		{Workspace: cpstore.Workspace{ID: "2", Name: "notes"}},
		{Workspace: cpstore.Workspace{ID: "3", Name: "work", Origin: "https://h.com/me/app"}},
		{Workspace: cpstore.Workspace{ID: "4", Name: "zoo"}},
	})
	got := ""
	for _, ws := range list {
		got += ws.ID
	}
	if got != "1324" {
		t.Fatalf("order %s", got)
	}
	d := launcherData{Workspaces: list, Siblings: map[string][]Sibling{"1": {{ID: "3", Name: "work", Machine: "pc", Branch: "main", Changed: 3, Ahead: 1, Behind: 2}}}}
	l, actions := buildLauncher(d, time.Now())
	for i, row := range l.Projects[0].Rows {
		if row.Title != "Same repository: work" {
			continue
		}
		if row.Detail != "pc · main · 3 files changed · 1 commit ahead · 2 commits behind" {
			t.Fatalf("detail %q", row.Detail)
		}
		if a := actions[0][i]; len(a) != 1 || a[0] != (LauncherAction{Kind: "open", Workspace: "work"}) {
			t.Fatalf("action %+v", a)
		}
		return
	}
	t.Fatalf("no sibling row: %+v", l.Projects[0].Rows)
}

func TestASiblingIsNamedByWorkspaceOrMachine(t *testing.T) {
	list := []Sibling{{Name: "app-pc", Machine: "pc"}, {Name: "app-2", Machine: "build-1"}, {Name: "app-3", Machine: "build-1"}}
	for name, want := range map[string]string{"app-3": "app-3", "pc": "app-pc", "build-1": "", "app": ""} {
		if b, err := chooseSibling(list, "app", name); b.Name != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q %v", name, b.Name, err)
		}
	}
}
