package jara

import (
	"html"
	"strconv"
	"strings"
)

// /share renders the transcript's Markdown as HTML with a small renderer
// that knows what the conversation view knows: headings, lists, quotes,
// tables, rules, fenced code (highlighted like the view), and inline
// **bold**, *italic*, `code` and [links](url). Everything the model or a
// tool wrote is escaped; links only keep http, https and mailto targets.

// chatShareBlocks renders text. With markdown false (tool output) only
// fenced code is recognized and the rest stays preformatted.
func chatShareBlocks(text string, markdown bool) string {
	r := chatShareRenderer{markdown: markdown}
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		r.line(line)
	}
	if r.inCode {
		r.flushCode()
	}
	r.flush()
	return r.b.String()
}

type chatShareRenderer struct {
	b        strings.Builder
	markdown bool

	inCode    bool
	codeInfo  string
	codeLines []string

	kind  string   // the open block: "p", "ul", "ol", "quote", "table" or "pre"
	lines []string // its lines or items
}

func (r *chatShareRenderer) line(line string) {
	trimmed := strings.TrimSpace(line)
	if r.inCode {
		if strings.HasPrefix(trimmed, "```") && strings.Trim(trimmed, "`") == "" {
			r.flushCode()
			return
		}
		r.codeLines = append(r.codeLines, line)
		return
	}
	if strings.HasPrefix(trimmed, "```") {
		r.flush()
		r.inCode, r.codeInfo = true, chatCodeFence(trimmed, "")
		return
	}
	if !r.markdown {
		r.open("pre")
		r.lines = append(r.lines, line)
		return
	}
	if trimmed == "" {
		r.flush()
		return
	}
	if level := chatShareHeadingLevel(trimmed); level > 0 {
		r.flush()
		tag := "h" + strconv.Itoa(min(level+2, 6))
		r.b.WriteString("<" + tag + ">" + chatShareInline(strings.TrimSpace(trimmed[level:])) + "</" + tag + ">\n")
		return
	}
	if trimmed == "---" || trimmed == "***" || trimmed == "___" {
		r.flush()
		r.b.WriteString("<hr>\n")
		return
	}
	if _, body, ok := chatMarkdownBullet(line); ok {
		kind := "ul"
		if first := strings.TrimLeft(line, " "); first[0] >= '0' && first[0] <= '9' {
			kind = "ol"
		}
		r.open(kind)
		r.lines = append(r.lines, body)
		return
	}
	switch {
	case strings.HasPrefix(trimmed, ">"):
		r.open("quote")
		r.lines = append(r.lines, strings.TrimSpace(strings.TrimPrefix(trimmed, ">")))
	case strings.HasPrefix(trimmed, "|"):
		r.open("table")
		r.lines = append(r.lines, trimmed)
	case (r.kind == "ul" || r.kind == "ol") && strings.HasPrefix(line, "  "):
		r.lines[len(r.lines)-1] += " " + trimmed // an item's continued line
	default:
		r.open("p")
		r.lines = append(r.lines, line)
	}
}

func chatShareHeadingLevel(trimmed string) int {
	if _, _, ok := chatMarkdownHeading(trimmed); !ok {
		return 0
	}
	return len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
}

// open starts a block of kind, ending a different one first.
func (r *chatShareRenderer) open(kind string) {
	if r.kind != kind {
		r.flush()
		r.kind = kind
	}
}

func (r *chatShareRenderer) flush() {
	lines, kind := r.lines, r.kind
	r.lines, r.kind = nil, ""
	if len(lines) == 0 {
		return
	}
	inline := func(lines []string, separator string) string {
		parts := make([]string, len(lines))
		for index, line := range lines {
			parts[index] = chatShareInline(line)
		}
		return strings.Join(parts, separator)
	}
	switch kind {
	case "pre":
		r.b.WriteString("<pre class=\"out\">" + html.EscapeString(strings.Join(lines, "\n")) + "</pre>\n")
	case "ul", "ol":
		r.b.WriteString("<" + kind + ">\n")
		for _, item := range lines {
			r.b.WriteString("<li>" + chatShareInline(item) + "</li>\n")
		}
		r.b.WriteString("</" + kind + ">\n")
	case "quote":
		r.b.WriteString("<blockquote>" + inline(lines, "<br>\n") + "</blockquote>\n")
	case "table":
		if !r.table(lines) {
			r.b.WriteString("<p>" + inline(lines, "<br>\n") + "</p>\n")
		}
	default:
		r.b.WriteString("<p>" + inline(lines, "<br>\n") + "</p>\n")
	}
}

// table writes a pipe table, or reports that lines are not one.
func (r *chatShareRenderer) table(lines []string) bool {
	cells := func(line string) []string {
		line = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "|"), "|")
		parts := strings.Split(line, "|")
		for index := range parts {
			parts[index] = strings.TrimSpace(parts[index])
		}
		return parts
	}
	if len(lines) < 2 || strings.Trim(lines[1], "|-: ") != "" {
		return false
	}
	r.b.WriteString("<table>\n<thead><tr>")
	for _, cell := range cells(lines[0]) {
		r.b.WriteString("<th>" + chatShareInline(cell) + "</th>")
	}
	r.b.WriteString("</tr></thead>\n<tbody>\n")
	for _, line := range lines[2:] {
		r.b.WriteString("<tr>")
		for _, cell := range cells(line) {
			r.b.WriteString("<td>" + chatShareInline(cell) + "</td>")
		}
		r.b.WriteString("</tr>\n")
	}
	r.b.WriteString("</tbody>\n</table>\n")
	return true
}

// flushCode writes the fenced block just closed, highlighted by its fence
// language; "diff PATH" blocks tint added and removed lines.
func (r *chatShareRenderer) flushCode() {
	info, lines := r.codeInfo, r.codeLines
	r.inCode, r.codeInfo, r.codeLines = false, "", nil
	language, file, _ := strings.Cut(info, " ")
	diff := strings.EqualFold(language, "diff")
	label := ""
	if language != "text" {
		label = "<div class=\"lang\">" + html.EscapeString(info) + "</div>"
	}
	r.b.WriteString("<div class=\"code\">" + label + "<pre><code>")
	for index, line := range lines {
		if index > 0 {
			r.b.WriteString("\n")
		}
		if !diff {
			r.b.WriteString(chatShareSpans(chatSyntaxSpans(language, line), line))
			continue
		}
		kind, spans := chatDiffSyntax(file, line)
		r.b.WriteString("<span class=\"d-" + kind + "\">")
		if spans != nil {
			r.b.WriteString(html.EscapeString(line[:1]) + chatShareSpans(spans, line[1:]))
		} else {
			r.b.WriteString(html.EscapeString(line))
		}
		r.b.WriteString("</span>")
	}
	r.b.WriteString("</code></pre></div>\n")
}

// chatShareSpans writes highlighted code, with its light and dark colors
// as CSS variables the page picks between; plain when spans is nil.
func chatShareSpans(spans []chatSyntaxSpan, plain string) string {
	if spans == nil {
		return html.EscapeString(plain)
	}
	var b strings.Builder
	for _, span := range spans {
		light, bold := chatSyntaxColor(span.token, true)
		dark, _ := chatSyntaxColor(span.token, false)
		if light == "" && dark == "" && !bold || strings.TrimSpace(span.text) == "" {
			b.WriteString(html.EscapeString(span.text))
			continue
		}
		var style []string
		if light != "" {
			style = append(style, "--l:rgb("+strings.ReplaceAll(light, ";", ",")+")")
		}
		if dark != "" {
			style = append(style, "--d:rgb("+strings.ReplaceAll(dark, ";", ",")+")")
		}
		if bold {
			style = append(style, "font-weight:600")
		}
		b.WriteString("<span style=\"" + strings.Join(style, ";") + "\">" + html.EscapeString(span.text) + "</span>")
	}
	return b.String()
}

// chatShareInline renders a line's inline Markdown.
func chatShareInline(text string) string {
	spans, styled := chatInlineSpans(text)
	if !styled {
		return html.EscapeString(text)
	}
	var b strings.Builder
	for index := 0; index < len(spans); index++ {
		span := spans[index]
		inner := chatShareStyled(span)
		if span.style&chatInlineLink == 0 {
			b.WriteString(inner)
			continue
		}
		target := span.text
		if next := index + 1; next < len(spans) && spans[next].style&chatInlineURL != 0 {
			target = strings.TrimSuffix(strings.TrimPrefix(spans[next].text, " ("), ")")
			if chatShareSafeURL(target) {
				index++ // the link carries its address
			}
		}
		if chatShareSafeURL(target) {
			inner = "<a href=\"" + html.EscapeString(target) + "\">" + inner + "</a>"
		}
		b.WriteString(inner)
	}
	return b.String()
}

func chatShareStyled(span chatSyntaxSpan) string {
	text := html.EscapeString(span.text)
	if span.style&chatInlineCode != 0 {
		text = "<code>" + text + "</code>"
	}
	if span.style&chatInlineItalic != 0 {
		text = "<em>" + text + "</em>"
	}
	if span.style&chatInlineBold != 0 {
		text = "<strong>" + text + "</strong>"
	}
	return text
}

// chatShareSafeURL allows links that cannot run code when clicked.
func chatShareSafeURL(target string) bool {
	lower := strings.ToLower(strings.TrimSpace(target))
	return !strings.ContainsAny(target, " \t\n") &&
		(strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "mailto:"))
}
