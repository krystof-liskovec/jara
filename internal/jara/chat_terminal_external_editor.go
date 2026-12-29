package jara

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/term"
)

// Ctrl+G edits the input box in $VISUAL or $EDITOR (vi or nano when neither
// is set). The window hands the terminal over: it stops reading keys, leaves
// the alternate screen, turns off the mouse, bracketed paste and the kitty
// keyboard protocol, and restores the terminal's normal mode. The editor
// runs on the machine running the window, over SSH too. When it exits, the
// window takes the terminal back and the edited text replaces the input
// box's, unsent. An editor that fails, or an empty file, leaves the input as
// it was. Messages keep arriving meanwhile; the screen is redrawn after.

const (
	chatTerminalEnterModes = "\x1b[?1049h\x1b[?25l\x1b[2 q\x1b[?2004h\x1b[?1000h\x1b[?1002h\x1b[?1006h\x1b[>1u\x1b[>4;2m"
	chatTerminalLeaveModes = "\x1b[?1006l\x1b[?1002l\x1b[?1000l\x1b[>4;0m\x1b[<u\x1b[?2026l\x1b[?2004l\x1b[0 q\x1b[?25h\x1b[?1049l"
)

// chatTerminalHost is the terminal the window runs in, which it can hand to
// another program and take back. Without input (in tests) only the escape
// sequences are written.
type chatTerminalHost struct {
	input  *os.File
	normal *term.State // the terminal's mode before the window made it raw
	chunks chan []byte
	errs   chan error
	stop   func() // stops the key reader; nil while it is stopped
}

func (h *chatTerminalHost) stopReader() {
	if h.stop != nil {
		h.stop()
		h.stop = nil
	}
}

// release stops reading keys and puts the terminal back as it was before
// the window opened.
func (h *chatTerminalHost) release(output io.Writer) error {
	h.stopReader()
	_, err := io.WriteString(output, chatTerminalLeaveModes)
	if h.input != nil && h.normal != nil {
		if restoreErr := term.Restore(int(h.input.Fd()), h.normal); err == nil {
			err = restoreErr
		}
	}
	return err
}

// reclaim makes the terminal raw again, enters the window's screen and
// modes, and reads keys again.
func (h *chatTerminalHost) reclaim(output io.Writer) error {
	if h.input != nil {
		if _, err := term.MakeRaw(int(h.input.Fd())); err != nil {
			return err
		}
	}
	if _, err := io.WriteString(output, chatTerminalEnterModes); err != nil {
		return err
	}
	if h.input == nil || h.chunks == nil {
		return nil
	}
	stop, err := startChatTerminalReader(h.input, h.chunks, h.errs)
	h.stop = stop
	return err
}

// chatExternalEditorCommand is the shell command that edits a file given as
// its argument: $VISUAL, $EDITOR, or vi or nano when installed.
func chatExternalEditorCommand() string {
	for _, name := range []string{"VISUAL", "EDITOR"} {
		if command := strings.TrimSpace(os.Getenv(name)); command != "" {
			return command
		}
	}
	for _, name := range []string{"vi", "nano"} {
		if path, err := exec.LookPath(name); err == nil {
			return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
		}
	}
	return ""
}

func (t *chatTerminal) openExternalEditor() error {
	t.dirty = true
	note := func(text string) { t.transcript.append("system", text+"\n") }
	switch {
	case t.handoff:
		return nil
	case t.host == nil:
		note("Editing in an editor works in the interactive window.")
		return nil
	case t.editor.private:
		note("This input is secret, so it is not written to a file for an editor.")
		return nil
	}
	command := chatExternalEditorCommand()
	if command == "" {
		note("No editor found: set $VISUAL or $EDITOR.")
		return nil
	}
	file, err := os.CreateTemp("", "jara-prompt-*.md")
	if err != nil {
		note("Could not create a file for the editor: " + err.Error())
		return nil
	}
	path, original := file.Name(), t.editor.Text()
	_, err = file.WriteString(original)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		note("Could not write the file for the editor: " + err.Error())
		return nil
	}
	err = t.writer.wait()
	if err == nil {
		err = t.host.release(t.output)
	}
	if err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("hand the terminal to the editor: %w", err)
	}
	t.handoff = true
	// The shell splits the command, so "code --wait" works; the file is
	// passed as an argument, never as part of the command text.
	cmd := exec.Command("sh", "-c", command+` "$1"`, "jara-editor", path)
	cmd.Stdout, cmd.Stderr = t.output, t.output
	if t.host.input != nil {
		cmd.Stdin = t.host.input
	}
	u := t.u
	if u.background == nil {
		u.background = make(chan func(), 4)
	}
	background := u.background
	go func() {
		runErr := cmd.Run()
		data, readErr := os.ReadFile(path)
		_ = os.Remove(path)
		background <- func() { t.finishExternalEditor(original, string(data), runErr, readErr) }
	}()
	return nil
}

// finishExternalEditor takes the terminal back and puts the edited text in
// the input box.
func (t *chatTerminal) finishExternalEditor(original, edited string, runErr, readErr error) {
	t.handoff, t.dirty = false, true
	t.screen = chatScreenState{} // the next frame redraws everything
	err := t.writer.wait()       // an alert may have come meanwhile
	if err == nil {
		err = t.host.reclaim(t.output)
	}
	if err != nil {
		t.handoffErr = fmt.Errorf("take the terminal back from the editor: %w", err)
		return
	}
	note := func(text string) { t.transcript.append("system", text+"\n") }
	edited = strings.TrimRight(edited, "\r\n")
	switch {
	case runErr != nil:
		note("The editor failed (" + runErr.Error() + "); the input box is unchanged.")
	case readErr != nil:
		note("Could not read the edited prompt: " + readErr.Error())
	case strings.TrimSpace(edited) == "":
		if original != "" {
			note("The edited prompt was empty; the input box is unchanged.")
		}
	case edited != original:
		t.editor.SetText(edited)
		t.u.noteChatComposer(t.editor.Text(), t.editor.CursorByte())
	}
}
