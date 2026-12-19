package machine

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"krystof.liskovec/jara/internal/termout"
)

// noticesPath holds what the user is told the next time they open a window
// here: what the link learned while nobody was looking.
func noticesPath(dir string) string { return filepath.Join(dir, "notices.txt") }

// leaveNotice keeps message for the next window opened on this machine.
func leaveNotice(dir, message string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(noticesPath(dir), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, strings.ReplaceAll(message, "\n", " "))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// tellNotices writes the notices left here to out, once.
func tellNotices(dir string, out io.Writer) {
	taken := noticesPath(dir) + ".taken"
	if os.Rename(noticesPath(dir), taken) != nil {
		return
	}
	defer os.Remove(taken)
	data, err := os.ReadFile(taken)
	if err != nil {
		return
	}
	p := termout.New(out)
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			p.Warn("%s", line)
		}
	}
}
