package tui

import (
	"fmt"
	"os"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"krystof.liskovec/jara/internal/theme"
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
	places := Question{Prompt: "Run the new conversation on…", Options: []Item{
		{Icon: "●", Title: "desktop", Badge: "runs it now", Detail: "Starts there; you follow it from here", Tone: ToneLocal},
		{Icon: "◐", Title: "jellyfish", Badge: "this host", Detail: "desktop hands the workspace over first, after any running turn", Tone: ToneRemote}}}
	return Launcher{Host: "jellyfish", Projects: []Project{
		{Item: Item{Icon: "●", Title: "jara", Badge: "desktop", Tone: ToneLocal, Detail: "main · krystof.liskovec@gitea"}, Status: "● runs on desktop · working", StatusTone: ToneBusy, Brief: "● desktop · working · 2m",
			Rows: []Item{{Icon: "+", Title: "New conversation", Detail: "Default provider · on desktop or jellyfish", Tone: ToneAccent, Ask: &places},
				conv("Fix sync lockout", "Codex · 2m ago", "working", ToneBusy),
				conv("Idle file watcher", "Codex · 1h ago", "", ToneNone),
				conv("Menu redesign", "Claude · yesterday", "", ToneNone)}},
		{Item: Item{Icon: "◐", Title: "anytoggl", Badge: "host", Tone: ToneRemote}, Status: "◐ runs on this host · idle", StatusTone: ToneRemote, Brief: "◐ this host · idle · 1h"},
		{Item: Item{Icon: "○", Title: "website", Tone: ToneMuted}},
		{Item: Item{Icon: "⇄", Title: "desktop", Badge: "online", Tone: ToneLocal}, Section: "DEVICES", Status: "● online · 1 more folder is a project above", StatusTone: ToneLocal, Brief: "● online · 1 running",
			Rows: []Item{{Icon: "◇", Title: "scratch", Detail: "running · /home/me/scratch", Badge: "running", Tone: ToneLocal,
				Ask: &Question{Prompt: "scratch on desktop", Options: []Item{{Title: "Join the running session"}, {Title: "New conversation"}}}}}},
		{Item: Item{Icon: "⇄", Title: "laptop", Badge: "⏾ 2h", Tone: ToneMuted}, Section: "DEVICES", Status: "⏾ offline · last seen 2h ago", Brief: "⏾ offline · 2h",
			Empty: "laptop is offline. Projects it ran continue on this host, and it takes them back when it returns."},
	}, More: []Item{{Icon: "↻", Title: "All Codex conversations"}, {Icon: "✦", Title: "Diagnostics"}}}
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
	m.focus = askPane
	m.ask = m.data.Projects[0].Rows[0].Ask
	m.answers = newList(m.ask.Options, 0)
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
		m.theme = newTheme(theme.Light())
		if dark {
			m.theme = newTheme(theme.Dark())
		}
		m.focus = rowsPane
		m.rows.selected = 1
		_ = os.WriteFile(dir+"/launcher-"+name+".ansi", []byte(m.View().Content), 0o600)
		m.width, m.height = 46, 22
		m.focus = askPane
		m.ask = m.data.Projects[0].Rows[0].Ask
		m.answers = newList(m.ask.Options, 0)
		_ = os.WriteFile(dir+"/phone-"+name+".ansi", []byte(m.View().Content), 0o600)
	}
}
