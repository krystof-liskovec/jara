package jara

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/rivo/uniseg"
	"krystof.liskovec/jara/internal/protocol"
)

// The moves read only near the cursor; they must land where reading the
// whole draft says. Flags, joined emoji and combining marks are the
// graphemes that depend on what comes before them.
func TestCursorMovesMatchReadingTheWholeDraft(t *testing.T) {
	parts := []string{"a", "word", "_", " ", " ", ".", "\n", "ž", "e\u0301", "\u0301", "漢", "字", "🇨🇿", "🇨", "👩\u200d💻", "\u200d", "👍🏽", "한", "\u1112", "\u1161"}
	random := rand.New(rand.NewSource(1))
	for round := 0; round < 400; round++ {
		var b strings.Builder
		for i := 0; i < 40; i++ {
			b.WriteString(parts[random.Intn(len(parts))])
		}
		text := b.String()
		type grapheme struct {
			start, end int
			word       bool
		}
		var all []grapheme
		for g := uniseg.NewGraphemes(text); g.Next(); {
			start, end := g.Positions()
			all = append(all, grapheme{start, end, chatGraphemeInWord(g.Str())})
		}
		for at := 0; at <= len(text); at++ {
			left, right, wordLeft, wordRight := 0, len(text), 0, len(text)
			for i := len(all) - 1; i >= 0; i-- {
				if all[i].end >= at {
					left = all[i].start
				}
				if all[i].end > at {
					right = all[i].end
				}
			}
			for i, g := range all {
				begins := g.word && (i == 0 || !all[i-1].word)
				if begins && g.end <= at {
					wordLeft = g.start
				}
				if begins && g.start > at && wordRight == len(text) {
					wordRight = g.start
				}
			}
			for _, move := range []struct {
				name string
				do   func(*chatEditor) bool
				want int
			}{{"left", (*chatEditor).moveLeft, left}, {"right", (*chatEditor).moveRight, right},
				{"word left", (*chatEditor).moveWordLeft, wordLeft}, {"word right", (*chatEditor).moveWordRight, wordRight}} {
				e := newChatEditor(0)
				e.text, e.cursor = text, at
				if changed := move.do(e); e.cursor != move.want || changed != (move.want != at) {
					t.Fatalf("%s from %d in %q: at %d (changed %v), want %d", move.name, at, text, e.cursor, changed, move.want)
				}
			}
		}
	}
}

func TestAWordLongerThanTheReachIsPassedWhole(t *testing.T) {
	e := newChatEditor(0)
	e.SetText("one " + strings.Repeat("x", 9000))
	if e.moveWordLeft(); e.cursor != 4 {
		t.Fatalf("cursor at %d", e.cursor)
	}
	e.SetText("one" + strings.Repeat(" ", 9000))
	if e.moveWordLeft(); e.cursor != 0 {
		t.Fatalf("cursor at %d", e.cursor)
	}
}

// A redrawn draft wraps as a new one would, at any width.
func TestTheDraftsWrapsAreKeptPerWidth(t *testing.T) {
	for _, text := range []string{"abcdef\nabcdef\nx", "abcdef\nabcdeZ\nx", "abcdef\nx"} {
		for _, width := range []int{4, 3, 4} {
			got, _, _ := wrapChatComposer(text, 0, 0, width)
			var want []string
			for _, line := range strings.Split(text, "\n") {
				chunks, _ := wrapChatHardWithStarts(line, width)
				want = append(want, chunks...)
			}
			if strings.Join(got, "|") != strings.Join(want, "|") {
				t.Fatalf("%q at %d wraps as %q, want %q", text, width, got, want)
			}
		}
	}
}

// Only painted rows are highlighted.
func TestTheChangesPaneHighlightsOnlyWhatItShows(t *testing.T) {
	d := &chatDiffState{mode: chatDiffPaneForcedOn}
	var diff strings.Builder
	for i := range 300 {
		fmt.Fprintf(&diff, "+\treturn %d\n", i)
	}
	d.record([]protocol.FileChange{{Path: "only-shown.go", Diff: diff.String()}}, false)
	rows := renderChatDiffPane(d, 60, 20, time.Now(), false, menuColorsForBackground(terminalRGB{r: 30, g: 30, b: 30}), true)
	if !strings.Contains(strings.Join(rows, ""), "return") {
		t.Fatal("the newest rows show")
	}
	chatSyntaxCache.Lock()
	defer chatSyntaxCache.Unlock()
	highlighted := 0
	for key := range chatSyntaxCache.lines {
		if key.language == "only-shown.go" {
			highlighted++
		}
	}
	if highlighted == 0 || highlighted > 20 {
		t.Fatalf("%d rows highlighted for 19 shown", highlighted)
	}
}
