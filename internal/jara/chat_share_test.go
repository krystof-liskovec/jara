package jara

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestShareWritesOneEscapedHTMLPage(t *testing.T) {
	out := &chatTerminalOutput{}
	at := time.Date(2026, 12, 19, 14, 5, 0, 0, time.UTC)
	out.WriteChatRoleAt("user", "Why does <script>alert(1)</script> run?\n", at)
	out.SetChatAgent("Claude Opus 5.5")
	out.WriteChatRoleAt("assistant", "## Cause\n\nIt is **not** escaped: see [docs](https://example.com/a?b=1&c=2) "+
		"and [bad](javascript:alert(1)).\n\n- one `<b>`\n- two\n\n| a | b |\n|---|---|\n| <i>x</i> | y |\n\n"+
		"```go\nfmt.Println(\"</pre><script>x</script>\")\n```\n", at)
	out.StartChatTool("call-1", "$ cat page.html", "\n$ cat page.html\n<img src=x onerror=alert(1)>\n", true, at)
	out.FinishChatTool("call-1", "exit 1")
	out.WriteChatRole("progress", "Thinking\n")

	page := out.ChatShareHTML(chatShareInfo{workspace: "jara<x>", thread: "t-1", saved: at})
	for _, want := range []string{
		"<!DOCTYPE html>", "<meta http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'; style-src 'unsafe-inline'\">",
		"prefers-color-scheme: dark", "<title>Jara conversation · jara&lt;x&gt;</title>",
		"<article class=\"msg user\">", "Why does &lt;script&gt;alert(1)&lt;/script&gt; run?",
		"<div class=\"who\">Claude Opus 5.5 <time datetime=\"2026-12-19T14:05:00Z\">2026-12-19 14:05</time></div>",
		"<h4>Cause</h4>", "<strong>not</strong>", "<a href=\"https://example.com/a?b=1&amp;c=2\">docs</a>",
		"<li>one <code>&lt;b&gt;</code></li>", "<td>&lt;i&gt;x&lt;/i&gt;</td>", "<div class=\"lang\">go</div>",
		"&lt;/pre&gt;&lt;script&gt;x&lt;/script&gt;", "<details class=\"tool\"><summary><span class=\"title\">$ cat page.html</span> <span class=\"status\">exit 1</span>",
		"&lt;img src=x onerror=alert(1)&gt;",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	for _, unwanted := range []string{"<script", "<img", "href=\"javascript", "Thinking", "<i>", "http://", "src=\"http"} {
		if strings.Contains(page, unwanted) {
			t.Errorf("page has %q", unwanted)
		}
	}
	if t.Failed() {
		t.Log(page)
	}
	if strings.Count(page, "<article") != 2 || strings.Count(page, "<details") != 1 {
		t.Fatalf("want two messages and one tool call:\n%s", page)
	}

	var printed, wire bytes.Buffer
	u := newChatCommandTestUI(&printed, &wire)
	u.cwd = t.TempDir()
	u.runChatShareCommand("")
	if !strings.Contains(printed.String(), "interactive") {
		t.Fatalf("plain output cannot share: %q", printed.String())
	}
	u.out = out
	u.runChatShareCommand("")
	paths, _ := filepath.Glob(filepath.Join(u.cwd, "jara-conversation-*.html"))
	if len(paths) != 1 {
		t.Fatalf("default path: %v", paths)
	}
	if data, err := os.ReadFile(paths[0]); err != nil || !strings.HasPrefix(string(data), "<!DOCTYPE html>") {
		t.Fatalf("saved page: %v %.40s", err, data)
	}
	if last := out.entries[len(out.entries)-1].text.String(); !strings.Contains(last, paths[0]) {
		t.Fatalf("the path is printed: %q", last)
	}

	empty := &chatTerminalOutput{}
	if empty.ChatShareHTML(chatShareInfo{}) != "" {
		t.Fatal("an empty transcript has nothing to share")
	}
}

func TestShareHighlightsDiffsAndKeepsToolOutputPreformatted(t *testing.T) {
	got := chatShareBlocks("Edited:\n```diff app.go\n@@ -1 +1 @@\n-old\n+new := 1\n```\n  indented *output*", false)
	for _, want := range []string{
		"<pre class=\"out\">Edited:</pre>", "<div class=\"lang\">diff app.go</div>", "<span class=\"d-hunk\">@@ -1 +1 @@</span>",
		"<span class=\"d-delete\">-", "<span class=\"d-add\">+", "<pre class=\"out\">  indented *output*</pre>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q in:\n%s", want, got)
		}
	}
	if !strings.Contains(chatShareBlocks("```go\nfunc main() {}\n```", true), "--l:rgb(") {
		t.Error("Go code is highlighted")
	}
}
