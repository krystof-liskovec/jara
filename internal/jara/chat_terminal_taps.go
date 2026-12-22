package jara

import (
	"strconv"
	"strings"
	"time"
)

// tap runs the control under a click or tap: the model, reasoning and
// auto-mode labels, menu entries, the approval buttons, the changed-files
// label, and tool call rows.
func (t *chatTerminal) tap(column, row int) (done bool, err error) {
	action := t.targets.target(row, column)
	if t.help != nil {
		t.tapHelp(action) // the panel is modal: a tap outside closes it
		return false, nil
	}
	if t.sessionPicker {
		t.tapResume(action) // so is the resume panel
		return false, nil
	}
	if t.info != nil {
		t.tapInfo(action) // and the /status panel
		return false, nil
	}
	if action == "" {
		return false, nil
	}
	t.dirty = true
	switch {
	case action == "model" || action == "reasoning":
		t.openPicker(action)
	case action == "auto":
		t.u.toggleAutoMode()
	case action == "tasks":
		t.u.toggleTaskPlan()
	case action == "remote":
		return t.submit("/remote") // the menu of places
	case action == "approve" || action == "deny" || action == "restart":
		return t.u.line("/" + action)
	case action == "diff":
		t.u.runChatDiffCommand()
		t.scroll(0)
	case action == "follow":
		t.scroll(0)
	case action == "diff-close":
		t.u.diff.hideOnScreen()
	case action == "diff-ask":
		if t.u.diff.fullScreen() {
			t.u.diff.hideOnScreen() // back to the input box
		}
		t.askAboutChanges()
	case strings.HasPrefix(action, "agent:"):
		id := strings.TrimPrefix(action, "agent:")
		t.showAgent(func() { t.u.showChatAgent(id) })
	case strings.HasPrefix(action, "suggestion:"):
		index, _ := strconv.Atoi(strings.TrimPrefix(action, "suggestion:"))
		return t.tapSuggestion(index)
	case strings.HasPrefix(action, "tool:"):
		t.toggleToolCall(strings.TrimPrefix(action, "tool:"))
	}
	return false, nil
}

// toggleToolCall opens or closes a tool call's output. The clicked row stays
// where it was on screen when it can; the output opens below it.
func (t *chatTerminal) toggleToolCall(key string) {
	out := t.transcript
	if t.u.viewedAgent() != nil && t.agents.view != nil {
		out = t.agents.view
	}
	rows := t.targets.TranscriptRows
	if out.width == 0 || rows == 0 {
		out.toggleTool(key)
		return
	}
	before := len(out.transcriptLines(out.width))
	if !out.toggleTool(key) {
		return
	}
	// Keep the first visible row; the scroll offset counts up from the end.
	start := max(0, before-rows-t.scrollOffset)
	after := len(out.transcriptLines(out.width))
	t.scroll(max(0, after-rows-start))
	t.follow.rows = after // the opened rows are no new output
}

// chatApprovalGrace is how long after an approval appears its shortcut keys
// are ignored, so a keystroke already on its way cannot answer it unseen.
const chatApprovalGrace = 400 * time.Millisecond

// chatApprovalIgnored is chatApprovalKey's answer for a shortcut pressed
// within chatApprovalGrace: the key is dropped.
const chatApprovalIgnored = "ignored"

// chatApprovalKey answers a pending approval with Enter or a single y or n
// typed into an empty input box.
func chatApprovalKey(u *chatUI, editor *chatEditor, input chatEditorInput) string {
	if len(u.approvals) == 0 || editor.Text() != "" {
		return ""
	}
	answer := ""
	if input.Key == chatEditorEnter {
		answer = "/approve"
	} else if input.Key == chatEditorText {
		answer = map[string]string{"y": "/approve", "n": "/deny"}[strings.ToLower(input.Text)]
	}
	if answer != "" && time.Since(u.approvalShownAt) < chatApprovalGrace {
		return chatApprovalIgnored
	}
	return answer
}

// tapSuggestion chooses a menu entry as Enter would after selecting it.
func (t *chatTerminal) tapSuggestion(index int) (done bool, err error) {
	choices := t.suggestions()
	if index >= 0 && index < len(choices) && choices[index].Pinned && t.picker.active() {
		t.picker.stepEffort(t.u, 1, true)
		return false, nil
	}
	if index < 0 || index >= len(choices) || choices[index].Total == 0 {
		return false, nil // a heading, not a choice
	}
	choice := choices[index]
	switch {
	case t.picker.active():
		t.picker.selected = choice.Index
		t.handlePickerKey(chatEditorInput{Key: chatEditorEnter})
		if line := t.u.pendingLine; line != "" { // a menu choice that runs a command
			t.u.pendingLine = ""
			return t.submit(line)
		}
	default:
		if _, ok := t.questionChoices(); ok {
			t.question.cursor = choice.Index
			// A tapped option is the answer; text in the box stays there.
			if menu, question, _, ok := t.questionMenu(); ok && t.editor.Text() != "" {
				if _, other, _ := chatQuestionRows(question); choice.Index != other {
					menu.draft = true
				}
			}
			_, err = t.handleQuestionKey(chatEditorInput{Key: chatEditorEnter})
			t.dirty = true
			return false, err
		}
		if t.editor.ApplyCompletion(choice.Index) {
			t.u.noteChatComposer(t.editor.Text(), t.editor.CursorByte())
		}
	}
	return false, nil
}

// askAboutChanges starts a question about the changes pane's files in the
// input box, keeping anything already typed.
func (t *chatTerminal) askAboutChanges() {
	question := chatDiffQuestion(&t.u.diff)
	if question == "" {
		return
	}
	text := t.editor.Text()
	if !strings.HasPrefix(text, question) {
		text = question + text
	}
	t.editor.SetText(text)
	t.u.noteChatComposer(t.editor.Text(), t.editor.CursorByte())
	t.scroll(0)
}

// handleFullScreenDiffKey routes keys while the changes cover the screen:
// scrolling moves the diff, Escape closes it, and other keys close it and
// then act as usual. It reports whether the key was used up.
func (t *chatTerminal) handleFullScreenDiffKey(event chatTerminalKeyEvent) bool {
	d := &t.u.diff
	t.dirty = true
	switch {
	case event.scrollRows != 0:
		d.scroll = max(0, d.scroll+event.scrollRows)
	case event.scroll != 0:
		d.scroll = max(0, d.scroll+event.scroll*max(1, d.screenHeight/2))
	case event.returnToLive:
		d.scroll = 0
	case event.paneScroll != 0, event.diffPane, event.tap != nil, event.interrupt:
		return false // handled as usual: scroll, F4, taps, Ctrl+C
	case event.input != nil && event.input.Key == chatEditorEscape:
		d.hideOnScreen()
	default:
		d.hideOnScreen()
		return false
	}
	return true
}
