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
	ComposerTitle     string         // titles the input border, such as the subagent written to
	QueueEditing      bool
	QueueEditNumber   int
	ControlModel      string
	ControlReasoning  string
	ControlContext    string // context meter, "" when unknown
	ControlAutoOff    bool   // auto mode is off: approvals ask the user
	ControlHost       string // the machine running the session
	ApprovalPending   bool   // show the Allow/Deny row
	ApprovalCountdown string // auto mode's "Auto-allow in 2:59", if any
	ScrollOffset      int
	Motion            bool   // animations enabled
	Tick              int    // shimmer frame
	Mark              string // welcome mark glyph
	Welcome           chatWelcome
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
	// shrinks to one header row and the controls move into the input border.
	short, narrow := height < chatShortScreenRows, width < chatNarrowColumns
	keyLabel := func(key string) string {
		if narrow {
			return "" // phone keyboards have no function keys; tap instead
		}
		return " (" + key + ")"
	}
	controlModel, modelControl := chatModelControl(compactChatModelText(textutil.SanitizeText(model.ControlModel), 24), compactChatModelText(textutil.SanitizeText(model.ControlReasoning), 20))
	controlReasoning := compactChatModelText(textutil.SanitizeText(model.ControlReasoning), 20)
	contextMeter := ""
	if model.ControlContext != "" {
		contextMeter = "  ◔ Context " + textutil.SanitizeText(model.ControlContext)
	}
	autoMode := chatAutoModeLabel(model.ControlAutoOff)
	if narrow || short {
		autoMode, _, _ = strings.Cut(autoMode, " ") // just the glyph fits
	}
	autoControl := "  " + autoMode + keyLabel("Shift+Tab")
	modelControl += keyLabel("F2/F3")
	hostControl := "" // where the agent runs, when that is a remote host
	if host := compactChatModelText(textutil.SanitizeText(model.ControlHost), 24); host != "" {
		hostControl = "⇄ " + host
	}
	extras := contextMeter
	if hostControl != "" {
		extras += "  " + hostControl
	}
	controls := modelControl + extras + autoControl
	controlLines := []string{controls}
	if short {
		controlLines = nil
	} else if uniseg.StringWidth(" "+controls) > width {
		// Shorten the model so the auto-mode control stays on screen.
		if over := uniseg.StringWidth(" "+modelControl+autoControl) - width; over > 0 {
			controlModel = fitChatView(controlModel, uniseg.StringWidth(controlModel)-over)
			_, modelControl = chatModelControl(controlModel, controlReasoning)
			modelControl += keyLabel("F2/F3")
		}
		controlLines = []string{modelControl + autoControl}
		if extras != "" {
			controlLines = append(controlLines, strings.TrimSpace(extras))
		}
	}
	controlRows := len(controlLines)
	approvalRows := btoi(model.ApprovalPending)
	projectLabel := model.ProjectLocation.label(width - 2)
	projectRows := btoi(projectLabel != "")
	composerText := sanitizeChatViewText(model.Composer)
	composerLines, cursorLine, cursorColumn := wrapChatComposer(composerText, model.CursorLine, model.CursorColumn, max(1, width-4))
	queueReserve := 0
	if len(model.QueuedPrompts) > 0 {
		queueReserve = 1
	}
	maxInputRows := max(1, min(4, height-controlRows-approvalRows-2-queueReserve-projectRows))
	inputRows := max(1, min(maxInputRows, len(composerLines)))
	composerRows := inputRows + 2
	spare := max(0, height-controlRows-approvalRows-composerRows-projectRows)
	queueRows := min(min(chatQueueViewRowLimit, len(model.QueuedPrompts)), spare)
	agentLimit := len(model.Agents)
	if short {
		agentLimit = min(agentLimit, 2) // the viewed agent comes first when it matters
	}
	// Keep at least three transcript rows for the strip to sit above.
	agentRows := min(agentLimit, max(0, spare-queueRows-3))
	queueRows += agentRows // the strip shares the queue's place in the layout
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
	visibleTranscript, _, _ := chatTranscriptWindow(transcript, transcriptRows, model.ScrollOffset)
	frame.TranscriptRows = transcriptRows
	// Counted after short screens collapse blank lines, so it matches what
	// is shown.
	frame.MaxScrollOffset = max(0, len(transcript)-transcriptRows)

	row := 0
	for i := 0; i < transcriptRows; i++ {
		line := chatViewLine{kind: "blank"}
		if i < len(visibleTranscript) {
			line = visibleTranscript[i]
		}
		frame.Lines[row] = paintChatTranscriptLine(" ", line, width, palette, color)
		frame.Twinkle = frame.Twinkle || line.kind == "welcome-mark"
		if line.action != "" {
			frame.Targets = append(frame.Targets, chatTapTarget{row: row, from: 0, to: width, action: line.action})
		}
		row++
	}
	row += separatorRows
	if activityRows > 0 {
		line := chatActivityViewLine(model)
		frame.Lines[row] = paintChatActivity(chatViewLine{text: " " + fitChatView(line.text, width-2), kind: line.kind}, model, width, palette, color)
		row++
	}
	for _, line := range chatQueueWindow(model.QueuedPrompts, queueRows-agentRows) {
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
	choiceStart := chatCompletionWindow(model.Suggestions, completionRows)
	for i := 0; i < completionRows; i++ {
		choice := model.Suggestions[choiceStart+i]
		text := "  " + textutil.SanitizeText(choice.Value)
		if choice.Description != "" {
			text += "  ·  " + textutil.SanitizeText(choice.Description)
		}
		marker := "  "
		if choice.Selected {
			marker = "› "
		}
		frame.Lines[row] = paintChatViewLine(marker+fitChatView(text, width-4), "completion", "", choice.Selected, width, palette, color)
		frame.Targets = append(frame.Targets, chatTapTarget{row: row, from: 0, to: width, action: "suggestion:" + strconv.Itoa(choiceStart+i)})
		row++
	}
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
	composerLabel, sendLabel := chatComposerLabels(model)
	if model.VimMode != chatVimOff {
		composerLabel = string(model.VimMode) + composerLabel
	}
	frame.Lines[row] = paintChatViewLine(chatComposerBorder(width, "╭", "╮", composerLabel, visibleStart > 0), "composer-border", "", false, width, palette, color)
	row++
	innerWidth := max(1, width-4)
	for i := 0; i < inputRows; i++ {
		content := ""
		if i < len(composerParts) {
			content = composerParts[i]
		}
		// The prompt marker sits in the left margin of the message's first line.
		margin := "  "
		if visibleStart+i == 0 {
			margin = chatPromptMarker + " "
		}
		frame.Lines[row] = paintChatViewLine(margin+fitChatView(content, innerWidth)+"  ", "composer", "", false, width, palette, color)
		row++
	}
	if short {
		// The controls ride in the bottom border: tap the model or reasoning.
		more := visibleStart+inputRows < len(composerLines)
		sendLabel, controlModel = fitChatBorderControls(width-4-2*btoi(more), strings.TrimSpace(sendLabel), controlModel, controlReasoning,
			textutil.SanitizeText(model.ControlContext), hostControl, autoMode)
	}
	bottom := chatComposerBorder(width, "╰", "╯", sendLabel, visibleStart+inputRows < len(composerLines))
	frame.Lines[row] = paintChatViewLine(bottom, "composer-border", "", false, width, palette, color)
	if short {
		frame.addTarget(row, bottom, controlModel, "model")
		frame.addTarget(row, bottom, controlReasoning, "reasoning")
		frame.addTarget(row, bottom, autoMode, "auto")
		frame.addTarget(row, bottom, hostControl, "remote")
	}
	row++
	for _, control := range controlLines {
		line := " " + fitChatView(control, width-2)
		frame.Lines[row] = paintChatViewLine(line, "controls", "", false, width, palette, color)
		frame.addTarget(row, line, "◈ "+controlModel, "model")
		frame.addTargetAfter(row, line, "◈ "+controlModel, controlReasoning, "reasoning")
		frame.addTarget(row, line, autoMode, "auto")
		frame.addTarget(row, line, hostControl, "remote")
		row++
	}

	if cursorLine >= visibleStart && cursorLine < visibleStart+inputRows {
		frame.CursorRow = composerStart + 1 + cursorLine - visibleStart
		frame.CursorCol = min(width-1, 2+max(0, cursorColumn))
	}
	return frame
}

func centerChatViewText(text string, width int) string {
	return strings.Repeat(" ", max(0, (width-uniseg.StringWidth(text))/2)) + text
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
// as "◈ Opus 5.5 · High", and returns the model's text as shown.
func chatModelControl(model, reasoning string) (modelText, control string) {
	return model, "◈ " + model + " · " + reasoning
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

func unisegStringWidth(text string) int { return uniseg.StringWidth(text) }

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

func chatComposerLabels(model chatViewModel) (string, string) {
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
