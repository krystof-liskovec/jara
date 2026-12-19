package jara

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestComposerKeysParse(t *testing.T) {
	parser := newChatTerminalKeyParser(1024)
	for _, sequence := range []string{"\x07", "\x1b[103;5u", "\x1b[103;5:1u", "\x1b[27;5;103~"} {
		events := parser.feed([]byte(sequence))
		if len(events) != 1 || events[0].input == nil || events[0].input.Key != chatEditorExternalEditor {
			t.Fatalf("%q gave %+v, want Ctrl+G", sequence, events)
		}
	}
	if events := parser.feed([]byte("\x01")); len(events) != 0 {
		t.Fatalf("other control keys do nothing: %+v", events)
	}
}

// editWithFakeEditor runs Ctrl+G with $EDITOR set to a script whose body
// edits "$1", and returns what the terminal was sent.
func editWithFakeEditor(t *testing.T, term *chatTerminal, script string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "editor")
	if err := os.WriteFile(path, []byte("#!/bin/sh\ncp \"$1\" \""+dir+"/seen\"\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", path)
	output, err := os.Create(filepath.Join(dir, "screen"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { output.Close() })
	term.output, term.host = output, &chatTerminalHost{}
	typeChatKeys(t, term, "\x07")
	if !term.handoff {
		t.Fatal("Ctrl+G should hand the terminal to the editor")
	}
	if err := term.draw(); err != nil {
		t.Fatal(err)
	}
	select {
	case apply := <-term.u.background:
		apply()
	case <-time.After(10 * time.Second):
		t.Fatal("the editor did not finish")
	}
	if term.handoff || !term.dirty {
		t.Fatal("the window should take the terminal back and redraw")
	}
	if seen, err := os.ReadFile(filepath.Join(dir, "seen")); err != nil || string(seen) != "draft text" {
		t.Fatalf("the editor got %q (%v), want the input box's text", seen, err)
	}
	screen, err := os.ReadFile(output.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(screen)
}

func TestCtrlGEditsTheInputInAnEditor(t *testing.T) {
	term, wire := newTestChatTerminal(t)
	term.editor.SetText("draft text")
	screen := editWithFakeEditor(t, term, `printf 'edited prompt\nsecond line\n' > "$1"`)
	if got := term.editor.Text(); got != "edited prompt\nsecond line" {
		t.Fatalf("input box = %q", got)
	}
	if wire.Len() != 0 {
		t.Fatalf("the edited prompt must not be sent: %s", wire)
	}
	if screen != chatTerminalLeaveModes+chatTerminalEnterModes {
		t.Fatalf("terminal got %q, want the window's modes left and then entered again, with nothing drawn between", screen)
	}
	if !strings.Contains(chatTerminalLeaveModes, "\x1b[?1049l") || !strings.Contains(chatTerminalLeaveModes, "\x1b[<u") ||
		!strings.Contains(chatTerminalLeaveModes, "\x1b[?2004l") || !strings.Contains(chatTerminalLeaveModes, "\x1b[?1000l") {
		t.Fatal("leaving should end the alternate screen, kitty keys, bracketed paste and the mouse")
	}
	if err := term.draw(); err != nil {
		t.Fatal(err)
	}
}

func TestCtrlGKeepsTheInputWhenTheEditorFailsOrEmptiesIt(t *testing.T) {
	for name, script := range map[string]string{
		"failed": `printf 'ignored' > "$1"; exit 3`,
		"empty":  `: > "$1"`,
	} {
		t.Run(name, func(t *testing.T) {
			term, _ := newTestChatTerminal(t)
			term.editor.SetText("draft text")
			editWithFakeEditor(t, term, script)
			if got := term.editor.Text(); got != "draft text" {
				t.Fatalf("input box = %q, want it unchanged", got)
			}
			if markdown := term.transcript.ChatMarkdown(); markdown != "" {
				t.Fatalf("notes are not part of the conversation: %q", markdown)
			}
			if text := term.transcript.entries[len(term.transcript.entries)-1].text.String(); !strings.Contains(text, "unchanged") {
				t.Fatalf("note = %q", text)
			}
		})
	}
}
