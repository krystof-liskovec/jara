package tui

import (
	"errors"
	"io"

	tea "charm.land/bubbletea/v2"
)

// Launcher is the home screen on a host: projects in a sidebar, the selected
// project's conversations beside them, and where each one runs.
type Launcher struct {
	Host     string // named in the title
	Projects []Project
	More     []Item // sidebar entries below the projects: devices, hosts, tools
	// Selection to start on, as a previous Choice left it: an index into the
	// sidebar (projects, then More) and a row of that project.
	Side, Row int
	FocusRows bool
	Notice    string // one line shown above everything, such as an error
}

// Project is one sidebar entry and the rows it opens.
type Project struct {
	Item              // its sidebar row; Badge says where it runs
	Status     string // the header's status line, such as "runs on desktop · working"
	StatusTone Tone
	Rows       []Item // starting something new first, then conversations
	// Places are where a new conversation may run, the default first. A
	// row with AskPlace asks among them when there is more than one.
	Places []Item
	NewRow int // the row n starts; -1 when nothing can be started
}

// ChoiceKind says what a Choice selected.
type ChoiceKind int

const (
	ChoseRow     ChoiceKind = iota // Project's Row, run at Place
	ChoseMore                      // More entry
	ChoseRefresh                   // reload and show the launcher again
)

// Choice is what the launcher returns.
type Choice struct {
	Kind               ChoiceKind
	Project, Row, More int
	Place              int // index into the project's Places; 0 without a question
	Side               int // the sidebar selection, to start there next time
}

type pane int

const (
	sidebarPane pane = iota
	rowsPane
	placePane
)

type launcherModel struct {
	screen
	data    Launcher
	focus   pane
	side    list // projects, then More entries
	rows    list // the selected project's rows
	places  list
	project int // the project whose rows are shown
	choice  Choice
	err     error
}

func newLauncher(data Launcher, o Options) launcherModel {
	var side []Item
	for _, p := range data.Projects {
		side = append(side, p.Item)
	}
	side = append(side, data.More...)
	m := launcherModel{screen: newScreen(o), data: data, side: newList(side, data.Side), project: -1}
	m.showProject()
	if data.FocusRows && m.project >= 0 && m.side.current() == m.project {
		m.focus = rowsPane
		m.rows = newList(m.data.Projects[m.project].Rows, data.Row)
	}
	return m
}

// showProject shows the rows of the project selected in the sidebar, or
// keeps the last one while a More entry is selected.
func (m *launcherModel) showProject() {
	index := m.side.current()
	if index < 0 || index >= len(m.data.Projects) {
		if len(m.data.Projects) == 0 {
			m.project = -1
		}
		return
	}
	if index != m.project || m.rows.items == nil {
		m.project = index
		m.rows = newList(m.data.Projects[index].Rows, 0)
	}
}

func (m launcherModel) Init() tea.Cmd { return m.screen.init() }

// narrow shows one pane at a time, as on a phone.
func (m launcherModel) narrow() bool { return m.width < 76 }

func (m launcherModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.screen.update(msg) {
		return m, nil
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	if quitKey(key) {
		m.err = ErrQuit
		return m, tea.Quit
	}
	var done bool
	switch m.focus {
	case sidebarPane:
		done = m.sidebarKey(key)
	case rowsPane:
		done = m.rowsKey(key)
	case placePane:
		done = m.placeKey(key)
	}
	m.side.first = window(m.side.selected, len(m.side.visible), m.sidebarRows(), m.side.first)
	m.rows.first = window(m.rows.selected, len(m.rows.visible), m.rowCapacity(), m.rows.first)
	if done {
		m.choice.Side = m.side.current()
		return m, tea.Quit
	}
	return m, nil
}

func (m *launcherModel) sidebarKey(key tea.KeyPressMsg) bool {
	if !m.side.searching && key.String() == "r" {
		m.choice = Choice{Kind: ChoseRefresh, Project: m.project, Row: -1, More: -1}
		return true
	}
	if !m.side.searching && key.String() == "n" && m.project >= 0 && m.data.Projects[m.project].NewRow >= 0 {
		return m.openRow(m.data.Projects[m.project].NewRow)
	}
	used, open := m.side.key(key, m.sidebarRows())
	if used && !open {
		m.showProject()
		return false
	}
	switch key.String() {
	case "enter", "right", "l", "tab":
		index := m.side.current()
		if index < 0 {
			return false
		}
		if index >= len(m.data.Projects) {
			if key.String() == "tab" {
				return false
			}
			m.choice = Choice{Kind: ChoseMore, More: index - len(m.data.Projects), Project: m.project, Row: -1}
			return true
		}
		m.showProject()
		m.focus = rowsPane
	case "esc", "q", "left", "h", "backspace":
		m.err = io.EOF
		return true
	}
	return false
}

func (m *launcherModel) rowsKey(key tea.KeyPressMsg) bool {
	if m.project < 0 {
		m.focus = sidebarPane
		return false
	}
	if !m.rows.searching {
		switch key.String() {
		case "r":
			m.choice = Choice{Kind: ChoseRefresh, Project: m.project, Row: m.rows.current(), More: -1}
			return true
		case "n":
			if row := m.data.Projects[m.project].NewRow; row >= 0 {
				return m.openRow(row)
			}
		}
	}
	used, open := m.rows.key(key, m.rowCapacity())
	if open || !used && (key.String() == "right" || key.String() == "l") {
		return m.openRow(m.rows.current())
	}
	if used {
		return false
	}
	switch key.String() {
	case "esc", "left", "h", "backspace", "tab", "shift+tab", "q":
		m.focus = sidebarPane
	}
	return false
}

// openRow chooses row, first asking where to run it when that is open.
func (m *launcherModel) openRow(row int) bool {
	p := m.data.Projects[m.project]
	if row < 0 || row >= len(p.Rows) {
		return false
	}
	m.choice = Choice{Kind: ChoseRow, Project: m.project, Row: row, More: -1}
	if p.Rows[row].AskPlace && len(p.Places) > 1 {
		m.places = newList(p.Places, 0)
		m.focus = placePane
		return false
	}
	return true
}

func (m *launcherModel) placeKey(key tea.KeyPressMsg) bool {
	used, open := m.places.key(key, len(m.places.items))
	if open || !used && (key.String() == "right" || key.String() == "l") {
		if place := m.places.current(); place >= 0 {
			m.choice.Place = place
			return true
		}
		return false
	}
	if !used {
		switch key.String() {
		case "esc", "left", "h", "backspace", "q":
			m.focus = rowsPane
		}
	}
	return false
}

// Launch shows the launcher and returns what was chosen. Esc on the
// sidebar returns io.EOF, Ctrl-C ErrQuit.
func Launch(data Launcher, o Options) (Choice, error) {
	final, err := o.program(newLauncher(data, o)).Run()
	if errors.Is(err, tea.ErrInterrupted) {
		return Choice{}, ErrQuit
	}
	if err != nil {
		return Choice{}, err
	}
	result := final.(launcherModel)
	if result.err != nil {
		return Choice{}, result.err
	}
	return result.choice, nil
}
