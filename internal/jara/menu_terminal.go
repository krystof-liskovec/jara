package jara

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/term"
	"krystof.liskovec/jara/internal/textutil"
	"krystof.liskovec/jara/internal/tui"
)

func terminalMenu(title string, items []menuItem) (int, bool, error) {
	return terminalMenuAt(title, items, 0)
}

// terminalMenuAt shows items full-screen when both ends are a terminal; it
// reports false otherwise, for the numbered fallback.
func terminalMenuAt(title string, items []menuItem, initial int) (int, bool, error) {
	if !menuTerminal() {
		return 0, false, nil
	}
	n, err := tui.Pick(textutil.SanitizeText(title), menuTUIItems(items), initial, tui.Options{})
	if errors.Is(err, tui.ErrQuit) {
		err = ErrUIQuit
	}
	return n, true, err
}

func menuTerminal() bool {
	return os.Getenv("TERM") != "dumb" && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

func menuTUIItems(items []menuItem) []tui.Item {
	out := make([]tui.Item, len(items))
	for i, item := range items {
		out[i] = tui.Item{Icon: menuKindIcon(item.Kind), Title: strings.Repeat("  ", item.Indent) + textutil.SanitizeText(item.Title),
			Detail: textutil.SanitizeText(item.Detail), Tone: menuKindTone(item.Kind)}
	}
	return out
}

func menuKindTone(kind string) tui.Tone {
	switch kind {
	case "new", "new-conversation":
		return tui.ToneAccent
	case "running", "terminal", "background", "chat-daemon":
		return tui.ToneLocal
	case "notice", "group", "refresh", "diagnostics", "tools":
		return tui.ToneMuted
	}
	return tui.ToneNone
}
