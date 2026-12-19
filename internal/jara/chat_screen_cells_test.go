package jara

import (
	"math/rand"
	"strconv"
	"strings"
	"testing"

	"github.com/rivo/uniseg"
)

// testScreen is a minimal terminal: it places text by grapheme width and
// tracks colors, enough to check that partial row rewrites leave the screen
// as a full redraw would. narrowEmoji draws emoji one column wide, as some
// terminals do, unlike the widths the interface lays rows out with.
type testScreen struct {
	cells       [][]chatCell
	row, col    int
	style       chatCellStyle
	narrowEmoji bool
}

func newTestScreen(width, height int, narrowEmoji bool) *testScreen {
	s := &testScreen{cells: make([][]chatCell, height), narrowEmoji: narrowEmoji}
	for i := range s.cells {
		s.cells[i] = make([]chatCell, width)
	}
	return s
}

func (s *testScreen) write(t *testing.T, data string) {
	t.Helper()
	for len(data) > 0 {
		if data[0] == 0x1b {
			end := 2
			for end < len(data) && (data[end] < 0x40 || data[end] > 0x7e) {
				end++
			}
			params, final := data[2:end], data[end]
			data = data[end+1:]
			switch {
			case strings.HasPrefix(params, "?"):
			case final == 'J':
				for _, row := range s.cells {
					clear(row)
				}
			case final == 'H':
				row, col, _ := strings.Cut(params, ";")
				r, _ := strconv.Atoi(row)
				c, _ := strconv.Atoi(col)
				s.row, s.col = max(1, r)-1, max(1, c)-1
			case final == 'm':
				if !s.style.apply(params) {
					t.Fatalf("unknown SGR %q", params)
				}
			default:
				t.Fatalf("unexpected sequence %q", params+string(final))
			}
			continue
		}
		end := strings.IndexByte(data, 0x1b)
		if end < 0 {
			end = len(data)
		}
		g := uniseg.NewGraphemes(data[:end])
		for g.Next() {
			width := g.Width()
			if s.narrowEmoji && g.Str() == "👍" {
				width = 1
			}
			if s.col+width <= len(s.cells[s.row]) {
				s.cells[s.row][s.col] = chatCell{text: g.Str(), width: width, style: s.style}
				for i := 1; i < width; i++ {
					s.cells[s.row][s.col+i] = chatCell{width: -1}
				}
			}
			s.col += width
		}
		data = data[end:]
	}
}

func (s *testScreen) equal(other *testScreen) (int, bool) {
	for row := range s.cells {
		for col := range s.cells[row] {
			if s.cells[row][col] != other.cells[row][col] {
				return row, false
			}
		}
	}
	return 0, true
}

func testStyledRow(rng *rand.Rand, width int) string {
	words := []string{"Thinking", "✿", "●", "│", "日本", "👍", "é", "go test", "(12s)", "…", " "}
	colors := []string{"\x1b[38;2;254;128;25m", "\x1b[38;2;235;219;178m", "\x1b[48;2;40;40;40m", "\x1b[1m", "\x1b[22m", "\x1b[3m", "\x1b[0m", ""}
	var b strings.Builder
	b.WriteString("\x1b[48;2;40;40;40m")
	used := 0
	for used < width {
		b.WriteString(colors[rng.Intn(len(colors))])
		word := words[rng.Intn(len(words))]
		if used+uniseg.StringWidth(word) > width {
			word = strings.Repeat(" ", width-used)
		}
		b.WriteString(word)
		used += uniseg.StringWidth(word)
	}
	b.WriteString("\x1b[0m")
	return b.String()
}

// mutateRow changes a few cells of a row, as an animation frame does.
func mutateRow(rng *rand.Rand, row string) string {
	cells, ok := parseChatRow(row, nil)
	if !ok || len(cells) == 0 {
		return row
	}
	cell := cells[rng.Intn(len(cells))]
	replacements := []string{"x", "\x1b[38;2;1;2;3mx", "✦", "\x1b[1my\x1b[22m"}
	if cell.width == 2 {
		replacements = []string{"ab", "日", "\x1b[3mzz"}
	}
	return row[:cell.start] + replacements[rng.Intn(len(replacements))] + row[cell.start+len(cell.text):]
}

func TestChatScreenPartialRewritesMatchFullRedraws(t *testing.T) {
	for _, narrowEmoji := range []bool{false, true} {
		rng := rand.New(rand.NewSource(1))
		const width, height = 40, 6
		var state chatScreenState
		screen := newTestScreen(width, height, narrowEmoji)
		want := newTestScreen(width, height, narrowEmoji)
		lines := make([]string, height)
		for i := range lines {
			lines[i] = testStyledRow(rng, width)
		}
		for step := 0; step < 3000; step++ {
			next := append([]string(nil), lines...)
			for i := range next {
				switch rng.Intn(6) {
				case 0:
					next[i] = testStyledRow(rng, width)
				case 1, 2:
					next[i] = mutateRow(rng, next[i])
				}
			}
			screen.write(t, state.update(chatFrame{Lines: next, CursorRow: -1}, width, height))
			for i := range next {
				if step == 0 || next[i] != lines[i] {
					want.write(t, "\x1b["+strconv.Itoa(i+1)+";1H"+next[i]) // the whole row
				}
			}
			if row, ok := screen.equal(want); !ok {
				t.Fatalf("narrow emoji %v, step %d: row %d differs from a full redraw:\nbefore %q\nafter  %q", narrowEmoji, step, row, lines[row], next[row])
			}
			lines = next
		}
	}
}

func TestChatScreenRewritesOnlyChangedCells(t *testing.T) {
	var state chatScreenState
	row := func(label string) string {
		return "\x1b[48;2;40;40;40m\x1b[38;2;254;128;25m\x1b[1m ✿ " + label + strings.Repeat(" ", 60) + "\x1b[0m"
	}
	state.update(chatFrame{Lines: []string{row("Thinking")}, CursorRow: -1}, 80, 1)
	got := state.update(chatFrame{Lines: []string{row("Thinkinh")}, CursorRow: -1}, 80, 1)
	want := "\x1b[?2026h\x1b[1;11H\x1b[0;1;38;2;254;128;25;48;2;40;40;40mh\x1b[0m\x1b[?2026l"
	if got != want {
		t.Fatalf("partial rewrite = %q, want %q", got, want)
	}
	if got := state.update(chatFrame{Lines: []string{row("Thinkinh")}, CursorRow: -1}, 80, 1); got != "" {
		t.Fatalf("an unchanged frame writes nothing, got %q", got)
	}
	// Rows with other sequences are rewritten whole.
	link := "\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\"
	if got := state.update(chatFrame{Lines: []string{link}, CursorRow: -1}, 80, 1); !strings.Contains(got, "\x1b[1;1H"+link) {
		t.Fatalf("unknown sequences need a full rewrite: %q", got)
	}
}

func TestChatScreenCursorOnlyMovesWhenNeeded(t *testing.T) {
	var state chatScreenState
	state.update(chatFrame{Lines: []string{"a", "b"}, CursorRow: 1, CursorCol: 0}, 10, 2)
	if got := state.update(chatFrame{Lines: []string{"a", "b"}, CursorRow: 1, CursorCol: 0}, 10, 2); got != "" {
		t.Fatalf("nothing changed, got %q", got)
	}
	if got := state.update(chatFrame{Lines: []string{"a", "b"}, CursorRow: 1, CursorCol: 1}, 10, 2); got != "\x1b[?2026h\x1b[2;2H\x1b[?2026l" {
		t.Fatalf("cursor move = %q", got)
	}
	if got := state.update(chatFrame{Lines: []string{"a", "c"}, CursorRow: 1, CursorCol: 1}, 10, 2); got != "\x1b[?2026h\x1b[2;1Hc\x1b[2;2H\x1b[?2026l" {
		t.Fatalf("a row write puts the cursor back: %q", got)
	}
}
