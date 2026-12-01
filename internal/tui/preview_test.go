package tui

import (
	"fmt"
	"os"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestPreviewPicker(t *testing.T) {
	if os.Getenv("TUI_PREVIEW") == "" {
		t.Skip()
	}
	items := []Item{
		{Icon: "+", Title: "New conversation", Detail: "Start an agent in a project", Tone: ToneAccent},
		{Icon: "◆", Title: "jara", Detail: "main · 4 chats · krystof.liskovec@gitea", Badge: "● desktop", Tone: ToneLocal},
		{Icon: "◆", Title: "anytoggl", Detail: "main · 2 chats", Badge: "◐ remote", Tone: ToneRemote},
		{Icon: "⇄", Title: "Devices", Detail: "desktop, laptop"},
	}
	m := pickerModel{screen: newScreen(Options{Width: 90, Height: 22}), title: "Projects", list: newList(items, 1)}
	fmt.Println(ansi.Strip(m.View().Content))
	m.height = 12
	fmt.Println(ansi.Strip(m.View().Content))
}

func previewLauncher() Launcher {
	conv := func(title, detail, badge string, tone Tone) Item {
		return Item{Icon: "○", Title: title, Detail: detail, Badge: badge, Tone: tone}
	}
	return Launcher{Host: "jellyfish", Projects: []Project{
		{Item: Item{Icon: "●", Title: "jara", Badge: "desktop", Tone: ToneLocal, Detail: "main · krystof.liskovec@gitea"}, Status: "● runs on desktop · working", StatusTone: ToneBusy,
			NewRow: 0,
			Places: []Item{{Icon: "●", Title: "desktop", Detail: "Runs there; you watch from here", Tone: ToneLocal}, {Icon: "◐", Title: "jellyfish (this host)", Detail: "desktop hands over first", Tone: ToneRemote}},
			Rows: []Item{{Icon: "+", Title: "New conversation", Detail: "Codex · asks where to run it", Tone: ToneAccent, AskPlace: true},
				conv("Fix sync lockout", "Codex · 2m ago", "working", ToneBusy),
				conv("Idle file watcher", "Codex · 1h ago", "", ToneNone),
				conv("Menu redesign", "Claude · yesterday", "", ToneNone)}},
		{Item: Item{Icon: "◐", Title: "anytoggl", Badge: "remote", Tone: ToneRemote}, Status: "◐ runs on this host · idle", StatusTone: ToneRemote, NewRow: -1},
		{Item: Item{Icon: "○", Title: "website", Tone: ToneMuted}, NewRow: -1},
	}, More: []Item{{Icon: "⇄", Title: "Devices", Badge: "2 online"}, {Icon: "↻", Title: "All Codex conversations"}, {Icon: "✦", Title: "Diagnostics"}}}
}

func TestPreviewLauncher(t *testing.T) {
	if os.Getenv("TUI_PREVIEW") == "" {
		t.Skip()
	}
	m := newLauncher(previewLauncher(), Options{Width: 100, Height: 24})
	fmt.Println(ansi.Strip(m.View().Content))
	m.focus = rowsPane
	m.rows.selected = 1
	fmt.Println(ansi.Strip(m.View().Content))
	m.focus = placePane
	m.places = newList(m.data.Projects[0].Places, 0)
	m.width = 50
	fmt.Println(ansi.Strip(m.View().Content))
}

// TestPreviewDump writes raw views for an ANSI-to-HTML preview.
func TestPreviewDump(t *testing.T) {
	dir := os.Getenv("TUI_PREVIEW_DIR")
	if dir == "" {
		t.Skip()
	}
	for _, dark := range []bool{true, false} {
		name := map[bool]string{true: "dark", false: "light"}[dark]
		m := newLauncher(previewLauncher(), Options{Width: 100, Height: 22})
		m.theme = newTheme(dark)
		m.focus = rowsPane
		m.rows.selected = 1
		_ = os.WriteFile(dir+"/launcher-"+name+".ansi", []byte(m.View().Content), 0o600)
		m.width, m.height = 46, 22
		m.focus = placePane
		m.places = newList(m.data.Projects[0].Places, 0)
		_ = os.WriteFile(dir+"/phone-"+name+".ansi", []byte(m.View().Content), 0o600)
	}
}
