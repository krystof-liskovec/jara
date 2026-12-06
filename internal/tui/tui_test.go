package tui

import (
	"errors"
	"io"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func press(s string) tea.KeyPressMsg {
	switch s {
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	case "ctrl+r":
		return tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl}
	}
	return tea.KeyPressMsg{Code: []rune(s)[0], Text: s}
}

// drive sends keys to model and reports whether it asked to quit.
func drive[M tea.Model](t *testing.T, model M, keys ...string) (M, bool) {
	t.Helper()
	quit := false
	var current tea.Model = model
	for _, key := range keys {
		var cmd tea.Cmd
		current, cmd = current.Update(press(key))
		if cmd != nil {
			if _, ok := cmd().(tea.QuitMsg); ok {
				quit = true
			}
		}
	}
	return current.(M), quit
}

func pickerItems() []Item {
	return []Item{{Title: "alpha"}, {Title: "beta", Detail: "second"}, {Title: "gamma"}}
}

func TestPickerMovesSearchesAndChooses(t *testing.T) {
	m := pickerModel{screen: newScreen(Options{}), title: "Test", list: newList(pickerItems(), 0), chosen: -1}
	m, quit := drive(t, m, "down", "down", "up", "enter")
	if !quit || m.err != nil || m.chosen != 1 {
		t.Fatalf("choose with arrows = %d %v %v", m.chosen, m.err, quit)
	}
	// Typing searches the title and detail; Enter picks the match.
	m = pickerModel{screen: newScreen(Options{}), title: "Test", list: newList(pickerItems(), 0), chosen: -1}
	m, quit = drive(t, m, "g", "a", "m", "enter")
	if !quit || m.chosen != 2 {
		t.Fatalf("search then choose = %d %v", m.chosen, quit)
	}
	m = pickerModel{screen: newScreen(Options{}), title: "Test", list: newList(pickerItems(), 0), chosen: -1}
	m, _ = drive(t, m, "s", "e", "c")
	if len(m.list.visible) != 1 || m.list.current() != 1 {
		t.Fatalf("search in details = %v", m.list.visible)
	}
	// Esc clears the search before it goes back.
	m, quit = drive(t, m, "esc")
	if quit || m.list.filter != "" || len(m.list.visible) != 3 {
		t.Fatalf("esc with a search = %q %v", m.list.filter, quit)
	}
	m, quit = drive(t, m, "esc")
	if !quit || !errors.Is(m.err, io.EOF) {
		t.Fatalf("esc without a search = %v %v", m.err, quit)
	}
	// Letters always search, even those vi or less would use; digits open
	// the numbered rows.
	m = pickerModel{screen: newScreen(Options{}), title: "Test", list: newList(pickerItems(), 0), chosen: -1}
	if m, quit = drive(t, m, "j", "q", "h", "l", "k"); quit || m.list.filter != "jqhlk" {
		t.Fatalf("letters = %q %v", m.list.filter, quit)
	}
	m = pickerModel{screen: newScreen(Options{}), title: "Test", list: newList(pickerItems(), 0), chosen: -1}
	if m, quit = drive(t, m, "2"); !quit || m.chosen != 1 {
		t.Fatalf("digit = %d %v", m.chosen, quit)
	}
	m = pickerModel{screen: newScreen(Options{}), title: "Test", list: newList(pickerItems(), 0), chosen: -1}
	if m, quit = drive(t, m, "ctrl+c"); !quit || !errors.Is(m.err, ErrQuit) {
		t.Fatalf("ctrl+c = %v %v", m.err, quit)
	}
}

func TestPickerKeepsTheSelectionOnScreen(t *testing.T) {
	var items []Item
	for i := 0; i < 40; i++ {
		items = append(items, Item{Title: "row " + string(rune('A'+i%26))})
	}
	m := pickerModel{screen: newScreen(Options{Width: 80, Height: 12}), title: "Long", list: newList(items, 0), chosen: -1}
	keys := make([]string, 30)
	for i := range keys {
		keys[i] = "down"
	}
	m, _ = drive(t, m, keys...)
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "▌6 › row E") || !strings.Contains(view, "31/40") {
		t.Fatalf("selection scrolled out of view:\n%s", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if w := ansi.StringWidth(line); w != 80 {
			t.Fatalf("line is %d cells wide, want 80: %q", w, line)
		}
	}
}

func TestLauncherOpensRowsAndAsksWhereToRun(t *testing.T) {
	data := previewLauncher()
	m := newLauncher(data, Options{Width: 100, Height: 24})
	// Enter on a project moves to its rows, New conversation first; Enter
	// on it, with two places, asks where.
	m, quit := drive(t, m, "enter", "enter")
	if quit || m.focus != placePane {
		t.Fatalf("new conversation with two places: focus %v quit %v", m.focus, quit)
	}
	m, quit = drive(t, m, "down", "enter")
	if !quit || m.choice.Kind != ChoseRow || m.choice.Row != 0 || m.choice.Place != 1 || m.choice.Project != 0 {
		t.Fatalf("choice = %+v quit %v", m.choice, quit)
	}
	// Opening a conversation needs no question.
	m = newLauncher(data, Options{Width: 100, Height: 24})
	m, quit = drive(t, m, "tab", "down", "enter")
	if !quit || m.choice.Kind != ChoseRow || m.choice.Row != 1 || m.choice.Place != 0 {
		t.Fatalf("open conversation = %+v quit %v", m.choice, quit)
	}
	// Esc in the rows returns to the sidebar; there, More entries are
	// chosen directly and Esc leaves.
	m = newLauncher(data, Options{Width: 100, Height: 24})
	m, _ = drive(t, m, "enter", "esc")
	if m.focus != sidebarPane {
		t.Fatalf("esc in rows left focus on %v", m.focus)
	}
	m, quit = drive(t, m, "down", "down", "down", "down", "enter")
	if !quit || m.choice.Kind != ChoseMore || m.choice.More != 1 || m.choice.Side != 4 {
		t.Fatalf("more entry = %+v quit %v", m.choice, quit)
	}
	m = newLauncher(data, Options{Width: 100, Height: 24})
	if m, quit = drive(t, m, "n", "r"); quit || m.side.filter != "nr" {
		t.Fatalf("letters in the sidebar = %q %v", m.side.filter, quit)
	}
	m = newLauncher(data, Options{Width: 100, Height: 24})
	if m, quit = drive(t, m, "enter", "r", "n"); quit || m.focus != rowsPane || m.rows.filter != "rn" {
		t.Fatalf("letters in the rows = %q %v", m.rows.filter, quit)
	}
	m = newLauncher(data, Options{Width: 100, Height: 24})
	if m, quit = drive(t, m, "esc"); !quit || !errors.Is(m.err, io.EOF) {
		t.Fatalf("esc in the sidebar = %v %v", m.err, quit)
	}
	m = newLauncher(data, Options{Width: 100, Height: 24})
	if m, quit = drive(t, m, "down", "ctrl+r"); !quit || m.choice.Kind != ChoseRefresh || m.choice.Side != 1 {
		t.Fatalf("refresh = %+v %v", m.choice, quit)
	}
}

func TestLauncherRestoresSelectionAndFitsAPhone(t *testing.T) {
	data := previewLauncher()
	data.Side, data.Row, data.FocusRows = 0, 2, true
	m := newLauncher(data, Options{Width: 44, Height: 20})
	if m.focus != rowsPane || m.rows.current() != 2 {
		t.Fatalf("restored focus %v row %d", m.focus, m.rows.current())
	}
	view := ansi.Strip(m.View().Content)
	if strings.Contains(view, "PROJECTS") || !strings.Contains(view, "‹ projects") {
		t.Fatalf("narrow screen should show one pane:\n%s", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if w := ansi.StringWidth(line); w != 44 {
			t.Fatalf("line is %d cells wide, want 44: %q", w, line)
		}
	}
	if m, _ = drive(t, m, "esc"); !strings.Contains(ansi.Strip(m.View().Content), "PROJECTS") {
		t.Fatal("esc on a phone did not return to the projects")
	}
}

func TestWaitShowsStatusAndEndsWhenDoneOrCancelled(t *testing.T) {
	polls := 0
	check := func() (bool, string, error) {
		polls++
		return polls >= 3, "a turn is running", nil
	}
	m := waitModel{screen: newScreen(Options{Width: 80, Height: 20}), title: "New conversation", message: "laptop is finishing its turn", check: check}
	var model tea.Model = m
	for i := 0; i < 2; i++ {
		var cmd tea.Cmd
		model, cmd = model.Update(m.poll()())
		if cmd == nil {
			t.Fatal("waiting stopped early")
		}
	}
	view := ansi.Strip(model.View().Content)
	if !strings.Contains(view, "laptop is finishing its turn") || !strings.Contains(view, "a turn is running") {
		t.Fatalf("wait view:\n%s", view)
	}
	model, cmd := model.Update(m.poll()())
	if _, ok := cmd().(tea.QuitMsg); !ok || model.(waitModel).err != nil {
		t.Fatal("waiting did not end when done")
	}
	model, _ = drive(t, tea.Model(m), "esc")
	if !errors.Is(model.(waitModel).err, io.EOF) {
		t.Fatalf("esc = %v", model.(waitModel).err)
	}
}
