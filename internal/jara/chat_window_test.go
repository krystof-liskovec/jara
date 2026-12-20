package jara

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rivo/uniseg"
	"krystof.liskovec/jara/internal/protocol"
)

// tapText taps the first cell of text on screen and reports whether it was
// found.
func tapText(t *testing.T, term *chatTerminal, frame chatFrame, text string) bool {
	t.Helper()
	term.targets = frame
	for row, line := range frame.Lines {
		if index := strings.Index(line, text); index >= 0 {
			if _, err := term.tap(uniseg.StringWidth(line[:index]), row); err != nil {
				t.Fatal(err)
			}
			return true
		}
	}
	return false
}

func TestHeaderShowsTheConnectionState(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	term, _ := newTestChatTerminal(t)
	u := term.u
	u.workspaceLabel, u.machine = "jara", "jellyfish"
	u.setEffectiveModel(protocol.ClaudeModelPrefix + "opus")
	header := func() string { return term.frame(120, 30, time.Now()).Lines[0] }
	if got := header(); !strings.HasPrefix(got, " jara › jara") || !strings.Contains(got, "● jellyfish · Claude · connected") {
		t.Fatalf("connected header %q", got)
	}
	u.c = offlineChatConnection()
	u.startReconnect(func(string) (*appConnection, remoteChatServerReady, error) {
		return nil, remoteChatServerReady{}, io.EOF
	}, "Reconnecting", "connection lost", "")
	defer u.stopReconnecting()
	if got := header(); !strings.HasSuffix(strings.TrimSpace(got), "· reconnecting") {
		t.Fatalf("reconnecting header %q", got)
	}
	if err := u.acceptReconnect(chatReconnectResult{err: io.EOF, retry: time.Second}); err != nil {
		t.Fatal(err)
	}
	if got := header(); !strings.HasSuffix(strings.TrimSpace(got), "· offline") {
		t.Fatalf("offline header %q", got)
	}
	// The dot takes the state's color.
	palette := menuColorsForBackground(terminalRGB{r: 30, g: 30, b: 30})
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	row := chatHeaderLayout(chatHeader{Title: "jara", Link: chatLinkOffline}, "jellyfish", 80)
	if _, _, red := chatDiffColors(palette); !strings.Contains(paintChatHeader(row, chatLinkOffline, 80, palette, true), menuFG(red)+chatHeaderDot) {
		t.Fatal("the offline dot is red")
	}
	if !strings.Contains(paintChatHeader(row, chatLinkReconnecting, 80, palette, true), menuFG(palette.accent)+chatHeaderDot) {
		t.Fatal("the reconnecting dot takes the accent color")
	}
}

func TestReconnectKeepsTheTranscriptUntilTheHistoryArrives(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	term, _ := newTestChatTerminal(t)
	u := term.u
	u.machine = "desktop"
	u.printRole("user", "old prompt\n")
	u.printRole("assistant", "old reply\n")
	u.c = offlineChatConnection()
	u.startReconnect(func(string) (*appConnection, remoteChatServerReady, error) {
		return nil, remoteChatServerReady{}, io.EOF
	}, "Reconnecting", "connection lost", "prompts wait in the queue")
	u.stopReconnecting()
	screen := chatScreenText(term.frame(100, 30, time.Now()))
	if !strings.Contains(screen, "──── connection lost · ") || !strings.Contains(screen, "prompts wait in the queue") {
		t.Fatalf("no divider for the lost connection:\n%s", screen)
	}

	var wire bytes.Buffer
	u.adoptReconnect(chatReconnectResult{conn: &appConnection{encoder: json.NewEncoder(&wire)},
		ready: remoteChatServerReady{Initialized: true, Machine: "jellyfish"}})
	frame := term.frame(100, 30, time.Now())
	if screen := chatScreenText(frame); !strings.Contains(screen, "old reply") || term.transcript.staleRows() == 0 {
		t.Fatalf("the old transcript must stay, marked stale, until the history arrives:\n%s", screen)
	}
	if err := u.initializeChatServer(); err != nil {
		t.Fatal(err)
	}
	requests := decodeModelRequests(t, &wire)
	resume := requests[len(requests)-1]
	if resume.Method != "thread/resume" {
		t.Fatalf("last request %s", resume.Method)
	}
	history := `{"thread":{"id":"thread-test","turns":[{"id":"t1","items":[{"type":"agentMessage","text":"resumed reply"}]}]}}`
	if err := term.handleMessage(appMessage{ID: resume.ID, Result: json.RawMessage(history)}); err != nil {
		t.Fatal(err)
	}
	screen = chatScreenText(term.frame(100, 30, time.Now()))
	if strings.Contains(screen, "old reply") || !strings.Contains(screen, "resumed reply") || !strings.Contains(screen, "──── moved to jellyfish · ") ||
		term.transcript.staleRows() != 0 {
		t.Fatalf("the history replaces the stale transcript and the move shows:\n%s", screen)
	}
	if strings.Contains(screen, "Reconnected to the Jara session") {
		t.Fatalf("the divider replaces the old message:\n%s", screen)
	}
}

func TestHelpPanelFiltersInsertsAndCloses(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	term, _ := newTestChatTerminal(t)
	before := len(term.transcript.entries)
	typeChatKeys(t, term, "/help\r")
	if term.help == nil || len(term.transcript.entries) != before {
		t.Fatal("/help opens the panel instead of writing to the conversation")
	}
	screen := chatScreenText(term.frame(100, 30, time.Now()))
	if !strings.Contains(screen, "╭─ Help · type to filter") || !strings.Contains(screen, "/resume [N or ID]") {
		t.Fatalf("help panel:\n%s", screen)
	}
	typeChatKeys(t, term, "reason")
	screen = chatScreenText(term.frame(100, 30, time.Now()))
	if !strings.Contains(screen, "⌕ reason") || !strings.Contains(screen, "/reasoning [EFFORT]") || strings.Contains(screen, "/resume [N or ID]") {
		t.Fatalf("filtered help panel:\n%s", screen)
	}
	typeChatKeys(t, term, "\r")
	if term.help != nil || term.editor.Text() != "/reasoning " {
		t.Fatalf("Enter inserts the command: open=%v text=%q", term.help != nil, term.editor.Text())
	}
	// F1 opens it, Escape closes it.
	term.editor.SetText("")
	typeChatKeys(t, term, "\x1bOP")
	if term.help == nil {
		t.Fatal("F1 opens the help panel")
	}
	if _, err := term.handleKey(editorEvent(chatEditorEscape)); err != nil || term.help != nil {
		t.Fatalf("Escape closes the panel: %v", err)
	}
	// A tap outside the panel closes it; a tap on ✕ does too.
	typeChatKeys(t, term, "\x1bOP")
	frame := term.frame(100, 30, time.Now())
	if !tapText(t, term, frame, "◈") || term.help != nil {
		t.Fatal("a tap outside closes the panel")
	}
	typeChatKeys(t, term, "\x1bOP")
	if !tapText(t, term, term.frame(100, 30, time.Now()), "✕") || term.help != nil {
		t.Fatal("✕ closes the panel")
	}
}

func TestNewOutputBelowAScrolledWindow(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	term, _ := newTestChatTerminal(t)
	for i := 0; i < 40; i++ {
		term.u.printRole("assistant", "line of earlier output\n")
	}
	term.frame(100, 30, time.Now())
	term.scroll(10)
	first := term.frame(100, 30, time.Now()).Lines[3]
	term.u.printRole("assistant", "fresh one\nfresh two\n")
	frame := term.frame(100, 30, time.Now())
	if frame.Lines[3] != first {
		t.Fatalf("the window moved: %q became %q", first, frame.Lines[3])
	}
	screen := chatScreenText(frame)
	if !strings.Contains(screen, "↓ 2 new lines · End to follow") {
		t.Fatalf("no marker:\n%s", screen)
	}
	if !tapText(t, term, frame, "new lines") || term.scrollOffset != 0 {
		t.Fatalf("tapping the marker follows: offset %d", term.scrollOffset)
	}
	if screen := chatScreenText(term.frame(100, 30, time.Now())); strings.Contains(screen, "new lines") || !strings.Contains(screen, "fresh two") {
		t.Fatalf("following shows the newest output:\n%s", screen)
	}
	// End on the input's end follows too.
	term.scroll(10)
	term.frame(100, 30, time.Now())
	typeChatKeys(t, term, "\x1b[F")
	if term.scrollOffset != 0 {
		t.Fatal("End follows the conversation from a scrolled window")
	}
}

func TestSearchHighlightsAndStepsThroughMatches(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	term, _ := newTestChatTerminal(t)
	for i := 0; i < 30; i++ {
		text := "nothing here\n"
		if i%10 == 0 {
			text = "the needle is here\n"
		}
		term.u.printRole("assistant", text)
	}
	typeChatKeys(t, term, "\x06needle")
	frame := term.frame(100, 20, time.Now())
	screen := chatScreenText(frame)
	if !strings.Contains(screen, "╭ Find") || !strings.Contains(screen, "⌕ needle") || !strings.Contains(screen, "1/3 · Enter older") {
		t.Fatalf("search box:\n%s", screen)
	}
	typeChatKeys(t, term, "\r")
	screen = chatScreenText(term.frame(100, 20, time.Now()))
	if !strings.Contains(screen, "2/3") || !strings.Contains(screen, "the needle is here") {
		t.Fatalf("Enter goes to the next older match:\n%s", screen)
	}
	typeChatKeys(t, term, "n")
	if screen = chatScreenText(term.frame(100, 20, time.Now())); !strings.Contains(screen, "3/3") || term.scrollOffset == 0 {
		t.Fatalf("n goes older and scrolls there (offset %d):\n%s", term.scrollOffset, screen)
	}
	typeChatKeys(t, term, "N\x1b[13;2u")
	if screen = chatScreenText(term.frame(100, 20, time.Now())); !strings.Contains(screen, "1/3") {
		t.Fatalf("N and Shift+Enter go newer:\n%s", screen)
	}
	// The current match is painted in the accent color, others on the
	// selection color.
	palette := menuColorsForBackground(terminalRGB{r: 30, g: 30, b: 30})
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	model := chatViewModel{TranscriptLines: []chatViewLine{{text: "a needle and a needle", kind: "body"}},
		Search: chatSearchView{Active: true, Query: "needle", Row: 0, Column: 15}}
	painted := renderChatView(model, 60, 20, palette, true).Lines[0]
	if !strings.Contains(painted, menuBG(palette.selection)+menuFG(menuSelectionText(palette.selection))+"\x1b[1mneedle") ||
		!strings.Contains(painted, menuBG(palette.accent)+menuFG(menuSelectionText(palette.accent))+"\x1b[1mneedle") {
		t.Fatalf("highlights %q", painted)
	}
	if _, err := term.handleKey(editorEvent(chatEditorEscape)); err != nil || term.search.active {
		t.Fatal("Escape leaves the search")
	}
	typeChatKeys(t, term, "/find needle\r")
	if !term.search.active || term.search.query != "needle" || term.search.typing {
		t.Fatalf("/find searches: %+v", term.search)
	}
}

func TestSlashMenuRanksFuzzyMatchesAndCountsThem(t *testing.T) {
	names := func(text string) []string {
		var out []string
		for _, candidate := range chatCompletionCandidates(text, len(text), chatCompletionContext{}) {
			out = append(out, candidate.choice.Value)
		}
		return out
	}
	if got := names("/re"); len(got) < 7 || got[0] != "/redo" || !slices.Equal(got[1:4], []string{"/resume", "/rewind", "/review"}) ||
		!slices.Equal(slices.Sorted(slices.Values(got[4:6])), []string{"/reasoning", "/restart"}) {
		t.Fatalf("prefix matches come first, shortest first: %v", got)
	}
	if got := names("/re"); !strings.Contains(strings.Join(got, " "), "/approve") {
		t.Fatalf("letters in order match too: %v", got)
	}
	if got := names("/gcr"); len(got) == 0 || got[0] != "/goalcrunch" {
		t.Fatalf("fuzzy match: %v", got)
	}
	if got := names("/new"); len(got) != 0 {
		t.Fatalf("an exact command closes the menu: %v", got)
	}
	t.Setenv("NO_COLOR", "1")
	term, _ := newTestChatTerminal(t)
	typeChatKeys(t, term, "/re")
	frame := term.frame(100, 30, time.Now())
	screen := chatScreenText(frame)
	total := len(chatCommandCompletions)
	if !strings.Contains(screen, " "+strconv.Itoa(len(names("/re")))+"/"+strconv.Itoa(total)+" ─╮") {
		t.Fatalf("no count in the input border:\n%s", screen)
	}
	// Descriptions line up in one column.
	column := -1
	for _, line := range frame.Lines {
		if index := strings.Index(line, "Search the saved conversations"); index >= 0 {
			column = uniseg.StringWidth(line[:index])
		}
		if index := strings.Index(line, "Select the reasoning effort"); index >= 0 && uniseg.StringWidth(line[:index]) != column {
			t.Fatalf("descriptions are not aligned:\n%s", screen)
		}
	}
}

func TestSmallChangesShowABadgeInsteadOfThePane(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	term, _ := newTestChatTerminal(t)
	term.u.diff.record([]protocol.FileChange{{Path: "a.go", Diff: "@@ -1 +1 @@\n-a\n+b\n"}}, false)
	frame := term.frame(140, 30, time.Now())
	screen := chatScreenText(frame)
	if strings.Contains(screen, "[ ask ]") || !strings.Contains(screen, "Changes · 1 file · +1 −1 (F4)") {
		t.Fatalf("one small edit shows a badge:\n%s", screen)
	}
	if !tapText(t, term, frame, "Changes · 1 file") || chatDiffPaneWidth(&term.u.diff, 140, 30) == 0 {
		t.Fatal("tapping the badge opens the pane")
	}
	// A second file opens the pane by itself.
	term.u.diff = chatDiffState{}
	term.u.diff.record([]protocol.FileChange{{Path: "a.go", Diff: "+a\n"}, {Path: "b.go", Diff: "+b\n"}}, false)
	if chatDiffPaneWidth(&term.u.diff, 140, 30) == 0 {
		t.Fatal("two files open the pane")
	}
}

func TestControlsAtSixtyColumnsDropKeyLabelsFirst(t *testing.T) {
	model := chatViewModel{ControlModel: "gpt-5.5-codex", ControlReasoning: "High", ControlContext: "72% left"}
	frame := renderChatView(model, 60, 30, menuColorsForTerminal(), false)
	for _, line := range frame.Lines {
		if strings.Contains(line, "◈") && (strings.Contains(line, "…") || strings.Contains(line, "(F2/F3)")) {
			t.Fatalf("controls %q", line)
		}
	}
	wide := renderChatView(model, 120, 30, menuColorsForTerminal(), false)
	if screen := chatScreenText(wide); !strings.Contains(screen, "(F2/F3)") || !strings.Contains(screen, "F1 help") {
		t.Fatalf("wide screens keep the key labels and hints:\n%s", screen)
	}
}
