package jara

import (
	"strings"
	"testing"
)

func TestComposerCursorAtAWrapPointStartsTheNextLine(t *testing.T) {
	for _, test := range []struct {
		text               string
		column, line, cell int
	}{
		{"abcdef", 3, 1, 0}, // at the wrap point: the next line's start
		{"abcdef", 6, 1, 3}, // at the end: after the last line's text
		{"ab界d", 2, 1, 0},   // a wide character wraps early
		{"abc", 3, 0, 3},
	} {
		lines, line, cell := wrapChatComposer(test.text, 0, test.column, 3)
		if line != test.line || cell != test.cell {
			t.Errorf("%q at %d: line %d cell %d in %q, want %d %d", test.text, test.column, line, cell, lines, test.line, test.cell)
		}
	}
}

func TestComposerStartsWithPromptMarker(t *testing.T) {
	model := chatViewModel{Composer: "hello\nsecond line", CursorLine: 0, CursorColumn: 5, ControlModel: "gpt", ControlReasoning: "high"}
	frame := renderChatView(model, 40, 20, menuPalette{}, false)
	first, second := -1, -1
	for index, line := range frame.Lines {
		switch {
		case strings.HasPrefix(line, "❯ hello"):
			first = index
		case strings.HasPrefix(line, "  second line"):
			second = index
		}
	}
	if first < 0 || second != first+1 {
		t.Fatalf("composer lines (first=%d second=%d):\n%s", first, second, strings.Join(frame.Lines, "\n"))
	}
	if frame.CursorRow != first || frame.CursorCol != 2+5 {
		t.Fatalf("cursor at %d:%d, want %d:7", frame.CursorRow, frame.CursorCol, first)
	}

	compact := renderChatView(chatViewModel{Composer: "hi", CursorColumn: 2}, 30, 6, menuPalette{}, false)
	if line := compact.Lines[compact.CursorRow]; !strings.HasPrefix(line, "❯ hi") || compact.CursorCol != 4 {
		t.Fatalf("compact composer %q cursor %d", line, compact.CursorCol)
	}
}
