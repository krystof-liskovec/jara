package jara

import (
	"html"
	"os"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/textutil"
)

// /share [PATH] saves the conversation as one self-contained HTML page:
// prompts and replies with their times, Markdown rendered, code
// highlighted, tool calls folded behind <details>. It has no scripts or
// outside assets, follows the reader's light or dark theme, and forbids
// scripts in its content security policy, so it can be opened in any
// browser or sent as a file. Jara serves no web pages, so there is no link
// to share; the file is the thing to send.

type chatShareInfo struct {
	workspace, thread, host string
	saved                   time.Time
}

func (u *chatUI) runChatShareCommand(args string) {
	transcript, ok := u.out.(interface{ ChatShareHTML(chatShareInfo) string })
	if !ok {
		u.print("Sharing is available in the interactive Jara interface.\n")
		return
	}
	page := transcript.ChatShareHTML(chatShareInfo{workspace: u.welcomeWorkspace(), thread: u.thread, host: u.machine, saved: time.Now()})
	if page == "" {
		u.printRole("system", "There is nothing to share yet.\n")
		return
	}
	path := u.chatExportPath(args, ".html")
	if err := os.WriteFile(path, []byte(page), 0o644); err != nil {
		u.printRole("system", "Could not save the conversation: "+err.Error()+"\n")
		return
	}
	u.printRole("system", "Saved the conversation as a web page: "+path+"\nOpen it in a browser, or send the file; it needs nothing else.\n")
}

// ChatShareHTML renders the transcript as a page, or "" when it holds no
// messages. Progress and system notes are left out, as in /export.
func (o *chatTerminalOutput) ChatShareHTML(info chatShareInfo) string {
	var body strings.Builder
	for _, entry := range o.entries {
		body.WriteString(chatShareEntry(entry))
	}
	if body.Len() == 0 {
		return ""
	}
	title := "Jara conversation"
	if info.workspace != "" {
		title += " · " + info.workspace
	}
	var meta []string
	if info.workspace != "" {
		meta = append(meta, "Workspace "+html.EscapeString(info.workspace))
	}
	if info.host != "" {
		meta = append(meta, "on "+html.EscapeString(info.host))
	}
	if info.thread != "" {
		meta = append(meta, "conversation <code>"+html.EscapeString(info.thread)+"</code>")
	}
	meta = append(meta, "saved "+chatShareTime(info.saved))
	var page strings.Builder
	page.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	page.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	page.WriteString("<meta name=\"color-scheme\" content=\"light dark\">\n")
	page.WriteString("<meta http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'; style-src 'unsafe-inline'\">\n")
	page.WriteString("<meta name=\"generator\" content=\"Jara\">\n")
	page.WriteString("<title>" + html.EscapeString(title) + "</title>\n<style>" + chatShareCSS + "</style>\n</head>\n<body>\n")
	page.WriteString("<header>\n<h1>Jara conversation</h1>\n<p class=\"meta\">" + strings.Join(meta, " · ") + "</p>\n</header>\n<main>\n")
	if o.trimmed {
		page.WriteString("<p class=\"note\">Earlier messages were trimmed from this session's transcript.</p>\n")
	}
	page.WriteString(body.String())
	page.WriteString("</main>\n</body>\n</html>\n")
	return page.String()
}

// chatShareEntry renders one transcript entry, or "" for one left out.
func chatShareEntry(entry *chatTerminalEntry) string {
	text := strings.TrimSpace(entry.text.String())
	stamp := ""
	if !entry.at.IsZero() {
		stamp = " " + chatShareTime(entry.at)
	}
	if call := entry.tool; call != nil {
		if text == "" && call.title == "" {
			return ""
		}
		status := ""
		if call.status != "" {
			status = " <span class=\"status\">" + html.EscapeString(call.status) + "</span>"
		}
		return "<details class=\"tool\"><summary><span class=\"title\">" + html.EscapeString(call.title) + "</span>" +
			status + stamp + "</summary>\n" + chatShareBlocks(text, chatInlineRole(entry.role)) + "</details>\n"
	}
	if text == "" {
		return ""
	}
	who, class, body := "", entry.role, ""
	switch entry.role {
	case "user":
		who, body = "You", "<div class=\"prompt\">"+html.EscapeString(text)+"</div>\n"
	case "assistant":
		who, body = textutil.FirstNonEmpty(entry.agent, "Assistant"), chatShareBlocks(text, true)
	case "tool":
		return "<details class=\"tool\"><summary><span class=\"title\">Output</span>" + stamp + "</summary>\n" +
			chatShareBlocks(text, false) + "</details>\n"
	case "subagent":
		who, body = "Subagent", chatShareBlocks(text, true)
	case "btw":
		who, body = "By the way", chatShareBlocks(text, true)
	default:
		return ""
	}
	return "<article class=\"msg " + class + "\">\n<div class=\"who\">" + html.EscapeString(who) + stamp + "</div>\n" +
		"<div class=\"body\">\n" + body + "</div>\n</article>\n"
}

func chatShareTime(at time.Time) string {
	return "<time datetime=\"" + at.Format(time.RFC3339) + "\">" + at.Format("2006-01-02 15:04") + "</time>"
}

const chatShareCSS = `
:root{--bg:#ffffff;--fg:#1f2328;--muted:#656d76;--line:#d0d7de;--card:#f6f8fa;--user:#ddf4ff;--accent:#0969da;--code:#f6f8fa;--add:#dafbe1;--del:#ffebe9;--hunk:#ddf4ff}
@media (prefers-color-scheme: dark){:root{--bg:#0d1117;--fg:#e6edf3;--muted:#8d96a0;--line:#30363d;--card:#161b22;--user:#0c2d4a;--accent:#4493f8;--code:#161b22;--add:#12361f;--del:#3c1618;--hunk:#0c2d4a}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.55 system-ui,-apple-system,"Segoe UI",sans-serif}
header,main{max-width:860px;margin:0 auto;padding:0 20px}
header{padding-top:28px;border-bottom:1px solid var(--line);margin-bottom:20px}
h1{font-size:22px;margin:0 0 4px}
.meta,.note,time,.who{color:var(--muted);font-size:13px}
.msg{margin:0 0 18px}
.who{font-weight:600;margin-bottom:4px}
.who time{font-weight:400;margin-left:6px}
.msg.user .body{background:var(--user);border-radius:10px;padding:10px 14px}
.prompt{white-space:pre-wrap;overflow-wrap:anywhere}
.msg.subagent .body,.msg.btw .body{border-left:3px solid var(--line);padding-left:12px}
.body p{margin:0 0 10px;overflow-wrap:anywhere}
.body h3,.body h4,.body h5,.body h6{margin:14px 0 6px}
blockquote{margin:0 0 10px;padding-left:12px;border-left:3px solid var(--line);color:var(--muted)}
a{color:var(--accent)}
code{font:13px/1.45 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
:not(pre)>code{background:var(--code);border:1px solid var(--line);border-radius:4px;padding:0 4px}
pre{margin:0;overflow-x:auto;font:13px/1.45 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
.code{background:var(--code);border:1px solid var(--line);border-radius:8px;margin:0 0 10px;overflow:hidden}
.code pre{padding:10px 12px}
.lang{font-size:12px;color:var(--muted);padding:4px 12px;border-bottom:1px solid var(--line)}
.code span[style]{color:var(--l,inherit)}
@media (prefers-color-scheme: dark){.code span[style]{color:var(--d,inherit)}}
.d-add{background:var(--add);display:inline-block;min-width:100%}
.d-delete{background:var(--del);display:inline-block;min-width:100%}
.d-hunk{background:var(--hunk);display:inline-block;min-width:100%}
.d-meta{color:var(--muted)}
pre.out{background:var(--code);padding:10px 12px;border-radius:8px;margin:0 0 10px;white-space:pre-wrap;overflow-wrap:anywhere}
details.tool{margin:0 0 12px;border:1px solid var(--line);border-radius:8px;background:var(--card)}
details.tool summary{cursor:pointer;padding:6px 12px;font:13px/1.45 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
details.tool summary time{margin-left:8px}
details.tool[open] summary{border-bottom:1px solid var(--line)}
details.tool>:not(summary){margin:10px 12px}
.status{color:#cf222e;margin-left:6px}
table{border-collapse:collapse;margin:0 0 10px;display:block;overflow-x:auto}
th,td{border:1px solid var(--line);padding:4px 10px;text-align:left}
th{background:var(--card)}
hr{border:0;border-top:1px solid var(--line);margin:14px 0}
ul,ol{margin:0 0 10px;padding-left:24px}
`
