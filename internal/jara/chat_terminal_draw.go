package jara

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
)

// chatScreenState remembers the last frame so a redraw only rewrites the
// lines that changed.
type chatScreenState struct {
	lines         []string
	width, height int
	cursorShown   bool
	cursorRow     int
	cursorCol     int

	oldCells, newCells []chatCell // reused while comparing rows
}

func (t *chatTerminal) redraw(now time.Time) error {
	t.lastDraw, t.dirty, t.urgent = now, false, false
	return t.drawAt(now)
}

func (t *chatTerminal) draw() error { return t.drawAt(time.Now()) }

func (t *chatTerminal) drawAt(now time.Time) error {
	if t.handoff || t.handoffErr != nil {
		return t.handoffErr // an editor has the terminal
	}
	if t.writer.busy {
		t.dirty = true // drawn once the terminal has taken the last frame
		return nil
	}
	width, height, err := term.GetSize(int(t.output.Fd()))
	if err != nil {
		width, height = 80, 24
	}
	frame := t.frame(max(1, width), max(1, height), now)
	t.targets = frame
	t.paintSelection(&frame, now)
	return t.writer.write(t.screen.update(frame, max(1, width), max(1, height)))
}

// frame renders the whole screen: the conversation and, on wide terminals,
// the changes pane.
func (t *chatTerminal) frame(width, height int, now time.Time) chatFrame {
	u, editor := t.u, t.editor
	color := os.Getenv("NO_COLOR") == ""
	composerText, composerCursor := editor.previewText()
	if t.search.active {
		composerText, composerCursor = t.search.query, len(t.search.query)
	}
	cursorLine, cursorColumn := chatEditorCursorPosition(composerText, composerCursor)
	u.diff.screenWidth, u.diff.screenHeight = width, height
	if chatDiffFullScreen(&u.diff, width, height) {
		lines := renderChatDiffPane(&u.diff, width, height, now, t.motion, t.palette, color)
		return chatFrame{Lines: lines, CursorRow: -1, Targets: chatDiffPaneTargets(&u.diff, width, height, 0)}
	}
	paneWidth := chatDiffPaneWidth(&u.diff, width, height)
	width -= paneWidth
	transcriptWidth := width - 4
	if height < 7 || width < 18 {
		transcriptWidth = width
	}
	suggestions := t.suggestions()
	queueLines, queueEditNumber := chatTerminalQueue(u, t.queueEditor)
	activity, elapsed := chatTerminalActivity(u, now)
	transcript, staleRows := t.agentTranscriptLines(transcriptWidth), 0
	if transcript == nil {
		transcript = t.transcript.transcriptLines(transcriptWidth)
		staleRows = t.transcript.staleRows()
	}
	if t.search.active && height < chatShortScreenRows && len(transcript) > 0 {
		// Short screens drop blank rows; find matches in the rows shown.
		transcript = collapseChatBlankLines(transcript)
	}
	newBelow := t.follow.track(t, len(transcript), u.viewing, transcriptWidth)
	searchRows := t.targets.TranscriptRows
	if searchRows == 0 {
		searchRows = max(1, height-8)
	}
	search := t.searchView(transcript, transcriptWidth, searchRows)
	agentLines, agentTargets := chatAgentStrip(u, now)
	planLines := u.taskPlan.viewLines(height < chatShortScreenRows)
	composerTitle := ""
	vimMode := editor.vim
	if agent := u.viewedAgent(); agent != nil {
		composerTitle = chatAgentComposerLabel(agent)
	}
	frame := renderChatView(chatViewModel{
		TranscriptLines: transcript, Agents: agentLines, AgentTargets: agentTargets, Plan: planLines, ComposerTitle: composerTitle,
		Composer: composerText, CursorByte: composerCursor, VimMode: vimMode, ProjectLocation: u.shownProjectLocation(),
		CursorLine: cursorLine, CursorColumn: cursorColumn, Suggestions: suggestions,
		ScrollOffset: t.scrollOffset, Activity: activity, ActivityElapsed: elapsed,
		ActivityFrame: int(now.UnixMilli() / 120), ActivitySeed: u.turnStartedAt.UnixNano(), ActivityHint: chatActivityHint(u),
		QueuedPrompts: queueLines, QueueEditing: t.queueEditor.active(), QueueEditNumber: queueEditNumber,
		ControlModel: u.modelControlLabel(), ControlReasoning: u.reasoningControlLabel(), ControlContext: u.contextControlLabel(),
		ControlHost:       u.machine,
		ControlNotice:     chatAgentNotice(u.agentsNewer, false),
		ControlAutoOff:    u.manualApprovals,
		StatusHidden:      u.statusHidden,
		ApprovalPending:   len(u.approvals) > 0,
		ApprovalCountdown: u.approvalCountdown(now),
		Motion:            t.motion, Tick: int(now.UnixMilli() / chatShimmerStep.Milliseconds()),
		Mark: chatWelcomeMark(t.motion, now), Welcome: chatWelcome{Workspace: u.welcomeWorkspace(), Note: u.welcomeNote},
		Header:       chatHeader{Title: u.welcomeWorkspace(), Provider: u.providerLabel(), Link: u.chatLinkState()},
		ChangesBadge: chatDiffBadge(&u.diff, width+paneWidth, height),
		NewBelow:     newBelow, StaleRows: staleRows, Search: search, Help: t.helpView(), Resume: t.resumeView(), Info: t.infoView(),
		SuggestionCount: t.suggestionCount(suggestions), Chrome: &t.chrome,
	}, width, height, t.palette, color)
	// The view never scrolls past the oldest line; keep the offset there too
	// so scrolling back down responds at once.
	t.scrollOffset = min(t.scrollOffset, frame.MaxScrollOffset)
	if paneWidth > 0 {
		pane := renderChatDiffPane(&u.diff, paneWidth-1, height, now, t.motion, t.palette, color)
		frame = composeChatScreen(frame, pane, t.palette, color)
		frame.Targets = append(frame.Targets, chatDiffPaneTargets(&u.diff, paneWidth-1, height, width+1)...)
	}
	return frame
}

// chatFollow counts the rows that arrived below a window scrolled back, and
// keeps the window still while they do.
type chatFollow struct {
	rows, width int
	agent       string
	below       int
}

// track notes the transcript's length on each frame and returns the rows
// that arrived since the window was scrolled back.
func (f *chatFollow) track(t *chatTerminal, rows int, agent string, width int) int {
	if f.width == width && f.agent == agent && t.scrollOffset > 0 && rows > f.rows {
		grown := rows - f.rows
		t.scrollOffset += grown // what was on screen stays there
		f.below += grown
	}
	if t.scrollOffset == 0 || f.width != width || f.agent != agent {
		f.below = 0
	}
	f.rows, f.width, f.agent = rows, width, agent
	return f.below
}

// suggestionCount is "3/45" while the menu lists commands matching what is
// typed: the matches and all the commands.
func (t *chatTerminal) suggestionCount(suggestions []chatCompletionChoice) string {
	text := t.editor.Text()
	if len(suggestions) == 0 || t.picker.active() || t.sessionPicker || !strings.HasPrefix(text, "/") || strings.ContainsAny(text, " \n") {
		return ""
	}
	if _, asking := t.questionChoices(); asking {
		return ""
	}
	return strconv.Itoa(suggestions[0].Total) + "/" + strconv.Itoa(chatCommandCount(t.editor.context))
}

// suggestions lists what the menu above the input box shows: an open picker,
// or completions for the text being typed.
func (t *chatTerminal) suggestions() []chatCompletionChoice {
	switch {
	case t.history.active:
		return t.historyChoices()
	case t.picker.active():
		return t.picker.choices(t.u)
	case t.queueEditor.active():
		return nil
	}
	if choices, ok := t.questionChoices(); ok {
		return choices
	}
	return t.editor.Completions()
}

// update returns the escape sequences that turn the previous frame into
// this one: only the cells that changed, and nothing at all when the frame
// looks the same.
func (s *chatScreenState) update(frame chatFrame, width, height int) string {
	var screen strings.Builder
	fullRedraw := s.width != width || s.height != height || len(s.lines) != len(frame.Lines)
	if fullRedraw {
		screen.WriteString("\x1b[2J")
	}
	for index, line := range frame.Lines {
		switch {
		case fullRedraw:
			fmt.Fprintf(&screen, "\x1b[%d;1H", index+1)
			screen.WriteString(line)
		case s.lines[index] != line:
			screen.WriteString(s.chatRowChange(index, s.lines[index], line))
		}
	}
	wroteRows := screen.Len() > 0
	if frame.CursorRow >= 0 {
		if wroteRows || !s.cursorShown || s.cursorRow != frame.CursorRow || s.cursorCol != frame.CursorCol {
			fmt.Fprintf(&screen, "\x1b[%d;%dH", frame.CursorRow+1, frame.CursorCol+1)
		}
		if !s.cursorShown {
			screen.WriteString("\x1b[?25h")
			s.cursorShown = true
		}
	} else if s.cursorShown || fullRedraw {
		screen.WriteString("\x1b[?25l")
		s.cursorShown = false
	}
	s.cursorRow, s.cursorCol = frame.CursorRow, frame.CursorCol
	s.lines = append(s.lines[:0], frame.Lines...)
	s.width, s.height = width, height
	if screen.Len() == 0 {
		return ""
	}
	// Synchronized updates keep capable terminals from showing half a frame.
	return "\x1b[?2026h" + screen.String() + "\x1b[?2026l"
}
