package jara

import (
	"bytes"
	"os"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/access"
)

func TestChatRemoteRedrawPace(t *testing.T) {
	now := time.Now()
	for _, test := range []struct {
		name                  string
		remote, urgent, dirty bool
		since                 time.Duration
		want                  bool
	}{
		{"local output", false, false, true, chatTerminalRefresh, true},
		{"remote output waits", true, false, true, chatRemoteRefresh - time.Millisecond, false},
		{"remote output", true, false, true, chatRemoteRefresh, true},
		{"remote input", true, true, true, chatTerminalRefresh, true},
		{"nothing changed", true, true, false, time.Second, false},
	} {
		term := &chatTerminal{remote: test.remote, urgent: test.urgent, dirty: test.dirty, lastDraw: now.Add(-test.since)}
		if got := term.drawDue(now); got != test.want {
			t.Errorf("%s: due %v", test.name, got)
		}
	}
}

func TestChatRemoteTerminalSettings(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	for value, want := range map[string]time.Duration{"": chatTerminalEscDelay, "1": chatTerminalRemoteEscDelay} {
		t.Setenv(access.RemoteTerminalEnv, value)
		var out, wire bytes.Buffer
		u := newChatCommandTestUI(&out, &wire)
		term := newChatTerminal(u, os.Stdout)
		if term.remote != (value != "") {
			t.Errorf("%q: remote %v", value, term.remote)
		}
		term.parser.feed([]byte("\x1b"))
		at := term.parser.lastEscape
		if term.parser.flushEscape(at.Add(want-time.Millisecond)) != nil || term.parser.flushEscape(at.Add(want)) == nil {
			t.Errorf("%q: Escape did not wait %v", value, want)
		}
	}
}
