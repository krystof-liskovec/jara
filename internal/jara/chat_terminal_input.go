package jara

import (
	"strings"
)

// handleKey applies one key or paste event; done means the interface exits.
func (t *chatTerminal) handleKey(event chatTerminalKeyEvent) (done bool, err error) {
	u := t.u
	if t.selectMouse(&event) {
		return false, nil
	}
	if handled, err := t.handleComposerKey(event); handled || err != nil {
		return false, err
	}
	if event.leave {
		// Ctrl+D on an empty input box detaches: the window closes and the
		// session keeps running, idle or not, to come back to later. With
		// text typed it deletes the character at the cursor.
		if t.editor.Text() == "" {
			t.dirty = true
			if u.persistentSession {
				return t.submit("/detach")
			}
			return t.submit("/quit")
		}
		event.input = &chatEditorInput{Key: chatEditorDelete}
	}
	if t.handleOverlayKey(event) {
		return false, nil
	}
	if event.input != nil && event.input.Key == chatEditorEscape && !u.diff.fullScreen() {
		return false, t.handleEscape(*event.input, !event.withKey)
	}
	if u.diff.fullScreen() && t.handleFullScreenDiffKey(event) {
		return false, nil
	}
	switch {
	case event.scrollRows != 0:
		t.scroll(t.scrollOffset + event.scrollRows)
		return false, nil
	case event.scroll != 0:
		t.scroll(t.scrollOffset + event.scroll*max(1, heightForChatTerminal(t.output)/2))
		return false, nil
	case event.diffPane || event.paneScroll != 0:
		handleChatPaneKey(&u.diff, event, t.output)
		t.dirty = true
		return false, nil
	case event.returnToLive:
		t.scroll(0)
		return false, nil
	case event.agentStep != 0:
		t.showAgent(func() { u.cycleChatAgentView(event.agentStep) })
		return false, nil
	case event.reasoningStep != 0:
		if err := u.stepChatReasoning(event.reasoningStep); err != nil {
			u.printRole("system", err.Error()+"\n")
		}
		t.dirty = true
		return false, nil
	case event.autoMode:
		u.toggleAutoMode()
		t.dirty = true
		return false, nil
	case event.tasks:
		u.toggleTaskPlan()
		t.dirty = true
		return false, nil
	case event.interrupt:
		return t.interrupt()
	case event.tap != nil:
		return t.tap(event.tap[0], event.tap[1])
	case event.input == nil:
		return false, nil
	}
	input := event.input
	switch input.Key {
	case chatEditorModelPicker:
		t.openPicker("model")
		return false, nil
	case chatEditorReasoningPicker:
		t.openPicker("reasoning")
		return false, nil
	case chatEditorToggleVim:
		t.dirty = true
		return false, u.runChatVimCommand("")
	}
	chatTerminalAttachImages(u, input)
	menuOpen := t.picker.active() || t.sessionPicker || t.queueEditor.active()
	normalTextKey := t.editor.vim == chatVimNormal && input.Key == chatEditorText
	if !normalTextKey {
		if answer := chatApprovalKey(u, t.editor, *input); answer != "" && !(menuOpen && input.Key == chatEditorEnter) {
			t.dirty = true
			if answer == chatApprovalIgnored {
				return false, nil
			}
			return u.line(answer)
		}
		if handled, err := t.handleQuestionKey(*input); handled || err != nil {
			t.dirty = true
			return false, err
		}
	}
	if t.handlePickerKey(*input) {
		t.dirty = true
		if line := u.pendingLine; line != "" { // a menu choice that runs a command
			u.pendingLine = ""
			return t.submit(line)
		}
		return false, nil
	}
	if t.leftOpensSessions(*input) {
		t.dirty = true
		if launcherBehind.Load() {
			return t.submit("/menu") // the launcher lists the sessions
		}
		return t.submit("/resume")
	}
	if t.queueEditor.active() && input.Key == chatEditorEscape {
		t.queueEditor.cancel(u, t.editor)
		t.scroll(0)
		return false, nil
	}
	if t.queueOnTab(*input) {
		t.dirty = true
		return false, nil
	}
	result := t.editor.Apply(*input)
	if result.Changed {
		u.noteChatComposer(t.editor.Text(), t.editor.CursorByte())
	}
	if result.LimitReached || event.limitReached {
		t.transcript.append("system", "Input reached the size limit; the remaining text was omitted.\n")
	}
	t.dirty = t.dirty || result.Changed || result.LimitReached || event.limitReached
	if !result.Submitted {
		return false, nil
	}
	return t.submit(result.Value)
}

func (t *chatTerminal) scroll(offset int) {
	t.scrollOffset, t.dirty = max(0, offset), true
}

func (t *chatTerminal) openPicker(kind string) {
	t.sessionPicker, t.resumePickerPending = false, false
	if err := t.picker.request(t.u, kind); err != nil {
		t.u.pickerRequested = ""
		t.transcript.append("system", chatPickerErrorText("Could not open picker", err)+"\n")
	}
	t.dirty = true
}

// handleEscape applies Escape: it closes or steps back out of whatever is
// open, the innermost first, and switches the Vim composer to Normal mode.
// Without Vim or an open menu, an Escape press (stops) can stop a running
// turn.
func (t *chatTerminal) handleEscape(input chatEditorInput, stops bool) error {
	u := t.u
	t.dirty = true
	switch {
	case u.diff.fullScreen():
		u.diff.hideOnScreen()
		return nil
	case t.handlePickerKey(input):
		return nil
	case t.editor.vimEscape():
		u.noteChatComposer(t.editor.Text(), t.editor.CursorByte())
		return nil
	case t.queueEditor.active():
		t.queueEditor.cancel(u, t.editor)
		t.scroll(0)
		return nil
	}
	if handled, err := t.handleQuestionKey(input); handled || err != nil {
		return err // a note being written stops
	}
	if t.escapeAgent() || len(t.editor.Completions()) > 0 {
		t.editor.Apply(input) // back from a subagent, or suggestions hidden
		return nil
	}
	if _, asking := t.questionChoices(); asking || !stops || t.editor.vim == chatVimNormal || !u.agentTurnActive() {
		return nil
	}
	return u.interrupt()
}

// leftOpensSessions reports whether Left should open the recent sessions,
// or go back to the launcher when one is behind this window: it does on an
// empty input box with no menu or question showing.
func (t *chatTerminal) leftOpensSessions(input chatEditorInput) bool {
	if input.Key != chatEditorLeft || t.editor.Text() != "" || t.queueEditor.active() || t.u.viewedAgent() != nil {
		return false
	}
	_, asking := t.questionChoices()
	return !asking
}

// chatMenuArrow lets Right choose like Enter and Left go back like Escape
// in the dropdown menus.
func chatMenuArrow(input chatEditorInput) chatEditorInput {
	switch input.Key {
	case chatEditorRight:
		input.Key = chatEditorEnter
	case chatEditorLeft:
		input.Key = chatEditorEscape
	}
	return input
}

// handlePickerKey drives an open model, reasoning, default, fallback, or
// rewind picker: typing searches it and 1–9 choose numbered rows. Any other
// key closes it and goes on to the input box.
func (t *chatTerminal) handlePickerKey(input chatEditorInput) bool {
	if !t.picker.active() {
		return false
	}
	if input.Key == chatEditorLeft && t.picker.stepEffort(t.u, -1, false) || input.Key == chatEditorRight && t.picker.stepEffort(t.u, 1, false) {
		return true
	}
	input = chatMenuArrow(input)
	if input.Key == chatEditorDelete && (t.picker.deleteListEntry(t.u) || t.picker.cancelScheduledEntry(t.u)) {
		return true
	}
	used, pick := t.picker.searchKey(t.u, input)
	if pick {
		input.Key = chatEditorEnter
	} else if used {
		return true
	}
	switch input.Key {
	case chatEditorUp:
		t.picker.move(t.u, -1)
	case chatEditorDown:
		t.picker.move(t.u, 1)
	case chatEditorEscape, chatEditorBackspace:
		if t.picker.filter != "" { // Escape clears a search first
			t.picker.filter = ""
		} else if !t.picker.back(t.u) {
			t.picker.close()
		}
	case chatEditorEnter:
		if len(chatPickerShown(t.picker.choices(t.u))) == 0 {
			return true // nothing matches the search
		}
		t.picker.filter = "" // a further step starts unfiltered
		if err := t.picker.choose(t.u); err != nil {
			t.transcript.append("system", err.Error()+"\n")
		}
		t.applyPrefill()
		t.applyAgentViewRequest()
		t.applyQueueEditRequest()
		t.picker.sync(t.u) // a choice that opens another menu
		t.savePrefsIfChanged()
	default:
		t.picker.close()
		return false
	}
	return true
}

// queueOnTab queues the typed prompt with Tab while a turn runs.
func (t *chatTerminal) queueOnTab(input chatEditorInput) bool {
	u, editor := t.u, t.editor
	text := strings.TrimSpace(editor.Text())
	if t.queueEditor.active() || input.Key != chatEditorTab || !u.agentTurnActive() || !u.threadReady ||
		text == "" || strings.HasPrefix(text, "!") || len(editor.Completions()) > 0 {
		return false
	}
	if err := u.queuePrompt(u.thread, editor.Text()); err != nil {
		t.transcript.append("system", err.Error()+"\n")
	} else {
		editor.SetText("") // the queue rows above the input box show it
	}
	return true
}

// submit handles Enter: it saves an edited queued prompt or runs the line.
func (t *chatTerminal) submit(value string) (done bool, err error) {
	u, editor := t.u, t.editor
	defer t.scroll(0)
	if t.queueEditor.active() {
		t.queueEditor.save(u, editor, value)
		return false, nil
	}
	if sent, err := t.submitToAgent(value); sent || err != nil {
		return false, err
	}
	if line := strings.TrimSpace(value); line != "" && !u.composing && t.openOverlayCommand(line) {
		return false, nil
	} else if line != "" {
		isCommand := strings.HasPrefix(line, "/") && !strings.HasPrefix(line, "//")
		wasBusy, wasReady, queuedOffline := u.busy, u.threadReady, u.chatOffline() && !isCommand
		busyControl := wasBusy && (line == "/new" || strings.HasPrefix(line, "/resume ") || line == "/compose")
		if line == "/clear" {
			line, value = "/new", "/new"
		}
		if name, query := splitChatCommand(line); name == "/sessions" {
			// The same panel, searching for the query.
			line, value = "/resume", "/resume"
			defer func() { t.sessionFilter = query }()
		}
		if line == "/resume" {
			t.openResumePanel()
			t.resumePickerPending = true
		}
		previousSessions := u.sessions
		quit, err := u.line(value)
		if err != nil || quit {
			return true, err
		}
		t.applyAgentViewRequest()
		t.picker.sync(u)
		t.applyPrefill()
		t.savePrefsIfChanged() // /vim or /alerts
		if line == "/resume" && u.sessions == previousSessions {
			t.resumePickerPending, t.sessionPicker = false, false
		}
		// A prompt typed during a turn steers it or queues; only one typed
		// before a conversation opens, or a refused busy command, stays.
		if (busyControl || !isCommand && !wasReady) && !queuedOffline {
			editor.SetText(value) // not sent; keep it to send later
		}
	}
	t.applyQueueEditRequest()
	return false, nil
}

// applyQueueEditRequest starts editing the queued prompt a command or menu
// chose.
func (t *chatTerminal) applyQueueEditRequest() {
	if id := t.u.queueEditRequest; id != 0 {
		t.u.queueEditRequest = 0
		if !t.queueEditor.begin(t.u, t.editor, id) {
			t.transcript.append("system", "That queued prompt is no longer available to edit.\n")
		}
	}
}
