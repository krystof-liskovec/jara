package tui

import tea "charm.land/bubbletea/v2"

// Taps: on a phone over SSH the screen is touched, not typed on, so every
// menu maps a click to what its keys would do. Rows open, the "‹ back" line
// goes back, footer hints press their key, and the wheel moves the list.

type hitKind int

const (
	hitNone   hitKind = iota
	hitSide           // a sidebar entry; index into side.visible
	hitRow            // a project row; index into rows.visible
	hitOption         // a question's answer; index into answers.visible
	hitBack           // the "‹ back" line on a narrow screen
)

// hit is what tapping one line does.
type hit struct {
	kind  hitKind
	index int
}

// hintAt returns the key of the shortcut hint x cells into hints that keys
// drew in cells from pairs, or "".
func hintAt(pairs []string, cells, x int) string {
	used := 0
	for i := 0; i+1 < len(pairs); i += 2 {
		cost := width(pairs[i]) + 1 + width(pairs[i+1]) + 2
		if used+cost > cells {
			break
		}
		if x >= used && x < used+cost-2 {
			return pairs[i]
		}
		used += cost
	}
	return ""
}

// hintKey is the key press a tapped hint stands for, or nil for hints that
// describe keys rather than name one, such as ↑↓.
func hintKey(hint string) *tea.KeyPressMsg {
	var key tea.KeyPressMsg
	switch hint {
	case "⏎":
		key = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		key = tea.KeyPressMsg{Code: tea.KeyEscape}
	case "type":
		key = tea.KeyPressMsg{Code: '/', Text: "/"}
	case "^r":
		key = tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl}
	case "^c":
		key = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	case "^u":
		key = tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}
	default:
		return nil
	}
	return &key
}

// wheelStep is how far the wheel moves a list: one row a notch.
func wheelStep(button tea.MouseButton) int {
	switch button {
	case tea.MouseWheelUp:
		return -1
	case tea.MouseWheelDown:
		return 1
	}
	return 0
}

// click handles a tap at x, y: it returns the key a footer hint stands for,
// or does what tapping there means and reports whether the launcher is done.
func (m *launcherModel) click(x, y int) (*tea.KeyPressMsg, bool) {
	if y == m.height-1 {
		return hintKey(hintAt(m.footerKeys(), m.width-8, x-3)), false
	}
	h := m.hitAt(x, y)
	switch h.kind {
	case hitSide:
		m.focus, m.ask = sidebarPane, nil
		m.side.selected = h.index
		m.showProject()
		return nil, m.sidebarKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	case hitRow:
		m.focus, m.ask = rowsPane, nil
		m.rows.selected = h.index
		return nil, m.openRow(m.rows.current())
	case hitOption:
		m.answers.selected = h.index
		m.choice.Option = m.answers.current()
		return nil, m.choice.Option >= 0
	case hitBack:
		if m.focus == askPane {
			m.focus = rowsPane
		} else {
			m.focus = sidebarPane
		}
	}
	return nil, false
}

// hitAt finds what is drawn at x, y in the panes.
func (m launcherModel) hitAt(x, y int) hit {
	row := y - 1
	if m.data.Notice != "" {
		row -= 2
	}
	if row < 0 || row >= m.bodyRows() {
		return hit{}
	}
	sideCells, mainCells := m.widths()
	var hits []hit
	switch {
	case m.narrow() && m.focus == sidebarPane, !m.narrow() && x <= sideCells:
		_, hits = m.sidebar(sideCells)
	case m.narrow(), x > sideCells+1:
		_, hits = m.main(mainCells)
	}
	if row < len(hits) {
		return hits[row]
	}
	return hit{}
}

// wheel moves the list under the pointer.
func (m *launcherModel) wheel(x int, button tea.MouseButton) {
	step := wheelStep(button)
	sideCells, _ := m.widths()
	switch {
	case step == 0:
	case m.narrow() && m.focus == sidebarPane, !m.narrow() && x <= sideCells:
		if m.focus != sidebarPane && !m.narrow() {
			m.focus, m.ask = sidebarPane, nil
		}
		m.side.move(step)
		m.showProject()
	case m.focus == askPane:
		m.answers.move(step)
	case m.project >= 0:
		m.focus = rowsPane
		m.rows.move(step)
	}
}

// pickerTap handles a tap at x, y in the picker: a row opens, the search
// line starts a search, a footer hint presses its key.
func (m pickerModel) pickerTap(x, y int) (tea.Model, tea.Cmd) {
	cells := m.panelWidth()
	x -= (m.width - cells) / 2
	if y == m.height-1 {
		position := 0
		if len(m.list.visible) > m.rows() {
			position = width(m.position())
		}
		if key := hintKey(hintAt(m.footerKeys(), cells-2-6-position, x-3-position)); key != nil {
			return m.Update(*key)
		}
		return m, nil
	}
	row := y - 1
	if row == 1 {
		m.list.searching = true
		return m, nil
	}
	per := 1
	if m.roomy() {
		per = 3
	}
	if row < 3 || (row-3)%per == 2 {
		return m, nil
	}
	index := m.list.first + (row-3)/per
	if index < min(len(m.list.visible), m.list.first+m.rows()) {
		m.chosen = m.list.visible[index]
		return m, tea.Quit
	}
	return m, nil
}

// waitTap presses the footer hint tapped at x, y on the waiting screen.
func (m waitModel) waitTap(x, y int) (tea.Model, tea.Cmd) {
	cells, top, height := m.box()
	if y != top+height-1 {
		return m, nil
	}
	x -= (m.width - cells) / 2
	if key := hintKey(hintAt(waitKeys, cells-2-6, x-3)); key != nil {
		return m.Update(*key)
	}
	return m, nil
}
