package jara

import (
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/tui"
)

func TestWorkspaceMenuNames(t *testing.T) {
	for _, test := range []struct {
		w    Workspace
		want string
	}{
		{Workspace{Name: "my-copy", URL: "https://git.example/other.git"}, "other@git.example · my-copy"},
		{Workspace{URL: "git@git.example:owner/repository.git"}, "owner/repository@git.example"},
		{Workspace{URL: "https://user:secret@git.example/owner/repo.git?token=private"}, "repo"},
		{Workspace{ID: "w-0123456789"}, "Copied workspace"},
	} {
		if got := workspaceTitle(test.w); got != test.want {
			t.Fatalf("got %q; want %q", got, test.want)
		}
	}
}

func TestMenuItemsKeepSessionNumbersAndCleanText(t *testing.T) {
	item := sessionItem(Workspace{ID: "w-012345678901234567890123", Name: strings.Repeat("long-name", 10)}, Session{Attached: 1}, 2)
	items := menuTUIItems([]menuItem{item, {Title: "bad\x1b[2Jtitle", Detail: "ok‮", Kind: "new"}})
	if !strings.Contains(items[0].Title, "Jara terminal #2") {
		t.Fatalf("session number lost: %q", items[0].Title)
	}
	if strings.ContainsAny(items[1].Title+items[1].Detail, "\x1b‮") || items[1].Tone != tui.ToneAccent {
		t.Fatalf("control text or tone: %+v", items[1])
	}
}
