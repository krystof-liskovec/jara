package tui

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"krystof.liskovec/jara/internal/theme"
)

// ErrQuit reports Ctrl-C: leave Jara's menus altogether. Going back (Esc, ←)
// returns io.EOF instead, so a caller can return to the previous level.
var ErrQuit = errors.New("quit")

// Options adjust where a full-screen menu reads and draws.
type Options struct {
	Input  io.Reader
	Output io.Writer
	// Width and Height start the layout before the terminal reports its
	// size; tests use them without a terminal.
	Width, Height int
}

func (o Options) program(model tea.Model) *tea.Program {
	var opts []tea.ProgramOption
	if o.Input != nil {
		opts = append(opts, tea.WithInput(o.Input))
	}
	if o.Output != nil {
		opts = append(opts, tea.WithOutput(o.Output))
	}
	if o.Width > 0 && o.Height > 0 {
		opts = append(opts, tea.WithWindowSize(o.Width, o.Height))
	}
	if theme.NoColor() {
		opts = append(opts, tea.WithColorProfile(colorprofile.Ascii))
	}
	return tea.NewProgram(model, opts...)
}

// screen holds what every full-screen menu shares: its size and palette.
type screen struct {
	theme         Theme
	forced        bool
	width, height int
}

func newScreen(o Options) screen {
	palette, forced := theme.Forced()
	s := screen{theme: newTheme(palette), forced: forced, width: 80, height: 24}
	if o.Width > 0 && o.Height > 0 {
		s.width, s.height = o.Width, o.Height
	}
	return s
}

func (s screen) init() tea.Cmd {
	if s.forced {
		return nil
	}
	return tea.RequestBackgroundColor
}

// update handles size and palette messages; it reports whether msg was one.
func (s *screen) update(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = msg.Width, msg.Height
		return true
	case tea.BackgroundColorMsg:
		if !s.forced {
			s.theme = backgroundTheme(msg.Color)
		}
		return true
	}
	return false
}

func (s screen) view(content string) tea.View {
	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion // taps on a phone
	return v
}

// panelWidth keeps lists at a readable width on wide terminals.
func (s screen) panelWidth() int { return min(s.width, 104) }

func (s screen) center(box string) string {
	return lipgloss.Place(s.width, s.height, lipgloss.Center, lipgloss.Top, box)
}

// list is a filterable, scrolling selection over items.
type list struct {
	items     []Item
	visible   []int
	selected  int // index into visible
	first     int
	filter    string
	searching bool
}

func newList(items []Item, initial int) list {
	l := list{items: items}
	l.refilter()
	l.selected = max(0, min(initial, len(l.visible)-1))
	return l
}

func (l *list) refilter() {
	l.visible = matches(l.items, l.filter)
	l.selected = max(0, min(l.selected, len(l.visible)-1))
}

func (l *list) move(delta int) {
	if len(l.visible) > 0 {
		l.selected = max(0, min(l.selected+delta, len(l.visible)-1))
	}
}

// current returns the selected item's index in items, or -1.
func (l list) current() int {
	if l.selected < len(l.visible) {
		return l.visible[l.selected]
	}
	return -1
}

// key handles navigation and search keys shared by lists; it reports whether
// it used the key, and whether the key asks to open the selection.
func (l *list) key(msg tea.KeyPressMsg, page int) (used, open bool) {
	switch msg.String() {
	case "up", "ctrl+p":
		l.move(-1)
	case "down", "ctrl+n":
		l.move(1)
	case "pgup":
		l.move(-page)
	case "pgdown":
		l.move(page)
	case "home":
		l.selected = 0
	case "end":
		l.selected = max(0, len(l.visible)-1)
	case "enter":
		return true, true
	case "backspace", "ctrl+h":
		r := []rune(l.filter)
		if !l.searching || len(r) == 0 {
			return false, false // back, as without a search
		}
		l.filter = string(r[:len(r)-1])
		l.refilter()
	case "esc":
		if !l.searching && l.filter == "" {
			return false, false
		}
		l.filter, l.searching = "", false
		l.refilter()
	case "/":
		if l.searching {
			l.filter += "/"
			l.refilter()
		} else {
			l.searching = true
		}
	default:
		text := msg.Text
		if text == "" || strings.IndexFunc(text, unicode.IsControl) >= 0 {
			return false, false
		}
		// Typing searches: no shortcut needed on a phone keyboard, so
		// letters are never shortcuts here.
		l.searching = true
		l.filter += text
		l.selected = 0
		l.refilter()
	}
	return true, false
}

type pickerModel struct {
	screen
	title  string
	list   list
	chosen int
	err    error
}

func (m pickerModel) Init() tea.Cmd { return m.screen.init() }

func (m pickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	model, cmd := m.update(msg)
	next := model.(pickerModel)
	next.list.first = window(next.list.selected, len(next.list.visible), next.rows(), next.list.first)
	return next, cmd
}

func (m pickerModel) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.screen.update(msg) {
		return m, nil
	}
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			return m.pickerTap(msg.X, msg.Y)
		}
	case tea.MouseWheelMsg:
		m.list.move(wheelStep(msg.Button))
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	if quitKey(key) {
		m.err = ErrQuit
		return m, tea.Quit
	}
	if digit := key.Code - '0'; !m.list.searching && key.Mod == 0 && digit >= 1 && digit <= 9 {
		// Numbers open the rows on screen: quick on a phone keyboard.
		if index := m.list.first + int(digit) - 1; index < min(len(m.list.visible), m.list.first+m.rows()) {
			m.chosen = m.list.visible[index]
			return m, tea.Quit
		}
		return m, nil
	}
	used, open := m.list.key(key, m.rows())
	if open {
		if m.chosen = m.list.current(); m.chosen >= 0 {
			return m, tea.Quit
		}
		return m, nil
	}
	if !used {
		switch key.String() {
		case "esc", "left", "backspace", "ctrl+h":
			m.err = io.EOF
			return m, tea.Quit
		case "right":
			if m.chosen = m.list.current(); m.chosen >= 0 {
				return m, tea.Quit
			}
		}
	}
	return m, nil
}

func (m pickerModel) roomy() bool { return m.height >= 16 }

// rows is how many items fit on screen.
func (m pickerModel) rows() int {
	per := 1
	if m.roomy() {
		per = 3 // two lines and a gap
	}
	return max(1, (m.height-6)/per)
}

func (m pickerModel) View() tea.View {
	t, cells := m.theme, m.panelWidth()
	inner := cells - 2
	body := []string{"", searchLine(t, m.list.filter, m.list.searching, inner), ""}
	if len(m.list.visible) == 0 {
		body = append(body, t.muted().Render("   Nothing matches; Esc clears the search"))
	}
	rows := m.rows()
	for i := m.list.first; i < min(len(m.list.visible), m.list.first+rows); i++ {
		it := m.list.items[m.list.visible[i]]
		if number := i - m.list.first + 1; !m.list.searching && number <= 9 {
			it.hint = string(rune('0' + number))
		}
		body = append(body, renderItem(t, it, inner, i == m.list.selected, true, m.roomy())...)
		if m.roomy() {
			body = append(body, "")
		}
	}
	title := t.accent().Bold(true).Render("jara") + t.faint().Render(" › ") + t.title().Render(fit(m.title, max(8, cells-16)))
	position := ""
	if len(m.list.visible) > rows {
		position = m.position()
	}
	footer := t.faint().Render(position) + keys(t, inner-6-width(position), m.footerKeys()...)
	return m.view(m.center(frame(t, title, footer, body, cells, m.height)))
}

// position is where the selection is in a list longer than the screen.
func (m pickerModel) position() string {
	return fmt.Sprintf("%d/%d  ", m.list.selected+1, len(m.list.visible))
}

func (m pickerModel) footerKeys() []string {
	return []string{"↑↓", "move", "⏎", "open", "1-9", "pick", "esc", "back", "type", "search", "^c", "quit"}
}

// quitKey reports Ctrl-C or Ctrl-D, even right after Esc (read as Alt).
func quitKey(key tea.KeyPressMsg) bool {
	return key.Mod.Contains(tea.ModCtrl) && (key.Code == 'c' || key.Code == 'd')
}

// Pick shows items full-screen and returns the chosen index. Esc or ←
// returns io.EOF, Ctrl-C ErrQuit.
func Pick(title string, items []Item, initial int, o Options) (int, error) {
	if len(items) == 0 {
		return 0, io.EOF
	}
	model := pickerModel{screen: newScreen(o), title: title, list: newList(items, initial), chosen: -1}
	final, err := o.program(model).Run()
	if errors.Is(err, tea.ErrInterrupted) {
		return 0, ErrQuit
	}
	if err != nil {
		return 0, err
	}
	result := final.(pickerModel)
	if result.err != nil {
		return 0, result.err
	}
	return result.chosen, nil
}
