package jara

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportAsksForTheFormatOrTakesIt(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	u := term.u
	u.cwd = t.TempDir()
	term.transcript.append("user", "hello\n")
	term.transcript.append("assistant", "Hi there.\n")
	typeChatKeys(t, term, "/export\r")
	if got := pickerRows(term); !strings.HasPrefix(got, "Save the conversation|>Markdown|Web page") {
		t.Fatalf("bare /export asks: %s", got)
	}
	typeChatKeys(t, term, "\x1b[B\r") // the web page
	pages, _ := filepath.Glob(filepath.Join(u.cwd, "jara-conversation-*.html"))
	if len(pages) != 1 {
		t.Fatalf("the web page: %v", pages)
	}
	for _, c := range []struct{ args, file string }{
		{"md notes.md", "notes.md"}, {"page.html", "page.html"}, {"plain.txt", "plain.txt"},
	} {
		u.runChatSaveCommand(c.args)
		data, err := os.ReadFile(filepath.Join(u.cwd, c.file))
		html := strings.HasPrefix(string(data), "<!DOCTYPE html>")
		if err != nil || html != strings.HasSuffix(c.file, ".html") {
			t.Errorf("/export %s: html %v, %v", c.args, html, err)
		}
	}
}

func TestClearIsNew(t *testing.T) {
	term, wire := newTestChatTerminal(t)
	typeChatKeys(t, term, "/clear\r")
	if !strings.Contains(wire.String(), `"thread/start"`) {
		t.Fatalf("/clear starts a new conversation: %s", wire.String())
	}
}
