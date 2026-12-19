package tui

import (
	"errors"
	"io"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// spot finds text on model's screen and returns the cell to tap on it.
func spot(t *testing.T, model tea.Model, text string) (x, y int) {
	t.Helper()
	for y, line := range strings.Split(ansi.Strip(model.View().Content), "\n") {
		if i := strings.Index(line, text); i >= 0 {
			return ansi.StringWidth(line[:i]), y
		}
	}
	t.Fatalf("%q is not on screen:\n%s", text, ansi.Strip(model.View().Content))
	return 0, 0
}

// tap taps text on model's screen and reports whether it asked to quit.
func tap[M tea.Model](t *testing.T, model M, text string) (M, bool) {
	t.Helper()
	x, y := spot(t, model, text)
	next, cmd := model.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	quit := false
	if cmd != nil {
		_, quit = cmd().(tea.QuitMsg)
	}
	return next.(M), quit
}

func TestLauncherTapsOpenProjectsRowsAndAnswers(t *testing.T) {
	m := newLauncher(previewLauncher(), Options{Width: 100, Height: 24})
	if m.View().MouseMode != tea.MouseModeCellMotion {
		t.Fatal("the launcher does not ask for taps")
	}
	m, quit := tap(t, m, "anytoggl")
	if quit || m.focus != rowsPane || m.project != 1 {
		t.Fatalf("tapping a project: focus %v project %d quit %v", m.focus, m.project, quit)
	}
	m, _ = tap(t, m, "● jara")
	m, quit = tap(t, m, "Idle file watcher")
	if !quit || m.choice.Kind != ChoseRow || m.choice.Project != 0 || m.choice.Row != 2 {
		t.Fatalf("tapping a conversation = %+v quit %v", m.choice, quit)
	}
	// A row with a question asks it; tapping an answer chooses it.
	m = newLauncher(previewLauncher(), Options{Width: 100, Height: 24})
	m, _ = tap(t, m, "● jara")
	m, quit = tap(t, m, "New conversation")
	if quit || m.focus != askPane {
		t.Fatalf("tapping a row with a question: focus %v quit %v", m.focus, quit)
	}
	m, quit = tap(t, m, "jellyfish   ")
	if !quit || m.choice.Row != 0 || m.choice.Option != 1 {
		t.Fatalf("tapping an answer = %+v quit %v", m.choice, quit)
	}
	m = newLauncher(previewLauncher(), Options{Width: 100, Height: 24})
	if m, quit = tap(t, m, "Diagnostics"); !quit || m.choice.Kind != ChoseMore || m.choice.More != 1 {
		t.Fatalf("tapping a More entry = %+v quit %v", m.choice, quit)
	}
}

func TestLauncherTapsOnAPhone(t *testing.T) {
	m := newLauncher(previewLauncher(), Options{Width: 60, Height: 30})
	m, _ = tap(t, m, "anytoggl")
	if view := ansi.Strip(m.View().Content); m.focus != rowsPane || strings.Contains(view, "PROJECTS") {
		t.Fatalf("tapping a project on a phone shows its rows:\n%s", view)
	}
	if m, _ = tap(t, m, "‹ back"); m.focus != sidebarPane {
		t.Fatalf("tapping back: focus %v", m.focus)
	}
	// Footer hints press their key: ^r reloads, esc leaves.
	if r, quit := tap(t, m, "^r refresh"); !quit || r.choice.Kind != ChoseRefresh {
		t.Fatalf("tapping ^r = %+v quit %v", r.choice, quit)
	}
	if e, quit := tap(t, m, "esc quit"); !quit || !errors.Is(e.err, io.EOF) {
		t.Fatalf("tapping esc = %v quit %v", e.err, quit)
	}
	// The wheel moves the list under it.
	next, _ := m.Update(tea.MouseWheelMsg{X: 5, Y: 5, Button: tea.MouseWheelDown})
	if m = next.(launcherModel); m.side.current() != 2 {
		t.Fatalf("wheel moved the sidebar to %d", m.side.current())
	}
}

func TestLauncherSidebarShowsProjectStateOnAPhone(t *testing.T) {
	m := newLauncher(previewLauncher(), Options{Width: 60, Height: 30})
	view := ansi.Strip(m.View().Content)
	for _, state := range []string{"● desktop · working · 2m", "◐ this host · idle · 1h", "not running", "⏾ offline · 2h"} {
		if !strings.Contains(view, state) {
			t.Fatalf("sidebar misses %q:\n%s", state, view)
		}
	}
	// A short screen keeps one line per project, with its badge.
	m = newLauncher(previewLauncher(), Options{Width: 60, Height: 12})
	if view = ansi.Strip(m.View().Content); strings.Contains(view, "working · 2m") || !strings.Contains(view, "desktop") {
		t.Fatalf("short sidebar:\n%s", view)
	}
}

func TestPickerAndWaitTaps(t *testing.T) {
	m := pickerModel{screen: newScreen(Options{Width: 80, Height: 20}), title: "Test", list: newList(pickerItems(), 0), chosen: -1}
	if p, quit := tap(t, m, "gamma"); !quit || p.chosen != 2 {
		t.Fatalf("tapping a picker row = %d %v", p.chosen, quit)
	}
	if p, quit := tap(t, m, "esc back"); !quit || !errors.Is(p.err, io.EOF) {
		t.Fatalf("tapping esc = %v %v", p.err, quit)
	}
	next, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if next.(pickerModel).list.current() != 1 {
		t.Fatal("the wheel did not move the picker")
	}
	w := waitModel{screen: newScreen(Options{Width: 80, Height: 20}), title: "Wait", message: "laptop is finishing", status: "a turn is running"}
	if w, quit := tap(t, w, "esc cancel"); !quit || !errors.Is(w.err, io.EOF) {
		t.Fatalf("tapping cancel = %v %v", w.err, quit)
	}
}
