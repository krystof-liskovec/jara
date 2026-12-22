package tui

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"krystof.liskovec/jara/internal/theme"
)

// Check reports whether what a waiting screen waits for has happened, and
// otherwise a status line to show. An error ends the wait.
type Check func() (done bool, status string, err error)

type waitTick struct{}

type waitResult struct {
	done   bool
	status string
	err    error
}

type waitModel struct {
	screen
	title, message string
	status         string
	check          Check
	interval       time.Duration
	started        time.Time
	frame          int
	finished       bool   // what it waited for happened, or failed
	leave          string // what Esc does, "cancel" when empty
	err            error
}

func (m waitModel) tick() tea.Cmd {
	return tea.Tick(theme.SpinnerInterval, func(time.Time) tea.Msg { return waitTick{} })
}

func (m waitModel) poll() tea.Cmd {
	check := m.check
	return func() tea.Msg {
		done, status, err := check()
		return waitResult{done: done, status: status, err: err}
	}
}

func (m waitModel) Init() tea.Cmd { return tea.Batch(m.screen.init(), m.tick(), m.poll()) }

func (m waitModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.screen.update(msg) {
		return m, nil
	}
	switch msg := msg.(type) {
	case waitTick:
		m.frame++
		return m, m.tick()
	case waitResult:
		if msg.err != nil || msg.done {
			m.finished, m.err = true, msg.err
			return m, tea.Quit
		}
		if msg.status != "" {
			m.status = msg.status
		}
		return m, tea.Tick(m.interval, func(time.Time) tea.Msg { return pollAgain{} })
	case pollAgain:
		return m, m.poll()
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			return m.waitTap(msg.X, msg.Y)
		}
	case tea.KeyPressMsg:
		if quitKey(msg) {
			m.err = ErrQuit
			return m, tea.Quit
		}
		switch msg.String() {
		case "esc", "q", "left", "backspace":
			m.err = io.EOF
			return m, tea.Quit
		}
	}
	return m, nil
}

type pollAgain struct{}

func (m waitModel) keys() []string {
	leave := m.leave
	if leave == "" {
		leave = "cancel"
	}
	return []string{"esc", leave, "^c", "quit"}
}

// box is the waiting box's width, the line it starts on and its height.
func (m waitModel) box() (cells, top, height int) {
	height = 6
	if m.status != "" {
		height++
	}
	return min(m.width, 72), max(0, (m.height-height)/3), height
}

func (m waitModel) View() tea.View {
	t := m.theme
	cells, top, height := m.box()
	inner := cells - 2
	elapsed := time.Since(m.started).Round(time.Second)
	body := []string{"",
		" " + t.accent().Render(theme.Spinner[m.frame%len(theme.Spinner)]) + "  " + t.title().Render(fit(m.message, inner-5)),
	}
	if m.status != "" {
		body = append(body, "    "+t.muted().Render(fit(m.status, inner-5)))
	}
	body = append(body, "    "+t.faint().Render(fmt.Sprintf("waiting %s", elapsed)), "")
	title := t.accent().Bold(true).Render("jara") + t.faint().Render(" › ") + t.title().Render(fit(m.title, max(8, cells-16)))
	box := frame(t, title, keys(t, inner-6, m.keys()...), body, cells, height)
	return m.view(lipgloss.PlaceHorizontal(m.width, lipgloss.Center, strings.Repeat("\n", top)+box))
}

// Wait shows message with a spinner while check reports not done, checking
// every interval. Esc returns io.EOF, Ctrl-C ErrQuit.
func Wait(title, message string, interval time.Duration, check Check, o Options) error {
	model := waitModel{screen: newScreen(o), title: title, message: message, check: check, interval: interval, started: time.Now()}
	final, err := o.program(model).Run()
	if errors.Is(err, tea.ErrInterrupted) {
		return ErrQuit
	}
	if err != nil {
		return err
	}
	return final.(waitModel).err
}

// ErrLeft means the user left Working's screen while its work goes on.
var ErrLeft = errors.New("left while it was going on")

// workingDelay is how long Working waits before it shows its screen, so
// quick work does not flash one.
var workingDelay = 250 * time.Millisecond

// Working runs run and returns its error, showing message with a spinner
// while it takes longer than a moment. Esc returns ErrLeft and Ctrl-C
// ErrQuit at once; run then goes on by itself.
func Working(title, message string, run func() error, o Options) error {
	result := make(chan error, 1)
	go func() { result <- run() }()
	select {
	case err := <-result:
		return err
	case <-time.After(workingDelay):
	}
	model := waitModel{screen: newScreen(o), title: title, message: message, leave: "back", started: time.Now(),
		check: func() (bool, string, error) { return true, "", <-result }}
	final, err := o.program(model).Run()
	if errors.Is(err, tea.ErrInterrupted) {
		return ErrQuit
	}
	if err != nil {
		return err
	}
	m := final.(waitModel)
	if !m.finished && errors.Is(m.err, io.EOF) {
		return ErrLeft
	}
	return m.err
}
