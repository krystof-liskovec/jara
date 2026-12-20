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
	// SearchAll ends the sidebar with an entry that searches every
	// conversation for what was typed: Choice.Query, as ChoseSearch.
	SearchAll bool
}

// Project is one sidebar entry and the rows it opens: a project, or a
// device and its folders.
type Project struct {
	Item              // its sidebar row; Badge says where it runs
	Section    string // the sidebar heading it is listed under; PROJECTS when empty
	Status     string // the header's status line, such as "runs on desktop · working"
	StatusTone Tone
	// Brief is the state shown under the project in the sidebar, such as
	// "● desktop · working · 2m", in StatusTone; Status when empty.
	Brief string
	Rows  []Item // starting something new first, then conversations
	Empty string // shown instead of rows when there are none
}

// ChoiceKind says what a Choice selected.
type ChoiceKind int

const (
	ChoseRow     ChoiceKind = iota // Project's Row, with the Option its question chose
	ChoseMore                      // More entry
	ChoseRefresh                   // reload and show the launcher again
	ChoseSearch                    // search every conversation for Query
)

// Choice is what the launcher returns.
type Choice struct {
	Kind               ChoiceKind
	Project, Row, More int
	Option             int    // index into the row's Ask options; 0 without a question
	Side               int    // the sidebar selection, to start there next time
	Query              string // ChoseSearch: what to look for
}

type pane int

const (
	sidebarPane pane = iota
	rowsPane
	askPane
)

type launcherModel struct {
	screen
	data    Launcher
	focus   pane
	side    list      // projects, then More entries
	rows    list      // the selected project's rows
	ask     *Question // the question being asked in askPane
	answers list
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
	if data.SearchAll {
		side = append(side, Item{Icon: "⌕", Title: "Search all conversations", Detail: "type what to look for", Tone: ToneAccent, always: true})
	}
	m := launcherModel{screen: newScreen(o), data: data, side: newList(side, data.Side), project: -1}
	m.showProject()
	if data.FocusRows && m.project >= 0 && m.side.current() == m.project {
		m.focus = rowsPane
		m.rows = newList(m.data.Projects[m.project].Rows, data.Row)
	}
	return m
}

// searchIndex is the sidebar index of the search-everything entry, or -1.
func (m launcherModel) searchIndex() int {
	if !m.data.SearchAll {
		return -1
	}
	return len(m.data.Projects) + len(m.data.More)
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
	var done bool
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if quitKey(msg) {
			m.err = ErrQuit
			return m, tea.Quit
		}
		done = m.key(msg)
	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft {
			return m, nil
		}
		key, tapped := m.click(msg.X, msg.Y)
		if key != nil {
			return m.Update(*key)
		}
		done = tapped
	case tea.MouseWheelMsg:
		m.wheel(msg.X, msg.Button)
	default:
		return m, nil
	}
	m.side.first = window(m.side.selected, len(m.side.visible), m.sidebarRows(), m.side.first)
	m.rows.first = window(m.rows.selected, len(m.rows.visible), m.rowCapacity(), m.rows.first)
	if _, mainCells := m.widths(); m.focus == askPane {
		m.answers.first = window(m.answers.selected, len(m.answers.visible), m.askCapacity(mainCells), m.answers.first)
	}
	if done {
		m.choice.Side = m.side.current()
		return m, tea.Quit
	}
	return m, nil
}

// key handles a key in the focused pane; it reports whether the launcher is
// done.
func (m *launcherModel) key(key tea.KeyPressMsg) bool {
	switch m.focus {
	case sidebarPane:
		return m.sidebarKey(key)
	case rowsPane:
		return m.rowsKey(key)
	case askPane:
		return m.askKey(key)
	}
	return false
}

func (m *launcherModel) sidebarKey(key tea.KeyPressMsg) bool {
	if refreshKey(key) {
		m.choice = Choice{Kind: ChoseRefresh, Project: m.project, Row: -1, More: -1}
		return true
	}
	used, open := m.side.key(key, m.sidebarRows())
	if used && !open {
		m.showProject()
		return false
	}
	switch key.String() {
	case "enter", "right", "tab":
		index := m.side.current()
		if index < 0 {
			return false
		}
		if index == m.searchIndex() {
			if key.String() == "tab" {
				return false
			}
			if m.side.filter == "" {
				m.side.searching = true // type what to look for first
				return false
			}
			m.choice = Choice{Kind: ChoseSearch, Query: m.side.filter, Project: m.project, Row: -1, More: -1}
			return true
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
	case "esc", "left", "backspace":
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
	if refreshKey(key) {
		m.choice = Choice{Kind: ChoseRefresh, Project: m.project, Row: m.rows.current(), More: -1}
		return true
	}
	used, open := m.rows.key(key, m.rowCapacity())
	if open || !used && key.String() == "right" {
		return m.openRow(m.rows.current())
	}
	if used {
		return false
	}
	switch key.String() {
	case "esc", "left", "backspace", "tab", "shift+tab":
		m.focus = sidebarPane
	}
	return false
}

// refreshKey reports Ctrl-R or F5, which reload the launcher. Letters always
// search, so reloading has no letter; the host also lists a Refresh row.
func refreshKey(key tea.KeyPressMsg) bool {
	return key.String() == "ctrl+r" || key.String() == "f5"
}

// openRow chooses row, first asking its question when it has one.
func (m *launcherModel) openRow(row int) bool {
	p := m.data.Projects[m.project]
	if row < 0 || row >= len(p.Rows) {
		return false
	}
	m.choice = Choice{Kind: ChoseRow, Project: m.project, Row: row, More: -1}
	if ask := p.Rows[row].Ask; ask != nil && len(ask.Options) > 0 {
		m.ask, m.answers = ask, newList(ask.Options, 0)
		m.focus = askPane
		return false
	}
	return true
}

func (m *launcherModel) askKey(key tea.KeyPressMsg) bool {
	used, open := m.answers.key(key, len(m.answers.items))
	if open || !used && key.String() == "right" {
		if option := m.answers.current(); option >= 0 {
			m.choice.Option = option
			return true
		}
		return false
	}
	if !used {
		switch key.String() {
		case "esc", "left", "backspace":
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
