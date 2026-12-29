package jara

import (
	"io"
	"strings"
)

// chatTerminalMaxPending bounds the alerts and copied text kept while the
// terminal does not take output.
const chatTerminalMaxPending = 4 << 20

// chatTerminalWriter writes to the terminal beside the window's loop, so a
// stalled link, whose writes block, does not hold up keys. It writes one
// thing at a time. Frames are never queued: while a write runs the window
// stays dirty, and the next frame is made from what is current when the
// write ends. Only the loop calls its methods.
type chatTerminalWriter struct {
	output  io.Writer
	done    chan error // each write's result; nil writes in place
	busy    bool
	pending strings.Builder // sequences to write after the current write
}

// write writes data, after the current write if there is one.
func (w *chatTerminalWriter) write(data string) error {
	switch {
	case data == "":
		return nil
	case w.done == nil:
		_, err := io.WriteString(w.output, data)
		return err
	case w.busy:
		if w.pending.Len()+len(data) <= chatTerminalMaxPending {
			w.pending.WriteString(data)
		}
		return nil
	}
	w.busy = true
	output, done := w.output, w.done
	go func() {
		_, err := io.WriteString(output, data)
		done <- err
	}()
	return nil
}

// finished takes the result received from done and writes what waited.
func (w *chatTerminalWriter) finished(err error) error {
	w.busy = false
	data := w.pending.String()
	w.pending.Reset()
	if err != nil {
		return err
	}
	return w.write(data)
}

// wait returns once everything is written, before something else uses the
// terminal.
func (w *chatTerminalWriter) wait() error {
	for w.busy {
		if err := w.finished(<-w.done); err != nil {
			return err
		}
	}
	return nil
}
