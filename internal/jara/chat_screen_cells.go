package jara

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// A changed row is often mostly the same as before: the busy row's shimmer
// moves a few cells, a clock ticks, a pane scrolls beside an unchanged
// conversation. Rewriting only the cells that changed keeps frames small on
// slow links such as SSH from a phone. Rows are split into cells, each with
// the colors and attributes it is drawn in, so a rewrite can start in the
// middle of a row with the right style.

// chatCellStyle is the graphic rendition a cell is drawn in.
type chatCellStyle struct {
	fg, bg string // SGR parameters, such as "38;2;1;2;3"; "" is the default
	attrs  uint16 // bit n set for SGR attribute n (1 bold, 3 italic, …)
}

type chatCell struct {
	text   string
	start  int // byte offset of text in the row
	width  int
	simple bool // one rune one column wide, which terminals agree on
	style  chatCellStyle
}

// sgr returns the sequence that sets style from any previous state.
func (s chatCellStyle) sgr() string {
	var b strings.Builder
	b.WriteString("\x1b[0")
	for n := 1; n <= 9; n++ {
		if s.attrs&(1<<n) != 0 {
			b.WriteString(";" + strconv.Itoa(n))
		}
	}
	if s.fg != "" {
		b.WriteString(";" + s.fg)
	}
	if s.bg != "" {
		b.WriteString(";" + s.bg)
	}
	b.WriteString("m")
	return b.String()
}

// chatSGRFields walks the ";"-separated parameters of an SGR sequence.
type chatSGRFields struct {
	params string
	pos    int // start of the next field; past the end when done
}

func (f *chatSGRFields) next() (field string, start int, ok bool) {
	if f.pos > len(f.params) {
		return "", 0, false
	}
	start = f.pos
	if end := strings.IndexByte(f.params[start:], ';'); end >= 0 {
		f.pos = start + end + 1
		return f.params[start : start+end], start, true
	}
	f.pos = len(f.params) + 1
	return f.params[start:], start, true
}

// apply updates the style with one SGR sequence's parameters, and reports
// false for parameters it does not know.
func (s *chatCellStyle) apply(params string) bool {
	if params == "" {
		*s = chatCellStyle{}
		return true
	}
	fields := chatSGRFields{params: params}
	for {
		field, start, ok := fields.next()
		if !ok {
			return true
		}
		n, err := strconv.Atoi(field)
		if err != nil || n < 0 {
			return false
		}
		switch {
		case n == 0:
			*s = chatCellStyle{}
		case n >= 1 && n <= 9 && n != 6:
			s.attrs |= 1 << n
		case n == 22:
			s.attrs &^= 1<<1 | 1<<2
		case n >= 23 && n <= 29 && n != 26:
			s.attrs &^= 1 << (n - 20)
		case n >= 30 && n <= 37 || n >= 90 && n <= 97:
			s.fg = field
		case n == 39:
			s.fg = ""
		case n >= 40 && n <= 47 || n >= 100 && n <= 107:
			s.bg = field
		case n == 49:
			s.bg = ""
		case n == 38 || n == 48:
			// "38;5;n" or "38;2;r;g;b": the color spans its fields.
			mode, _, _ := fields.next()
			count := map[string]int{"5": 1, "2": 3}[mode]
			if count == 0 {
				return false
			}
			end := 0
			for range count {
				value, at, ok := fields.next()
				if _, err := strconv.Atoi(value); !ok || err != nil {
					return false
				}
				end = at + len(value)
			}
			if n == 38 {
				s.fg = params[start:end]
			} else {
				s.bg = params[start:end]
			}
		default:
			return false
		}
	}
}

// parseChatRow splits a painted row into cells, appending to cells. It
// reports false when the row holds escape sequences other than colors and
// attributes, or control characters, which only a full rewrite handles.
func parseChatRow(row string, cells []chatCell) ([]chatCell, bool) {
	var style chatCellStyle
	state := -1
	for i := 0; i < len(row); {
		c := row[i]
		if c == 0x1b {
			if i+1 >= len(row) || row[i+1] != '[' {
				return cells, false
			}
			end := i + 2
			for end < len(row) && (row[end] >= '0' && row[end] <= '9' || row[end] == ';') {
				end++
			}
			if end >= len(row) || row[end] != 'm' || !style.apply(row[i+2:end]) {
				return cells, false
			}
			i, state = end+1, -1
			continue
		}
		if c < 0x20 || c == 0x7f {
			return cells, false
		}
		if c < 0x80 && (i+1 == len(row) || row[i+1] < 0x80) {
			cells = append(cells, chatCell{text: row[i : i+1], start: i, width: 1, simple: true, style: style})
			i, state = i+1, -1
			continue
		}
		end := strings.IndexByte(row[i:], 0x1b)
		if end < 0 {
			end = len(row)
		} else {
			end += i
		}
		cluster, _, width, next := uniseg.FirstGraphemeClusterInString(row[i:end], state)
		if cluster == "" {
			return cells, false
		}
		simple := width == 1 && utf8.RuneCountInString(cluster) == 1
		cells = append(cells, chatCell{text: cluster, start: i, width: width, simple: simple, style: style})
		i, state = i+len(cluster), next
	}
	return cells, true
}

func (a chatCell) same(b chatCell) bool {
	return a.text == b.text && a.width == b.width && a.style == b.style
}

// chatRowChange returns what rewrites row index from old to row: the
// changed cells only when that is safe and shorter, else the whole row.
// It returns "" when the row looks the same as before.
func (s *chatScreenState) chatRowChange(index int, old, row string) string {
	full := "\x1b[" + strconv.Itoa(index+1) + ";1H" + row
	if !chatRowMostlySame(old, row) {
		return full // not worth splitting into cells
	}
	var okOld, okNew bool
	s.oldCells, okOld = parseChatRow(old, s.oldCells[:0])
	s.newCells, okNew = parseChatRow(row, s.newCells[:0])
	if !okOld || !okNew {
		return full
	}
	before, after := s.oldCells, s.newCells
	first, column := 0, 0
	for first < len(before) && first < len(after) && before[first].same(after[first]) && after[first].simple {
		column += after[first].width
		first++
	}
	if first == len(after) {
		// The row's cells are unchanged; any old cells past its end stay,
		// as they would after a full rewrite.
		return ""
	}
	last := chatChangedTail(before, after, first)
	styled := strings.IndexByte(old, 0x1b) >= 0 || strings.IndexByte(row, 0x1b) >= 0
	var b strings.Builder
	b.WriteString("\x1b[" + strconv.Itoa(index+1) + ";" + strconv.Itoa(column+1) + "H")
	if styled {
		b.WriteString(after[first].style.sgr())
	}
	end := after[last].start + len(after[last].text)
	if last == len(after)-1 {
		end = len(row) // keep the row's closing sequences
	}
	b.WriteString(row[after[first].start:end])
	if styled && end < len(row) {
		b.WriteString("\x1b[0m")
	}
	if b.Len() >= len(full) {
		return full
	}
	return b.String()
}

// chatChangedTail returns the last cell of after to write. The unchanged
// end of a row stays where it is when both rows are as wide and every cell
// in between is one terminals agree on the width of.
func chatChangedTail(before, after []chatCell, first int) int {
	last, o := len(after)-1, len(before)-1
	if chatCellsWidth(before) != chatCellsWidth(after) {
		return last
	}
	for last > first && o > first && before[o].same(after[last]) {
		last, o = last-1, o-1
	}
	for _, cells := range [][]chatCell{before[first : o+1], after[first : last+1]} {
		for _, cell := range cells {
			if !cell.simple {
				return len(after) - 1
			}
		}
	}
	return last
}

// chatRowMostlySame reports whether the bytes two rows share at their start
// and end make up at least half the new row, so a partial rewrite could save
// enough to be worth working out.
func chatRowMostlySame(old, row string) bool {
	limit := min(len(old), len(row))
	prefix := 0
	for prefix < limit && old[prefix] == row[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < limit-prefix && old[len(old)-1-suffix] == row[len(row)-1-suffix] {
		suffix++
	}
	return prefix+suffix >= max(48, len(row)/2)
}

func chatCellsWidth(cells []chatCell) int {
	width := 0
	for _, cell := range cells {
		width += cell.width
	}
	return width
}
