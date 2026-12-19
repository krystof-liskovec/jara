// Package termout is how Jara's commands talk in a terminal: a mark and a
// color for the kind of line (✓ done, ✗ failed, ! warning), dim hints under
// it, and commands in `backticks` highlighted. It uses the terminal's own
// 16 colors, so it suits light and dark themes, and prints plain text,
// backticks dropped, when the output is not a terminal or NO_COLOR is set.
package termout

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"
)

const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	red    = "\x1b[31m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
	cyan   = "\x1b[36m"
)

// Printer writes styled lines to one output.
type Printer struct {
	w     io.Writer
	color bool
}

// New prints to w, in color when w is a terminal and NO_COLOR is unset.
func New(w io.Writer) *Printer {
	f, ok := w.(*os.File)
	color := ok && term.IsTerminal(int(f.Fd())) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	return &Printer{w: w, color: color}
}

// Stdout and Stderr are printers for the process's outputs.
func Stdout() *Printer { return New(os.Stdout) }
func Stderr() *Printer { return New(os.Stderr) }

// Plain prints to w without color, as tests and logs want.
func Plain(w io.Writer) *Printer { return &Printer{w: w} }

func (p *Printer) paint(style, text string) string {
	if !p.color || text == "" {
		return text
	}
	return style + text + reset
}

// Text renders `code` spans: highlighted in color, bare otherwise.
func (p *Printer) Text(text string) string {
	parts := strings.Split(text, "`")
	if len(parts)%2 == 0 { // an unmatched backtick: leave the text alone
		return text
	}
	var b strings.Builder
	for i, part := range parts {
		if i%2 == 1 {
			b.WriteString(p.paint(cyan, part))
		} else {
			b.WriteString(part)
		}
	}
	return b.String()
}

func (p *Printer) mark(mark, style, format string, args []any) {
	fmt.Fprintf(p.w, "%s %s\n", p.paint(style+bold, mark), p.Text(fmt.Sprintf(format, args...)))
}

// Success prints a line about something done.
func (p *Printer) Success(format string, args ...any) { p.mark("✓", green, format, args) }

// Warn prints a line that needs attention.
func (p *Printer) Warn(format string, args ...any) { p.mark("!", yellow, format, args) }

// Info prints a plain line.
func (p *Printer) Info(format string, args ...any) {
	fmt.Fprintln(p.w, p.Text(fmt.Sprintf(format, args...)))
}

// Hint prints dim lines, indented, under the line before.
func (p *Printer) Hint(lines ...string) {
	for _, line := range lines {
		if line == "" {
			fmt.Fprintln(p.w)
			continue
		}
		fmt.Fprintln(p.w, "  "+p.dimmed(line))
	}
}

// dimmed dims text but keeps its commands bright.
func (p *Printer) dimmed(text string) string {
	if !p.color {
		return p.Text(text)
	}
	parts := strings.Split(text, "`")
	if len(parts)%2 == 0 {
		return p.paint(dim, text)
	}
	var b strings.Builder
	for i, part := range parts {
		if i%2 == 1 {
			b.WriteString(p.paint(cyan, part))
		} else {
			b.WriteString(p.paint(dim, part))
		}
	}
	return b.String()
}

// Heading prints a bold title.
func (p *Printer) Heading(title string) { fmt.Fprintln(p.w, p.paint(bold, title)) }

// Error is a failure to show with what to do about it.
type Error struct {
	Message string
	Hints   []string
	Err     error // what caused it, if anything
}

// Fail returns an Error saying message, with hints for what to do.
func Fail(message string, hints ...string) *Error { return &Error{Message: message, Hints: hints} }

func (e *Error) Error() string {
	text := strings.ReplaceAll(e.Message, "`", "")
	for _, hint := range e.Hints {
		if hint != "" {
			text += "; " + strings.ReplaceAll(hint, "`", "")
		}
	}
	return text
}

func (e *Error) Unwrap() error { return e.Err }

// Is lets errors.Is match an Error by its message, so a sentinel Error
// still matches once a command returned it.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Message == e.Message
}

// Failed prints err: an Error with its hints, any other as a sentence.
func (p *Printer) Failed(err error) {
	var e *Error
	if errors.As(err, &e) {
		p.mark("✗", red, "%s", []any{p.paint(bold, sentence(e.Message))})
		if len(e.Hints) > 0 {
			fmt.Fprintln(p.w)
			p.Hint(e.Hints...)
		}
		return
	}
	p.mark("✗", red, "%s", []any{sentence(err.Error())})
}

// sentence starts text with a capital letter and ends it with a stop.
func sentence(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return text
	}
	first, size := utf8.DecodeRuneInString(text)
	if unicode.IsLower(first) && !strings.HasPrefix(text, "jara ") {
		text = string(unicode.ToUpper(first)) + text[size:]
	}
	if last, _ := utf8.DecodeLastRuneInString(text); !strings.ContainsRune(".!?:)`", last) {
		text += "."
	}
	return text
}
