package jara

import (
	"encoding/base64"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Dragging over the window selects text: the cells between where the drag
// started and where it is now, row by row as a terminal selects, shown in
// reverse video. Releasing copies them to the clipboard with OSC 52, which
// reaches the clipboard of the terminal's own machine, over SSH too; a
// press released where it started is a tap.

// chatSelection is a selection by screen cell, from zero.
type chatSelection struct {
	anchor, head [2]int // column, row
	dragging     bool   // the button is down
	moved        bool   // the drag left the cell it started on
}

// chatCopiedShown is how long "Copied" shows after a selection is copied.
const chatCopiedShown = 2 * time.Second

// selectMouse follows a press, drag or release. It reports whether it used
// the event; a release that did not move becomes a tap at the press.
func (t *chatTerminal) selectMouse(event *chatTerminalKeyEvent) bool {
	switch {
	case event.press != nil:
		t.selection = &chatSelection{anchor: *event.press, head: *event.press, dragging: true}
		t.dirty = true
		return true
	case event.drag != nil:
		s := t.selection
		if s == nil || !s.dragging {
			return true
		}
		if *event.drag != s.head {
			s.head, s.moved, t.dirty = *event.drag, s.moved || *event.drag != s.anchor, true
		}
		return true
	case event.release != nil:
		s := t.selection
		if s == nil || !s.dragging {
			return true
		}
		s.dragging, t.dirty = false, true
		if !s.moved {
			t.selection = nil
			event.release, event.tap = nil, &s.anchor
			return false
		}
		if text := chatSelectedText(t.targets.Lines, *s); text != "" {
			t.copyToClipboard(text)
			t.copied = fmt.Sprintf("Copied %d characters", len([]rune(text)))
			t.copiedAt = time.Now()
		}
		return true
	}
	if t.selection != nil && !t.selection.dragging {
		t.selection, t.dirty = nil, true // any other key or scroll lets it go
	}
	return false
}

// ordered is the selection from its first cell to its last.
func (s chatSelection) ordered() (from, to [2]int) {
	from, to = s.anchor, s.head
	if to[1] < from[1] || to[1] == from[1] && to[0] < from[0] {
		from, to = to, from
	}
	return from, to
}

// columns are the cells of row the selection covers, [first, last].
func (s chatSelection) columns(row int) (first, last int, ok bool) {
	from, to := s.ordered()
	if row < from[1] || row > to[1] {
		return 0, 0, false
	}
	first, last = 0, 1<<30
	if row == from[1] {
		first = from[0]
	}
	if row == to[1] {
		last = to[0]
	}
	return first, last, true
}

// chatSelectedText is the text the selection covers in the frame's rows,
// without colors or trailing blanks.
func chatSelectedText(lines []string, s chatSelection) string {
	var rows []string
	var cells []chatCell
	for row, line := range lines {
		first, last, ok := s.columns(row)
		if !ok {
			continue
		}
		var parsed bool
		cells, parsed = parseChatRow(line, cells[:0])
		if !parsed {
			continue
		}
		var b strings.Builder
		column := 0
		for _, c := range cells {
			if column >= first && column <= last {
				b.WriteString(c.text)
			}
			column += c.width
		}
		rows = append(rows, strings.TrimRight(b.String(), " "))
	}
	return strings.Trim(strings.Join(rows, "\n"), "\n")
}

// highlightSelection shows the selection in reverse video.
func highlightSelection(lines []string, s chatSelection) {
	var cells []chatCell
	for row := range lines {
		first, last, ok := s.columns(row)
		if !ok {
			continue
		}
		var parsed bool
		if cells, parsed = parseChatRow(lines[row], cells[:0]); !parsed {
			continue
		}
		column := 0
		for i := range cells {
			if column >= first && column <= last {
				cells[i].style.attrs |= 1 << 7
			}
			column += cells[i].width
		}
		lines[row] = paintChatCells(cells)
	}
}

// overlayChatNotice writes text at the end of the last row, accented.
func overlayChatNotice(lines []string, text string, palette menuPalette, color bool) {
	if len(lines) == 0 {
		return
	}
	last := len(lines) - 1
	cells, ok := parseChatRow(lines[last], nil)
	width := chatCellsWidth(cells)
	text = " " + text + " "
	if !ok || width < len(text)+2 {
		return
	}
	style := chatCellStyle{attrs: 1 << 7}
	if color {
		style = chatCellStyle{fg: "38;2;" + palette.canvas, bg: "48;2;" + palette.accent, attrs: 1 << 1}
	}
	var kept []chatCell
	column := 0
	for _, c := range cells {
		if column+c.width > width-len(text) {
			break
		}
		kept, column = append(kept, c), column+c.width
	}
	for ; column < width-len(text); column++ {
		kept = append(kept, chatCell{text: " ", width: 1})
	}
	for _, r := range text {
		kept = append(kept, chatCell{text: string(r), width: 1, style: style})
	}
	lines[last] = paintChatCells(kept)
}

// paintChatCells writes cells back as a painted row.
func paintChatCells(cells []chatCell) string {
	var b strings.Builder
	var current chatCellStyle
	for i, c := range cells {
		if i == 0 || c.style != current {
			b.WriteString(c.style.sgr())
			current = c.style
		}
		b.WriteString(c.text)
	}
	b.WriteString("\x1b[0m")
	return b.String()
}

// chatClipboardCommands copy their input on a desktop; tests clear it.
var chatClipboardCommands = [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}}

// copyToClipboard puts text on the clipboard: OSC 52 for the terminal,
// and on a desktop of its own wl-copy or xclip for terminals without it.
func (t *chatTerminal) copyToClipboard(text string) {
	_, _ = fmt.Fprintf(t.output, "\x1b]52;c;%s\x07", base64.StdEncoding.EncodeToString([]byte(text)))
	if t.remote {
		return
	}
	for _, command := range chatClipboardCommands {
		if _, err := exec.LookPath(command[0]); err != nil {
			continue
		}
		cmd := exec.Command(command[0], command[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if cmd.Start() == nil {
			go func() { _ = cmd.Wait() }()
			return
		}
	}
}

// paintSelection shows the selection and the copy notice on a frame about
// to be drawn; t.targets keeps the plain one, for copying.
func (t *chatTerminal) paintSelection(frame *chatFrame, now time.Time) {
	if t.selection == nil && t.copied == "" {
		return
	}
	frame.Lines = append([]string(nil), frame.Lines...)
	if s := t.selection; s != nil && s.moved {
		highlightSelection(frame.Lines, *s)
	}
	if t.copied != "" {
		if now.Sub(t.copiedAt) > chatCopiedShown {
			t.copied = ""
			return
		}
		overlayChatNotice(frame.Lines, t.copied, t.palette, chatColorAllowed())
		t.dirty = true // to take it away again
	}
}
