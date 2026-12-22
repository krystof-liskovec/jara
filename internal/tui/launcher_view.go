package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// bodyRows is the height inside the frame.
func (m launcherModel) bodyRows() int {
	return max(1, m.height-2-m.noticeRows())
}

// notice is the notice's lines, wrapped so a phone shows all of an error;
// on a small screen it takes a third at most.
func (m launcherModel) notice() []string {
	if m.data.Notice == "" {
		return nil
	}
	text, cells := strings.Join(strings.Fields(m.data.Notice), " "), m.width-2
	most := max(1, min(6, m.height/3))
	lines := wrap(lipgloss.NewStyle(), text, cells)
	if len(lines) > most {
		rest := strings.TrimSpace(strings.Join(lines[most-1:], ""))
		lines = append(lines[:most-1], " "+fit(rest, cells-2))
	}
	for i, line := range lines {
		lines[i] = m.theme.fg(m.theme.Warn).Render(line)
	}
	return lines
}

// noticeRows is how many rows the notice takes, with the blank one below.
func (m launcherModel) noticeRows() int {
	if lines := m.notice(); len(lines) > 0 {
		return len(lines) + 1
	}
	return 0
}

// askCapacity is how many of a question's answers fit below its project's
// header and prompt, keeping a line for "more below".
func (m launcherModel) askCapacity(cells int) int {
	if m.ask == nil {
		return 1
	}
	header := 4 + len(wrap(m.theme.text(), m.ask.Prompt, cells)) + 1 // blank, title, status, blank; prompt, blank
	if m.narrow() {
		header++ // ‹ back
	}
	if m.project >= 0 && m.data.Projects[m.project].Detail != "" {
		header++
	}
	per := 0
	for _, it := range m.answers.items {
		per = max(per, len(renderItemLines(m.theme, it, cells-1, false, true, m.askRoomy())))
	}
	if m.rowLines() == 3 {
		per++
	}
	return max(1, (m.bodyRows()-header-1)/max(1, per))
}

// askRoomy reports whether answers take a second line, for their details:
// only when the screen has room and some answer has one.
func (m launcherModel) askRoomy() bool {
	if m.rowLines() < 2 {
		return false
	}
	for _, it := range m.answers.items {
		if it.Detail != "" {
			return true
		}
	}
	return false
}

// sidebarRows is how many sidebar lines fit, for paging.
func (m launcherModel) sidebarRows() int { return max(1, m.bodyRows()-4) }

// rowLines is how many lines each project row takes: two, with its detail,
// when there is room, and a gap between rows on tall screens.
func (m launcherModel) rowLines() int {
	switch rows := m.bodyRows(); {
	case rows >= 28:
		return 3
	case rows >= 16:
		return 2
	}
	return 1
}

func (m launcherModel) rowCapacity() int {
	header := 5
	if m.rows.searching || m.rows.filter != "" {
		header++
	}
	return max(1, (m.bodyRows()-header)/m.rowLines())
}

func (m launcherModel) widths() (side, main int) {
	inner := m.width - 2
	if m.narrow() {
		return inner, inner
	}
	side = max(24, min(38, inner*3/10))
	return side, inner - side - 1
}

func (m launcherModel) View() tea.View {
	t := m.theme
	sideCells, mainCells := m.widths()
	var body []string
	if notice := m.notice(); len(notice) > 0 {
		body = append(append(body, notice...), "")
	}
	switch {
	case m.narrow() && m.focus == sidebarPane:
		lines, _ := m.sidebar(sideCells)
		body = append(body, lines...)
	case m.narrow():
		lines, _ := m.main(mainCells)
		body = append(body, lines...)
	default:
		left, _ := m.sidebar(sideCells)
		right, _ := m.main(mainCells)
		divider := t.border().Render("│")
		for i := 0; i < m.bodyRows(); i++ {
			l, r := "", ""
			if i < len(left) {
				l = left[i]
			}
			if i < len(right) {
				r = right[i]
			}
			body = append(body, pad(l, sideCells)+divider+r)
		}
	}
	title := t.accent().Bold(true).Render("jara")
	if m.data.Host != "" {
		title += t.faint().Render(" · ") + t.muted().Render(fit(m.data.Host, 32))
	}
	return m.view(frame(t, title, m.footer(), body, m.width, m.height))
}

func (m launcherModel) footer() string { return keys(m.theme, m.width-8, m.footerKeys()...) }

// footerKeys are the shortcut hints of the focused pane, as key and
// description pairs; tapping one presses its key.
func (m launcherModel) footerKeys() []string {
	switch m.focus {
	case askPane:
		return []string{"↑↓", "choose", "⏎", "confirm", "esc", "cancel"}
	case rowsPane:
		return []string{"↑↓", "move", "⏎", "open", "esc", "back", "type", "search", "^r", "refresh"}
	}
	return []string{"↑↓", "move", "⏎", "open", "type", "search", "^r", "refresh", "esc", "quit"}
}

// sidebar renders the projects and More entries, keeping the selection in
// view, and what tapping each line does.
func (m launcherModel) sidebar(cells int) ([]string, []hit) {
	t := m.theme
	focused := m.focus == sidebarPane
	lines := []string{""}
	if m.side.searching || m.side.filter != "" {
		lines = append(lines, searchLine(t, m.side.filter, m.side.searching, cells), "")
	}
	var hits []hit
	mark := func(h hit) {
		for len(hits) < len(lines) {
			hits = append(hits, h)
		}
	}
	selectedLine := 0
	section := ""
	for i, index := range m.side.visible {
		name := "MORE"
		if index < len(m.data.Projects) {
			if name = m.data.Projects[index].Section; name == "" {
				name = "PROJECTS"
			}
		}
		if name != section {
			if section != "" {
				lines = append(lines, "")
			}
			lines = append(lines, t.label().Render(" "+name))
			section = name
		}
		mark(hit{})
		if i == m.side.selected {
			selectedLine = len(lines)
		}
		selected := i == m.side.selected || !focused && index == m.project
		it, roomy := m.sideItem(index)
		lines = append(lines, renderItem(t, it, cells, selected, focused && i == m.side.selected, roomy)...)
		mark(hit{kind: hitSide, index: i})
	}
	mark(hit{})
	if !m.hasProjects() && m.side.filter == "" {
		lines = append([]string{lines[0], t.muted().Render(" " + fit("No projects on this host yet", cells-2)),
			t.faint().Render(" " + fit("From a computer: jara --remote NAME", cells-2)), ""}, lines[1:]...)
		hits = append(make([]hit, 3), hits...)
		selectedLine += 3
	}
	if len(m.side.visible) == 0 && m.side.filter != "" {
		lines = append(lines, t.muted().Render(" Nothing matches"))
	}
	mark(hit{})
	if visible := m.bodyRows(); len(lines) > visible && selectedLine >= visible {
		lines, hits = lines[selectedLine-visible+1:], hits[selectedLine-visible+1:]
	}
	return lines, hits
}

// sideItem is sidebar entry index as drawn: a project shows its state on a
// second line when the screen is tall enough, so a phone tells at a glance
// whether its agent is working.
func (m launcherModel) sideItem(index int) (Item, bool) {
	it := m.side.items[index]
	if index == m.searchIndex() && m.side.filter != "" {
		it.Title, it.Detail = "Search all conversations", "for “"+m.side.filter+"”, in titles and what was said"
		return it, m.rowLines() >= 2
	}
	if index >= len(m.data.Projects) || m.rowLines() < 2 {
		return it, false
	}
	p := m.data.Projects[index]
	brief := p.Brief
	if brief == "" {
		brief = p.Status
	}
	if brief == "" {
		brief = "not running"
	}
	it.Detail, it.Badge, it.detailTone = brief, "", p.StatusTone
	if it.detailTone == ToneNone {
		it.detailTone = ToneMuted
	}
	return it, true
}

// main renders the selected project: its name, where it runs, and its rows;
// or, after choosing a new conversation, where to run it.
func (m launcherModel) main(cells int) ([]string, []hit) {
	lines, hits := m.mainLines(cells)
	for len(hits) < len(lines) {
		hits = append(hits, hit{})
	}
	return lines, hits
}

// mainLines renders main's lines and what tapping each one does.
func (m launcherModel) mainLines(cells int) ([]string, []hit) {
	t := m.theme
	if m.project < 0 {
		return []string{"", t.muted().Render(" Choose a project on the left")}, nil
	}
	p := m.data.Projects[m.project]
	lines := []string{""}
	var hits []hit
	mark := func(h hit) {
		for len(hits) < len(lines) {
			hits = append(hits, h)
		}
	}
	if m.narrow() {
		mark(hit{})
		lines = append(lines, t.faint().Render(" ‹ back"))
		mark(hit{kind: hitBack})
	}
	lines = append(lines, " "+t.title().Render(fit(p.Title, cells-2)))
	status := p.Status
	if status == "" {
		status = "not running"
	}
	lines = append(lines, " "+t.fg(t.tone(p.StatusTone)).Render(fit(status, cells-2)))
	if p.Detail != "" {
		lines = append(lines, " "+t.muted().Render(fit(p.Detail, cells-2)))
	}
	lines = append(lines, "")
	if m.focus == askPane && m.ask != nil {
		lines = append(append(lines, wrap(t.text(), m.ask.Prompt, cells)...), "")
		// As many answers as fit, scrolled to keep the selected one on
		// screen: a phone shows only a few.
		roomy, gap := m.askRoomy(), m.rowLines() == 3
		end := min(len(m.answers.visible), m.answers.first+m.askCapacity(cells))
		for i := m.answers.first; i < end; i++ {
			mark(hit{})
			lines = append(lines, renderItem(t, m.answers.items[m.answers.visible[i]], cells, i == m.answers.selected, true, roomy)...)
			mark(hit{kind: hitOption, index: i})
			if gap {
				lines = append(lines, "")
			}
		}
		if end < len(m.answers.visible) {
			lines = append(lines, t.faint().Render(" "+strings.Repeat("·", 3)+" more below"))
		}
		return lines, hits
	}
	if m.rows.searching || m.rows.filter != "" {
		lines = append(lines, searchLine(t, m.rows.filter, m.rows.searching, cells))
	}
	if len(m.rows.visible) == 0 {
		message := " No conversations yet"
		if p.Empty != "" {
			return append(lines, wrap(t.muted(), p.Empty, cells)...), hits
		}
		if m.rows.filter != "" {
			message = " Nothing matches; Esc clears the search"
		}
		return append(lines, t.muted().Render(message)), hits
	}
	focused, per := m.focus == rowsPane, m.rowLines()
	end := min(len(m.rows.visible), m.rows.first+m.rowCapacity())
	for i := m.rows.first; i < end; i++ {
		mark(hit{})
		lines = append(lines, renderItem(t, m.rows.items[m.rows.visible[i]], cells, focused && i == m.rows.selected, focused, per >= 2)...)
		mark(hit{kind: hitRow, index: i})
		if per == 3 {
			lines = append(lines, "")
		}
	}
	if end < len(m.rows.visible) {
		lines = append(lines, t.faint().Render(" "+strings.Repeat("·", 3)+" more below"))
	}
	return lines, hits
}

// hasProjects reports whether any sidebar entry is a project rather than a
// device.
func (m launcherModel) hasProjects() bool {
	for _, p := range m.data.Projects {
		if p.Section == "" {
			return true
		}
	}
	return false
}

// wrap renders text in style as lines of at most cells columns, breaking
// between words.
func wrap(style lipgloss.Style, text string, cells int) []string {
	var lines []string
	current := ""
	for _, word := range strings.Fields(text) {
		if current != "" && width(current)+1+width(word) > cells-2 {
			lines = append(lines, style.Render(" "+fit(current, cells-2)))
			current = ""
		}
		if current != "" {
			current += " "
		}
		current += word
	}
	if current != "" {
		lines = append(lines, style.Render(" "+fit(current, cells-2)))
	}
	return lines
}
