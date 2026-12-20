package tui

import (
	"errors"
	"io"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

// Input asks for one line of text full-screen, such as a Git URL typed or
// pasted on a phone. Enter returns it trimmed; Esc returns io.EOF, Ctrl-C
// ErrQuit. hint is shown under the line, and an error from check is shown
// instead, keeping what was typed so it can be fixed.
func Input(title, prompt, initial, hint string, check func(string) error, o Options) (string, error) {
	model := inputModel{screen: newScreen(o), title: title, prompt: prompt, text: []rune(initial), hint: hint, check: check}
	final, err := o.program(model).Run()
	if errors.Is(err, tea.ErrInterrupted) {
		return "", ErrQuit
	}
	if err != nil {
		return "", err
	}
	result := final.(inputModel)
	if result.err != nil {
		return "", result.err
	}
	return strings.TrimSpace(string(result.text)), nil
}

type inputModel struct {
	screen
	title, prompt, hint string
	text                []rune
	problem             string // check's error for the last Enter
	check               func(string) error
	done                bool
	err                 error
}

func (m inputModel) Init() tea.Cmd { return m.screen.init() }

func (m inputModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.screen.update(msg) {
		return m, nil
	}
	switch msg := msg.(type) {
	case tea.PasteMsg:
		m.add(msg.Content)
	case tea.KeyPressMsg:
		if quitKey(msg) {
			m.err = ErrQuit
			return m, tea.Quit
		}
		switch msg.String() {
		case "esc":
			m.err = io.EOF
			return m, tea.Quit
		case "enter":
			text := strings.TrimSpace(string(m.text))
			if text == "" {
				return m, nil
			}
			if m.check != nil {
				if err := m.check(text); err != nil {
					m.problem = err.Error()
					return m, nil
				}
			}
			m.done = true
			return m, tea.Quit
		case "backspace", "ctrl+h":
			if len(m.text) > 0 {
				m.text = m.text[:len(m.text)-1]
			}
		case "ctrl+u":
			m.text = nil
		case "ctrl+w":
			trimmed := strings.TrimRightFunc(string(m.text), unicode.IsSpace)
			cut := strings.LastIndexAny(trimmed, " /:")
			m.text = []rune(trimmed[:cut+1])
		default:
			m.add(msg.Text)
		}
	case tea.MouseClickMsg:
		if msg.Y == m.height-1 { // the footer's keys
			if key := hintKey(hintAt(inputKeys, m.panelWidth()-2-6, msg.X-(m.width-m.panelWidth())/2-3)); key != nil {
				return m.Update(*key)
			}
		}
		return m, nil
	default:
		return m, nil
	}
	m.problem = ""
	return m, nil
}

// add appends typed or pasted text, as one line.
func (m *inputModel) add(text string) {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' }), "")
	if strings.IndexFunc(text, unicode.IsControl) >= 0 {
		return
	}
	m.text = append(m.text, []rune(text)...)
}

var inputKeys = []string{"⏎", "ok", "esc", "back", "^u", "clear"}

func (m inputModel) View() tea.View {
	t, cells := m.theme, m.panelWidth()
	inner := cells - 2
	body := []string{""}
	body = append(body, wrap(t.text(), m.prompt, inner)...)
	body = append(body, "")
	// The line wraps instead of scrolling: a URL stays readable whole.
	text := string(m.text) + "▏"
	for _, line := range chunks(text, inner-4) {
		body = append(body, "  "+t.accent().Render(line))
	}
	body = append(body, "")
	switch {
	case m.problem != "":
		body = append(body, wrap(t.fg(t.Warn), m.problem, inner)...)
	case m.hint != "":
		body = append(body, wrap(t.muted(), m.hint, inner)...)
	}
	title := t.accent().Bold(true).Render("jara") + t.faint().Render(" › ") + t.title().Render(fit(m.title, max(8, cells-16)))
	return m.view(m.center(frame(t, title, keys(t, inner-6, inputKeys...), body, cells, m.height)))
}

// chunks cuts s into pieces of at most cells columns.
func chunks(s string, cells int) []string {
	var out []string
	var line strings.Builder
	used := 0
	for _, r := range s {
		w := width(string(r))
		if used+w > max(1, cells) {
			out = append(out, line.String())
			line.Reset()
			used = 0
		}
		line.WriteRune(r)
		used += w
	}
	return append(out, line.String())
}
