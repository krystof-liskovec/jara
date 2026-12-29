package jara

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Dragging over the window highlights the cells and releasing copies them
// with OSC 52; a press released where it started stays a tap.
func TestDraggingCopiesTheSelection(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	path := filepath.Join(t.TempDir(), "out")
	output, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	term.output, term.writer.output = output, output
	term.targets = chatFrame{Lines: []string{
		"\x1b[0;1mjara\x1b[0m › demo   ",
		"  first line of the answer  ",
		"  second line ✓ done        ",
	}}
	typeChatKeys(t, term, "\x1b[<0;9;2M\x1b[<32;12;2M\x1b[<32;9;3M\x1b[<0;9;3m")
	written, _ := os.ReadFile(path)
	_, encoded, ok := strings.Cut(string(written), "\x1b]52;c;")
	encoded, _, _ = strings.Cut(encoded, "\x07")
	copied, _ := base64.StdEncoding.DecodeString(encoded)
	if !ok || string(copied) != "line of the answer\n  second" {
		t.Fatalf("copied %q (wrote %q)", copied, written)
	}
	if term.copied == "" || term.selection == nil || term.selection.dragging {
		t.Fatalf("after the copy: %q %+v", term.copied, term.selection)
	}
	frame := term.targets
	term.paintSelection(&frame, term.copiedAt)
	if !strings.Contains(frame.Lines[1], "7") || term.targets.Lines[1] != "  first line of the answer  " {
		t.Fatalf("the selection is not shown, or the plain frame changed: %q", frame.Lines[1])
	}
	typeChatKeys(t, term, "x")
	if term.selection != nil {
		t.Fatal("a key did not let the selection go")
	}

	term.targets = chatFrame{Lines: []string{"", "", "", "", "", ""}, Targets: []chatTapTarget{{row: 5, from: 0, to: 20, action: "follow"}}}
	term.scrollOffset = 4
	typeChatKeys(t, term, "\x1b[<0;3;6M\x1b[<0;3;6m")
	if term.scrollOffset != 0 || term.selection != nil {
		t.Fatalf("a tap did not act as one: offset %d, selection %+v", term.scrollOffset, term.selection)
	}
}

func TestTheCopyNoticeShowsOnTheLastRow(t *testing.T) {
	lines := []string{"a", strings.Repeat(" ", 40)}
	overlayChatNotice(lines, "Copied 12 characters", menuPalette{}, false)
	if got := chatSelectedText(lines, chatSelection{anchor: [2]int{0, 1}, head: [2]int{39, 1}}); got != strings.Repeat(" ", 19)+"Copied 12 characters" {
		t.Fatalf("last row: %q", got)
	}
}

// /copy copies the last answer, and /copy code its code blocks.
func TestCopyCopiesTheLastAnswerAndItsCode(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	path := filepath.Join(t.TempDir(), "out")
	output, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	term.output, term.writer.output = output, output
	copied := func() string {
		written, _ := os.ReadFile(path)
		parts := strings.Split(string(written), "\x1b]52;c;")
		encoded, _, _ := strings.Cut(parts[len(parts)-1], "\x07")
		text, _ := base64.StdEncoding.DecodeString(encoded)
		return string(text)
	}
	term.copyCommand("")
	if term.copied != "No answer to copy yet" {
		t.Fatalf("before an answer: %q", term.copied)
	}
	term.transcript.append("assistant", "An older answer.\n")
	term.transcript.append("user", "and the tests?\n")
	answer := "Run them:\n\n```sh\ngo test ./...\n```\n\nThen:\n\n~~~go\nfunc x() {}\n~~~\n"
	term.transcript.append("assistant", answer)
	for _, c := range []struct{ args, want, notice string }{
		{"", strings.TrimSpace(answer), "Copied the answer"},
		{"code 1", "go test ./...", "Copied code block 1"},
	} {
		term.copyCommand(c.args)
		if got := copied(); got != c.want || !strings.HasPrefix(term.copied, c.notice) {
			t.Errorf("/copy %s: %q, %q", c.args, got, term.copied)
		}
	}
	// With more than one block, /copy code asks which, the last first.
	typeChatKeys(t, term, "/copy code\r")
	if got := pickerRows(term); got != "Copy a code block|go test ./...|>func x() {}" {
		t.Fatalf("/copy code menu: %s", got)
	}
	typeChatKeys(t, term, "\r")
	if got := copied(); got != "func x() {}" || term.picker.active() || !strings.HasPrefix(term.copied, "Copied code block 2") {
		t.Fatalf("Enter copies the chosen block: %q, %q", got, term.copied)
	}
	term.copyCommand("code 3")
	if term.copied != "The last answer has code blocks 1 to 2" {
		t.Fatalf("/copy code 3: %q", term.copied)
	}
}
