package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestWorkingReturnsQuickWorksErrorWithoutAScreen(t *testing.T) {
	want := errors.New("no such workspace")
	if err := Working("t", "Stopping", func() error { return want }, Options{}); !errors.Is(err, want) {
		t.Fatalf("got %v", err)
	}
}

// On a phone a long error is wrapped, and taps still hit what is drawn.
func TestALongNoticeIsWrappedOnAPhone(t *testing.T) {
	notice := "start the session on build-1: clone the repository: the host refused the token, set one with jara-cp auth git github.com"
	m := newLauncher(Launcher{Notice: notice, Projects: []Project{{Item: Item{Title: "web"}}, {Item: Item{Title: "api"}}}}, Options{})
	m.width, m.height = 44, 30
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	if len(lines) != 30 {
		t.Fatalf("%d lines", len(lines))
	}
	var words []string
	for _, line := range lines[1 : 1+m.noticeRows()] {
		words = append(words, strings.Fields(strings.Trim(line, "│ "))...)
	}
	if got := strings.Join(words, " "); got != notice {
		t.Fatalf("shown %q", got)
	}
	for y, line := range lines {
		if strings.Contains(line, "api") {
			if h := m.hitAt(5, y); h.kind != hitSide || h.index != 1 {
				t.Fatalf("a tap on api at %d hits %+v", y, h)
			}
			return
		}
	}
	t.Fatal("api is not shown")
}
