package jara

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

type chatChannelWriter chan string

func (w chatChannelWriter) Write(b []byte) (int, error) { w <- string(b); return len(b), nil }

// A terminal nobody reads stands for a stalled link: keys must still work.
func TestChatTerminalKeysWorkWhileOutputStalls(t *testing.T) {
	open := func() (master, slave *os.File) {
		master, slave, err := pty.Open()
		if err != nil {
			t.Skip("no pseudo-terminal:", err)
		}
		t.Cleanup(func() { _ = master.Close(); _ = slave.Close() })
		return master, slave
	}
	keys, input := open()
	screen, output := open()
	// A frame far larger than the terminal's buffer blocks its write.
	if err := pty.Setsize(output, &pty.Winsize{Rows: 300, Cols: 500}); err != nil {
		t.Fatal(err)
	}
	var out, unused bytes.Buffer
	u := newChatCommandTestUI(&out, &unused)
	wire := make(chatChannelWriter, 256)
	u.c.encoder = json.NewEncoder(wire)
	u.connected, u.persistentSession = true, true
	ended := make(chan error, 1)
	go func() { ended <- chatTerminalLoop(u, input, output) }()

	time.Sleep(200 * time.Millisecond)               // the first frame is stuck by now
	if _, err := keys.Write([]byte{4}); err != nil { // Ctrl+D detaches
		t.Fatal(err)
	}
	timeout := time.After(5 * time.Second)
	for detached := false; !detached; {
		select {
		case message := <-wire:
			detached = strings.Contains(message, "jara/detach")
		case <-timeout:
			go func() { _, _ = io.Copy(io.Discard, screen) }()
			t.Fatal("the key waited for the stalled terminal")
		}
	}
	select {
	case err := <-ended:
		t.Fatalf("the window ended with its frame unwritten: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	go func() { _, _ = io.Copy(io.Discard, screen) }() // the link recovers
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the window did not end once the terminal recovered")
	}
}

func TestChatTerminalDrawsLatestFrameAfterStall(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	reader, writer := io.Pipe()
	defer reader.Close()
	term.writer = chatTerminalWriter{output: writer, done: make(chan error, 1)}
	if err := term.redraw(time.Now()); err != nil {
		t.Fatal(err)
	}
	drawn := term.screen.lines[0]
	typeChatKeys(t, term, "typed meanwhile")
	term.u.alert("\a")
	for range 3 {
		if err := term.draw(); err != nil {
			t.Fatal(err)
		}
	}
	if !term.dirty || term.drawDue(time.Now().Add(time.Second)) || term.screen.lines[0] != drawn {
		t.Fatal("a frame was made while the last one was being written")
	}
	written := make(chan string, 1)
	go func() { data, _ := io.ReadAll(reader); written <- string(data) }()
	if err := term.writer.wait(); err != nil {
		t.Fatal(err)
	}
	if !term.drawDue(time.Now().Add(time.Second)) {
		t.Fatal("the current state is not drawn after the stall")
	}
	if err := term.redraw(time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := term.writer.wait(); err != nil {
		t.Fatal(err)
	}
	_ = writer.Close()
	data := <-written
	if bell := strings.Index(data, "\a"); bell < 0 || !strings.Contains(data[bell:], "typed meanwhile") || strings.Count(data, "\x1b[?2026h") != 2 {
		t.Fatalf("want a frame, the alert and one newer frame: %q", data)
	}
}

func TestChatTerminalWriterReportsErrors(t *testing.T) {
	reader, output := io.Pipe()
	gone := errors.New("terminal gone")
	_ = reader.CloseWithError(gone)
	writer := chatTerminalWriter{output: output, done: make(chan error, 1)}
	_ = writer.write("a")
	_ = writer.write("b")
	if err := writer.wait(); !errors.Is(err, gone) || writer.busy {
		t.Fatalf("wait: %v, busy %v", err, writer.busy)
	}
}
