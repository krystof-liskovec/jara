package jara

import (
	"strconv"
	"strings"
	"time"

	"github.com/rivo/uniseg"
	"krystof.liskovec/jara/internal/textutil"
)

type chatViewMessage struct {
	Role, Title, Text, Agent string
	At                       time.Time
}

type chatViewModel struct {
	Messages          []chatViewMessage
	TranscriptLines   []chatViewLine
	Composer          string
	VimMode           chatVimMode
	ProjectLocation   chatProjectLocation
	CursorByte        int
	CursorLine        int
	CursorColumn      int
	Suggestions       []chatCompletionChoice
	Activity          string
	ActivityElapsed   string
	ActivityFrame     int
	ActivitySeed      int64  // per-turn seed for the thinking verb
	ActivityHint      string // e.g. "ctrl+c to interrupt"
	QueuedPrompts     []chatViewLine
	Agents            []chatViewLine // the subagent strip
	AgentTargets      []string       // agent shown by each strip line, for taps
	Plan              []chatViewLine // the pinned task list
	ComposerTitle     string         // titles the input border, such as the subagent written to
	QueueEditing      bool
	QueueEditNumber   int
	ControlModel      string
	ControlReasoning  string
	ControlContext    string           // context meter, "" when unknown
	ControlAutoOff    bool             // auto mode is off: approvals ask the user
	ControlHost       string           // the machine running the session
	ControlNotice     string           // newer agents ready: "Codex 0.180.0 ready · /restart"
	StatusHidden      chatStatusHidden // bottom bar items turned off
	ApprovalPending   bool             // show the Allow/Deny row
	ApprovalCountdown string           // auto mode's "Auto-allow in 2:59", if any
	ScrollOffset      int
	Motion            bool   // animations enabled
	Tick              int    // shimmer frame
	Mark              string // welcome mark glyph
	Welcome           chatWelcome
	Header            chatHeader       // the row naming the conversation and where it runs
	ChangesBadge      string           // "Changes · 1 file +1 −1" while the pane stays closed
	NewBelow          int              // rows that arrived below a window scrolled back
	StaleRows         int              // leading transcript rows from before a reconnect
	SuggestionCount   string           // "3/45" in the input border while commands match
	Search            chatSearchView   // the transcript search
	Help              *chatHelpView    // the help panel over the transcript, when open
	Resume            *chatResumeView  // the saved conversations over the transcript, when open
	Info              *chatInfoView    // the /status panel over the transcript, when open
	Chrome            *chatChromeCache // keeps the header and controls painted; may be nil
}

type chatFrame struct {
	Lines                []string
	CursorRow, CursorCol int
	Targets              []chatTapTarget // tappable regions, for phones
	TranscriptRows       int             // rows the conversation fills
	MaxScrollOffset      int             // how far back the transcript shown scrolls
	Twinkle              bool            // the welcome mark, which twinkles, is on screen
}

type chatViewLine struct {
	text, kind, role string
	action           string           // what a click or tap on the row does
	spans            []chatSyntaxSpan // highlighted code starting at codeStart
	codeStart        int
}

const chatQueueViewRowLimit = 8

// chatMenuRows is the most rows a menu above the input box takes.
const chatMenuRows = 10

// chatNarrowMenu is the width below which a menu gives names more room.
const chatNarrowMenu = 60

// chatPromptMarker starts the input prompt.
const chatPromptMarker = "❯"

// renderChatView builds a fixed-size frame. ScrollOffset counts rows upward
// from the newest transcript row; zero follows the newest content.
func renderChatView(model chatViewModel, width, height int, palette menuPalette, color bool) chatFrame {
	width, height = max(1, width), max(1, height)
	if height < 9 || width < 18 {
		return renderCompactChatView(model, width, height, palette, color)
	}
	frame := chatFrame{Lines: make([]string, height), CursorRow: -1}
	fillChatCanvas(frame.Lines, width, palette, color)

	// Phones: with the keyboard open the screen is short, so the chrome
	// shrinks: the header folds into the input border with the controls.
	short, narrow := height < chatShortScreenRows, width < chatNarrowColumns
	chromeKey := chatChromeKeyFor(model, width, short, narrow, palette, color)
	controls := model.Chrome.layout(model, chromeKey)
	headerRows := btoi(!short && model.Header.Link != "")
	controlRows := len(controls.lines)
	approvalRows := btoi(model.ApprovalPending)
	projectLabel := model.ProjectLocation.label(width - 2)
	projectRows := btoi(projectLabel != "")
	composerText := sanitizeChatViewText(model.Composer)
	composerLines, cursorLine, cursorColumn := wrapChatComposer(composerText, model.CursorLine, model.CursorColumn, max(1, width-4))
	queueReserve := 0
	if len(model.QueuedPrompts) > 0 {
		queueReserve = 1
	}
	maxInputRows := max(1, min(4, height-headerRows-controlRows-approvalRows-2-queueReserve-projectRows))
	inputRows := max(1, min(maxInputRows, len(composerLines)))
	composerRows := inputRows + 2
	spare := max(0, height-headerRows-controlRows-approvalRows-composerRows-projectRows)
	queueRows := min(min(chatQueueViewRowLimit, len(model.QueuedPrompts)), spare)
	agentLimit := len(model.Agents)
	if short {
		agentLimit = min(agentLimit, 2) // the viewed agent comes first when it matters
	}
	// Keep at least three transcript rows for the strip to sit above.
	agentRows := min(agentLimit, max(0, spare-queueRows-3))
	queueRows += agentRows // the strip shares the queue's place in the layout
	planRows := min(len(model.Plan), max(0, spare-queueRows-3))
	queueRows += planRows
	completionRows := min(min(chatMenuRows, len(model.Suggestions)), max(0, spare-queueRows))
	activityRows := 0
	if model.Activity != "" && spare > queueRows+completionRows {
		activityRows = 1
	}
	separatorRows := 0
	if spare-queueRows-completionRows-activityRows > 1 && !short {
		separatorRows = 1
	}
	transcriptRows := max(0, spare-queueRows-completionRows-activityRows-separatorRows)
	transcript := model.TranscriptLines
	if transcript == nil {
		transcript = expandChatTranscript(model.Messages, width-4)
	}
	if len(transcript) == 0 {
		transcript = chatWelcomeTranscript(transcriptRows, width-2, model.Mark, model.Welcome)
	} else if short {
		transcript = collapseChatBlankLines(transcript)
	}
	start := chatTranscriptStart(len(transcript), transcriptRows, model.ScrollOffset)
	frame.TranscriptRows = transcriptRows
	// Counted after short screens collapse blank lines, so it matches what
	// is shown.
	frame.MaxScrollOffset = max(0, len(transcript)-transcriptRows)

	row := 0
	if headerRows > 0 {
		model.Chrome.paintHeader(&frame, row, model, chromeKey, palette, color)
		row++
	}
	transcriptTop := row
	for i := 0; i < transcriptRows; i++ {
		line := chatViewLine{kind: "blank"}
		if start+i < len(transcript) {
			line = transcript[start+i]
		}
		frame.Lines[row] = paintChatTranscriptRow(line, start+i, model.StaleRows, &model.Search, width, palette, color)
		frame.Twinkle = frame.Twinkle || line.kind == "welcome-mark"
		if line.action != "" {
			frame.Targets = append(frame.Targets, chatTapTarget{row: row, from: 0, to: width, action: line.action})
		}
		row++
	}
	if model.NewBelow > 0 && model.ScrollOffset > 0 && transcriptRows > 1 {
		paintChatNewBelow(&frame, row-1, model.NewBelow, narrow, width, palette, color)
	}
	if model.Help != nil {
		paintChatHelpOverlay(&frame, transcriptTop, transcriptRows, *model.Help, width, palette, color)
	} else if model.Resume != nil {
		paintChatResumeOverlay(&frame, transcriptTop, transcriptRows, *model.Resume, width, palette, color)
	} else if model.Info != nil {
		paintChatInfoOverlay(&frame, transcriptTop, transcriptRows, *model.Info, width, palette, color)
	}
	row += separatorRows
	if activityRows > 0 {
		line := chatActivityViewLine(model)
		frame.Lines[row] = paintChatActivity(chatViewLine{text: " " + fitChatView(line.text, width-2), kind: line.kind}, model, width, palette, color)
		row++
	}
	for _, line := range chatQueueWindow(model.QueuedPrompts, queueRows-agentRows-planRows) {
		frame.Lines[row] = paintChatViewLine(" "+fitChatView(line.text, width-2), line.kind, "", false, width, palette, color)
		row++
	}
	for _, line := range chatAgentStripWindow(model.Agents, model.AgentTargets, agentRows, short) {
		frame.Lines[row] = paintChatViewLine(" "+fitChatView(line.text, width-2), line.kind, "", line.kind == "completion", width, palette, color)
		if target := line.role; target != "" {
			frame.Targets = append(frame.Targets, chatTapTarget{row: row, from: 0, to: width, action: "agent:" + target})
		}
		row++
	}
	for _, line := range model.Plan[:planRows] {
		frame.Lines[row] = paintChatViewLine(" "+fitChatView(line.text, width-2), line.kind, "", false, width, palette, color)
		frame.Targets = append(frame.Targets, chatTapTarget{row: row, from: 0, to: width, action: "tasks"})
		row++
	}
	row = paintChatSuggestions(&frame, row, model.Suggestions, completionRows, width, palette, color)
	if approvalRows > 0 {
		allow, deny := "[ ⏎/y Allow ]", "[ n Deny ]"
		if model.VimMode == chatVimNormal {
			allow, deny = "[ ⏎ Allow ]", "[ Deny ]"
		}
		line := " ⚠ Approve?  " + allow + "  " + deny
		if countdown := model.ApprovalCountdown; countdown != "" {
			if uniseg.StringWidth(line+"  "+countdown) > width {
				countdown = strings.TrimPrefix(countdown, "Auto-allow in ") // phones show only the time
			}
			line += "  " + countdown
		}
		frame.Lines[row] = paintChatViewLine(fitChatView(line, width), "approval", "", false, width, palette, color)
		frame.addTarget(row, line, allow, "approve")
		frame.addTarget(row, line, deny, "deny")
		row++
	}
	if projectRows > 0 {
		frame.Lines[row] = paintChatViewLine("  "+projectLabel, "controls", "", false, width, palette, color)
		row++
	}
	composerStart := row
	composerParts, visibleStart := chatComposerWindow(composerLines, cursorLine, inputRows)
	composerLabel, sendLabel := chatComposerLabels(model, width)
	if model.VimMode != chatVimOff && !model.Search.Active {
		composerLabel = string(model.VimMode) + composerLabel
	}
	frame.Lines[row] = paintChatViewLine(chatComposerTopBorder(width, composerLabel, model.SuggestionCount, visibleStart > 0), "composer-border", "", false, width, palette, color)
	row++
	innerWidth := max(1, width-4)
	marker := chatPromptMarker
	if model.Search.Active {
		marker = chatSearchMarker
	}
	for i := 0; i < inputRows; i++ {
		content := ""
		if i < len(composerParts) {
			content = composerParts[i]
		}
		// The prompt marker sits in the left margin of the message's first line.
		margin := "  "
		if visibleStart+i == 0 {
			margin = marker + " "
		}
		frame.Lines[row] = paintChatViewLine(margin+fitChatView(content, innerWidth)+"  ", "composer", "", false, width, palette, color)
		row++
	}
	if short && !model.Search.Active {
		// The controls ride in the bottom border: tap the model or reasoning.
		more := visibleStart+inputRows < len(composerLines)
		sendLabel, controls.model = fitChatBorderControls(width-4-2*btoi(more), strings.TrimSpace(sendLabel), controls.model, controls.reasoning,
			controls.meter, controls.place, controls.auto)
	}
	bottom := chatComposerBorder(width, "╰", "╯", sendLabel, visibleStart+inputRows < len(composerLines))
	frame.Lines[row] = paintChatViewLine(bottom, "composer-border", "", false, width, palette, color)
	if short && !model.Search.Active {
		frame.Lines[row] = colorChatBorderDot(frame.Lines[row], controls.place, model.Header.Link, palette, color)
		frame.addTarget(row, bottom, controls.model, "model")
		frame.addTarget(row, bottom, controls.reasoning, "reasoning")
		frame.addTarget(row, bottom, controls.auto, "auto")
		frame.addTarget(row, bottom, controls.place, "remote")
	}
	row++
	model.Chrome.paintControls(&frame, row, controls, width, palette, color)

	if cursorLine >= visibleStart && cursorLine < visibleStart+inputRows && (model.Help == nil && model.Resume == nil && model.Info == nil || model.Search.Active) {
		frame.CursorRow = composerStart + 1 + cursorLine - visibleStart
		frame.CursorCol = min(width-1, 2+max(0, cursorColumn))
	}
	return frame
}

// paintChatSuggestions paints the menu above the input box from row on,
// values in one column and their descriptions aligned in the next, and
// returns the row below it.
func paintChatSuggestions(frame *chatFrame, row int, suggestions []chatCompletionChoice, rows, width int, palette menuPalette, color bool) int {
	shown := chatMenuWindow(suggestions, rows)
	column := 0
	for _, index := range shown {
		column = max(column, uniseg.StringWidth(textutil.SanitizeText(suggestions[index].Value)))
	}
	room := (width - 8) / 2
	if width < chatNarrowMenu { // a name cut off says less than a description
		room = (width - 8) * 3 / 4
	}
	column = min(column, max(8, room))
	for _, index := range shown {
		choice := suggestions[index]
		value := fitChatView(textutil.SanitizeText(choice.Value), column)
		text := "  " + value
		if choice.Description != "" {
			text += strings.Repeat(" ", column-uniseg.StringWidth(value)) + "   " + textutil.SanitizeText(choice.Description)
		}
		marker := "  "
		if choice.Selected {
			marker = "› "
		}
		frame.Lines[row] = paintChatViewLine(marker+fitChatView(text, width-4), "completion", "", choice.Selected, width, palette, color)
		frame.Targets = append(frame.Targets, chatTapTarget{row: row, from: 0, to: width, action: "suggestion:" + strconv.Itoa(index)})
		row++
	}
	return row
}

func centerChatViewText(text string, width int) string {
	return strings.Repeat(" ", max(0, (width-uniseg.StringWidth(text))/2)) + text
}

// chatMenuWindow lists which choices the menu's rows show: those around the
// selection, and a pinned last one.
func chatMenuWindow(choices []chatCompletionChoice, rows int) []int {
	last := len(choices) - 1
	pinned := rows > 1 && len(choices) > rows && choices[last].Pinned
	listed := choices
	if pinned {
		listed, rows = choices[:last], rows-1
	}
	start := chatCompletionWindow(listed, rows)
	var shown []int
	for index := start; index < min(start+rows, len(listed)); index++ {
		shown = append(shown, index)
	}
	if pinned {
		shown = append(shown, last)
	}
	return shown
}

func chatCompletionWindow(choices []chatCompletionChoice, rows int) int {
	if rows <= 0 || len(choices) <= rows {
		return 0
	}
	selected := -1
	for i, choice := range choices {
		if choice.Selected {
			selected = i
			break
		}
	}
	if selected < 0 {
		return 0
	}
	start := max(0, selected-rows/2)
	return min(start, len(choices)-rows)
}

// chatModelControl joins the model and its reasoning into one control, such
// as "◈ Opus 5.5 · High"; either may be turned off, and with both off there
// is no control.
func chatModelControl(model, reasoning string) string {
	switch {
	case model == "" && reasoning == "":
		return ""
	case model == "" || reasoning == "":
		return "◈ " + model + reasoning
	}
	return "◈ " + model + " · " + reasoning
}

// chatComposerBorder draws a border of the input box, with label and an
// arrow when more of the message is above or below.
func chatComposerBorder(width int, left, right, label string, more bool) string {
	label = strings.TrimSpace(label)
	if more {
		label = strings.TrimSpace(label + " ↑")
	}
	if label != "" {
		label = " " + label + " "
	}
	remaining := max(0, width-unisegStringWidth(left+right+label))
	return left + label + strings.Repeat("─", remaining) + right
}

// chatComposerTopBorder draws the input's top border with label at the
// left and count, such as the commands matching "3/45", at the right.
func chatComposerTopBorder(width int, label, count string, more bool) string {
	if count == "" {
		return chatComposerBorder(width, "╭", "╮", label, more)
	}
	count = " " + count + " ─"
	border := chatComposerBorder(max(1, width-uniseg.StringWidth(count)-1), "╭", "", label, more)
	if uniseg.StringWidth(border+count+"╮") > width {
		return chatComposerBorder(width, "╭", "╮", label, more)
	}
	return border + count + "╮"
}

func unisegStringWidth(text string) int { return uniseg.StringWidth(text) }

// chatTranscriptStart is the first of count transcript rows a window of
// height rows shows, offset rows up from the newest.
func chatTranscriptStart(count, height, offset int) int {
	return max(0, max(0, count-height)-max(0, offset))
}

func chatTranscriptWindow(lines []chatViewLine, height, offset int) ([]chatViewLine, bool, bool) {
	if height <= 0 || len(lines) == 0 {
		return nil, false, false
	}
	maxStart := max(0, len(lines)-height)
	start := max(0, maxStart-max(0, offset))
	end := min(len(lines), start+height)
	return append([]chatViewLine(nil), lines[start:end]...), start > 0, end < len(lines)
}

func chatComposerWindow(lines []string, cursor, height int) ([]string, int) {
	if height < 1 {
		return nil, 0
	}
	start := max(0, cursor-height+1)
	if start > max(0, len(lines)-height) {
		start = max(0, len(lines)-height)
	}
	end := min(len(lines), start+height)
	return append([]string(nil), lines[start:end]...), start
}

func chatComposerLabels(model chatViewModel, width int) (string, string) {
	if model.Search.Active {
		return " Find ", chatSearchBorderLabel(model.Search, width)
	}
	if model.QueueEditing {
		label := " Edit queue "
		if model.QueueEditNumber > 0 {
			label = " Edit #" + strconv.Itoa(model.QueueEditNumber) + " "
		}
		if model.VimMode == chatVimInsert {
			return label, " Enter save · Esc normal "
		}
		return label, " Enter save · Esc cancel "
	}
	if strings.HasSuffix(model.ComposerTitle, " · hidden ") {
		return model.ComposerTitle, " Enter save · Esc cancel "
	}
	if model.ComposerTitle != "" {
		if model.VimMode == chatVimInsert {
			return model.ComposerTitle, " Esc normal "
		}
		return model.ComposerTitle, " Esc main "
	}
	return "", ""
}

// chatAgentStripWindow picks the strip lines that fit, carrying each line's
// tap target in its role. On short screens the viewed agent stays visible.
func chatAgentStripWindow(lines []chatViewLine, targets []string, rows int, short bool) []chatViewLine {
	window := make([]chatViewLine, 0, len(lines))
	for index, line := range lines {
		if index < len(targets) {
			line.role = targets[index]
		}
		window = append(window, line)
	}
	if rows >= len(window) {
		return window
	}
	if rows <= 0 {
		return nil // the input box left no room for the strip
	}
	if short {
		for index, line := range window {
			if line.kind == "completion" && index >= rows {
				return append(window[:rows-1:rows-1], line) // main, then the viewed agent
			}
		}
	}
	return window[:max(0, rows)]
}
