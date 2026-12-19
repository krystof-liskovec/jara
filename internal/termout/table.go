package termout

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Style is a look for a piece of text.
type Style string

// The styles Paint takes.
const (
	Bold   Style = bold
	Dim    Style = dim
	Red    Style = red
	Green  Style = green
	Yellow Style = yellow
	Cyan   Style = cyan
)

// Paint returns text in style when the printer prints in color.
func (p *Printer) Paint(style Style, text string) string { return p.paint(string(style), text) }

// Table prints rows in aligned columns two spaces apart, as tabwriter
// would, under a bold header. Cells may be painted: their color takes no
// room.
type Table struct {
	p      *Printer
	header []string
	rows   [][]string
}

// Table starts a table with these column titles.
func (p *Printer) Table(header ...string) *Table { return &Table{p: p, header: header} }

// Row adds a row.
func (t *Table) Row(cells ...string) { t.rows = append(t.rows, cells) }

// Flush prints the table.
func (t *Table) Flush() {
	var widths []int
	for _, row := range append([][]string{t.header}, t.rows...) {
		for i, cell := range row {
			if i >= len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], width(cell))
		}
	}
	t.line(t.header, true, widths)
	for _, row := range t.rows {
		t.line(row, false, widths)
	}
}

func (t *Table) line(cells []string, header bool, widths []int) {
	var b strings.Builder
	for i, cell := range cells {
		text := cell
		if header {
			text = t.p.paint(bold, cell)
		}
		b.WriteString(text)
		if i < len(cells)-1 {
			b.WriteString(strings.Repeat(" ", widths[i]-width(cell)+2))
		}
	}
	fmt.Fprintln(t.p.w, strings.TrimRight(b.String(), " "))
}

var escapes = regexp.MustCompile("\x1b\\[[0-9;]*m")

// width is how many columns text takes on a terminal.
func width(text string) int { return utf8.RuneCountInString(escapes.ReplaceAllString(text, "")) }
