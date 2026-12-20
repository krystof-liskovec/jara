package tui

import (
	"image/color"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"
	"krystof.liskovec/jara/internal/textutil"
)

// Item is one row: an icon, a title, a dimmer detail line and a badge on
// the right, such as where a conversation runs.
type Item struct {
	Icon   string
	Title  string
	Detail string
	Badge  string
	Tone   Tone // colors the icon and badge
	// Ask makes choosing the row ask a question first, such as where to
	// run it; Choice.Option says which answer was chosen.
	Ask        *Question
	hint       string // a key that opens the row, shown faintly beside it
	always     bool   // listed whatever is typed to search, as the search-everything entry
	detailTone Tone   // colors the detail as a state line, such as a project's in the sidebar
}

// Question is asked in the launcher's right pane before a row opens. Esc
// cancels it; Enter chooses the selected option.
type Question struct {
	Prompt  string
	Options []Item
}

func width(s string) int { return uniseg.StringWidth(s) }

func fit(s string, cells int) string { return textutil.FitText(s, cells) }

func pad(s string, cells int) string {
	if gap := cells - lipgloss.Width(s); gap > 0 {
		return s + strings.Repeat(" ", gap)
	}
	return s
}

// line builds one row of styled segments, all on the same background, padded
// to cells.
type line struct {
	bg    color.Color
	b     strings.Builder
	cells int
}

func (l *line) add(style lipgloss.Style, s string) {
	if s == "" {
		return
	}
	if l.bg != nil {
		style = style.Background(l.bg)
	}
	l.b.WriteString(style.Render(s))
	l.cells += width(s)
}

func (l *line) finish(cells int) string {
	if gap := cells - l.cells; gap > 0 {
		l.add(lipgloss.NewStyle(), strings.Repeat(" ", gap))
	}
	return l.b.String()
}

// renderItem draws an item in cells columns: one line, or two with its
// detail when roomy. A selected item gets an accent bar and a surface; in an
// unfocused pane the bar is faint.
func renderItem(t Theme, it Item, cells int, selected, focused, roomy bool) []string {
	lines := renderItemLines(t, it, cells-1, selected, focused, roomy)
	for i := range lines {
		lines[i] += " " // a margin before the border
	}
	return lines
}

func renderItemLines(t Theme, it Item, cells int, selected, focused, roomy bool) []string {
	var bg color.Color
	bar := " "
	barStyle := t.accent()
	if selected {
		bg, bar = t.Selection, "▌"
		if !focused {
			barStyle = t.faint()
		}
	}
	icon := it.Icon
	if icon == "" {
		icon = "›"
	}
	badge := ""
	if it.Badge != "" {
		badge = fit(it.Badge, max(8, cells/3))
	}
	titleCells := cells - 5 - width(badge)
	if badge != "" {
		titleCells -= 2
	}
	first := &line{bg: bg}
	first.add(barStyle, bar)
	hint := " "
	if it.hint != "" {
		hint = it.hint
	}
	first.add(t.faint(), hint+" ")
	first.add(t.fg(t.tone(it.Tone)), icon+" ")
	titleStyle := t.text()
	if selected && focused {
		titleStyle = titleStyle.Bold(true)
	}
	title := fit(it.Title, max(1, titleCells))
	first.add(titleStyle, title)
	if badge != "" {
		first.add(lipgloss.NewStyle(), strings.Repeat(" ", max(2, cells-first.cells-width(badge))))
		first.add(t.fg(t.tone(it.Tone)), badge)
	}
	lines := []string{first.finish(cells)}
	if roomy {
		second := &line{bg: bg}
		second.add(barStyle, bar)
		detail := fit(it.Detail, max(1, cells-5))
		if it.detailTone == ToneNone {
			second.add(t.muted(), "    "+detail)
		} else {
			stateLine(t, second, detail, it.detailTone)
		}
		lines = append(lines, second.finish(cells))
	}
	return lines
}

// stateLine adds detail as a state: its leading mark, such as ● or ○, in
// tone, and the words muted, or in tone too when they ask for attention
// (working, away).
func stateLine(t Theme, l *line, detail string, tone Tone) {
	l.add(t.faint(), "    ")
	words := t.muted()
	if tone == ToneBusy || tone == ToneWarn {
		words = t.fg(t.tone(tone))
	}
	if mark, rest, ok := strings.Cut(detail, " "); ok && width(mark) == 1 && !strings.ContainsFunc(mark, unicode.IsLetter) {
		l.add(t.fg(t.tone(tone)), mark+" ")
		detail = rest
	}
	l.add(words, detail)
}

// frame draws a rounded box of cells×rows with title set into its top border
// and footer set into its bottom one.
func frame(t Theme, title, footer string, body []string, cells, rows int) string {
	inner := cells - 2
	top := t.border().Render("╭─ ") + title + t.border().Render(" ")
	if rest := cells - lipgloss.Width(top) - 1; rest > 0 {
		top += t.border().Render(strings.Repeat("─", rest))
	}
	top += t.border().Render("╮")
	out := []string{top}
	side := t.border().Render("│")
	for i := 0; i < rows-2; i++ {
		content := ""
		if i < len(body) {
			content = body[i]
		}
		out = append(out, side+pad(content, inner)+side)
	}
	bottom := t.border().Render("╰─ ") + footer + t.border().Render(" ")
	if rest := cells - lipgloss.Width(bottom) - 1; rest > 0 {
		bottom += t.border().Render(strings.Repeat("─", rest))
	}
	bottom += t.border().Render("╯")
	return strings.Join(append(out, bottom), "\n")
}

// keys renders shortcut hints, keys accented and descriptions muted, keeping
// as many as fit in cells.
func keys(t Theme, cells int, pairs ...string) string {
	var parts []string
	used := 0
	for i := 0; i+1 < len(pairs); i += 2 {
		cost := width(pairs[i]) + 1 + width(pairs[i+1]) + 2
		if used+cost > cells {
			break
		}
		parts = append(parts, t.accent().Render(pairs[i])+" "+t.muted().Render(pairs[i+1]))
		used += cost
	}
	return strings.Join(parts, "  ")
}

// window returns the first index to show so that selected stays visible in
// a list of count entries with room for visible of them.
func window(selected, count, visible, first int) int {
	if visible <= 0 || count <= visible {
		return 0
	}
	if selected < first {
		first = selected
	}
	if selected >= first+visible {
		first = selected - visible + 1
	}
	return max(0, min(first, count-visible))
}

// searchLine renders the filter field.
func searchLine(t Theme, filter string, active bool, cells int) string {
	l := &line{}
	if !active && filter == "" {
		l.add(t.faint(), " / ")
		l.add(t.faint(), "search")
		return l.finish(cells)
	}
	l.add(t.accent(), " / ")
	l.add(t.text(), fit(filter, max(1, cells-5)))
	if active {
		l.add(t.accent(), "▏")
	}
	return l.finish(cells)
}

// matches lists the indices of items whose text contains filter.
func matches(items []Item, filter string) []int {
	out := make([]int, 0, len(items))
	for i, it := range items {
		if it.always || Matches(it.Title+" "+it.Detail+" "+it.Badge, filter) {
			out = append(out, i)
		}
	}
	return out
}

// Matches reports whether a menu row's text matches what was typed to
// search it: the typed text, trimmed, anywhere in it, ignoring case. Every
// Jara menu searches this way, the conversation's own menus included.
func Matches(text, filter string) bool {
	needle := strings.ToLower(strings.TrimSpace(filter))
	return needle == "" || strings.Contains(strings.ToLower(text), needle)
}
