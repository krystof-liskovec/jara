package jara

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/textutil"
)

// The task list the agent keeps (Codex's plan updates; Claude Code's
// TodoWrite, which the router reports the same way) is pinned above the
// input while the turn runs and for a little while after. Phones show one
// row, the current step; a tap, Ctrl+T or /tasks opens all of them.

const (
	chatTaskPlanLinger = 20 * time.Second // shown after the turn ends
	chatTaskPlanRows   = 8                // most rows the open list takes
)

type chatTaskStep struct {
	text, status string // status: pending, inProgress or completed
}

type chatTaskPlan struct {
	steps   []chatTaskStep
	ended   time.Time // when the turn it belongs to ended; zero while it runs
	hidden  bool      // the linger passed
	toggled bool      // the person flipped the open or closed default
	version int

	cached    []chatViewLine // the rows last built, while nothing changed
	cachedKey [2]int         // version and open
}

func (u *chatUI) acceptChatTaskPlan(params json.RawMessage) {
	var update struct {
		ThreadID string `json:"threadId"`
		Plan     []struct {
			Step   string `json:"step"`
			Status string `json:"status"`
		} `json:"plan"`
	}
	if json.Unmarshal(params, &update) != nil || update.ThreadID != "" && update.ThreadID != u.thread {
		return
	}
	p := &u.taskPlan
	p.steps = p.steps[:0]
	for _, step := range update.Plan {
		text := strings.Join(strings.Fields(textutil.SanitizeText(step.Step)), " ")
		if text == "" {
			continue
		}
		status := step.Status
		if status == "in_progress" {
			status = "inProgress"
		}
		p.steps = append(p.steps, chatTaskStep{text: text, status: status})
	}
	p.ended, p.hidden = time.Time{}, len(p.steps) == 0
	p.version++
}

// turnEnded starts the linger after the turn.
func (p *chatTaskPlan) turnEnded(now time.Time) {
	if len(p.steps) > 0 && p.ended.IsZero() {
		p.ended = now
	}
}

// settle hides the list once the linger passed, reporting whether that
// changed the screen.
func (p *chatTaskPlan) settle(now time.Time) bool {
	if p.hidden || p.ended.IsZero() || now.Sub(p.ended) < chatTaskPlanLinger {
		return false
	}
	p.hidden = true
	return true
}

func (u *chatUI) toggleTaskPlan() {
	p := &u.taskPlan
	if len(p.steps) == 0 {
		u.printRole("system", "No task list yet: the agent shares one while it works on a larger task.\n")
		return
	}
	p.toggled = !p.toggled
	p.hidden = false
	if !p.ended.IsZero() {
		p.ended = time.Now() // shown again for a while
	}
}

// current is the step in progress, else the first not done, else the last.
func (p *chatTaskPlan) current() (index int, done int) {
	index = -1
	for i, step := range p.steps {
		switch {
		case step.status == "completed":
			done++
		case step.status == "inProgress" && (index < 0 || p.steps[index].status != "inProgress"):
			index = i
		case index < 0:
			index = i
		}
	}
	if index < 0 {
		index = len(p.steps) - 1
	}
	return index, done
}

func chatTaskIcon(status string) string {
	switch status {
	case "completed":
		return "✓"
	case "inProgress":
		return "◐"
	}
	return "☐"
}

func chatTaskKind(status string) string {
	switch status {
	case "completed":
		return "queued-prompt-more"
	case "inProgress":
		return "queued-prompt-edit"
	}
	return "queued-prompt"
}

// viewLines are the rows pinned above the input; none when the list is
// hidden. Short screens start with it closed.
func (p *chatTaskPlan) viewLines(short bool) []chatViewLine {
	if p.hidden || len(p.steps) == 0 {
		return nil
	}
	open := !short != p.toggled
	key := [2]int{p.version, btoi(open)}
	if p.cached != nil && p.cachedKey == key {
		return p.cached
	}
	index, done := p.current()
	total := len(p.steps)
	var lines []chatViewLine
	if !open || total == 1 {
		step := p.steps[index]
		text := fmt.Sprintf("%s %d/%d · %s", chatTaskIcon(step.status), index+1, total, step.text)
		if done == total {
			text = fmt.Sprintf("✓ %d/%d · all done", total, total)
		}
		if total > 1 {
			text += "  ▸"
		}
		lines = []chatViewLine{{text: text, kind: chatTaskKind(step.status)}}
	} else {
		lines = append(lines, chatViewLine{text: fmt.Sprintf("Tasks %d/%d done  ▾", done, total), kind: "queued-prompt-header"})
		first, end := 0, total
		if rows := chatTaskPlanRows - 1; total > rows {
			rows-- // room for the "more" row
			first = max(0, min(index-1, total-rows))
			end = first + rows
		}
		for _, step := range p.steps[first:end] {
			lines = append(lines, chatViewLine{text: "  " + chatTaskIcon(step.status) + " " + step.text, kind: chatTaskKind(step.status)})
		}
		if hidden := total - (end - first); hidden > 0 {
			lines = append(lines, chatViewLine{text: fmt.Sprintf("  … %d more", hidden), kind: "queued-prompt-more"})
		}
	}
	p.cached, p.cachedKey = lines, key
	return lines
}
