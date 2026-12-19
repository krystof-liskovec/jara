package jara

import (
	"fmt"
	"path"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/rivo/uniseg"
	"krystof.liskovec/jara/internal/textutil"
)

// Code in diffs and fenced blocks is highlighted line by line. Spans keep the
// token type, not a color, so cached lines repaint correctly in light and
// dark themes; colors come from Chroma's GitHub styles at paint time.

type chatSyntaxSpan struct {
	text  string
	token chroma.TokenType
	style chatInlineStyle // inline markdown in prose rows
}

// chatSyntaxCacheLimit bounds each of the line cache's two generations;
// one is above the changes pane maximum of 30 files × 400 lines.
const chatSyntaxCacheLimit = 32768

type chatSyntaxKey struct{ language, code string }

// chatSyntaxCache keeps tokenized lines in two generations: when the current
// one fills up it becomes the previous one, and lines still in use move back
// on their next lookup, so a full cache does not drop everything at once.
var chatSyntaxCache = struct {
	sync.Mutex
	lexers         map[string]chroma.Lexer
	lines, earlier map[chatSyntaxKey][]chatSyntaxSpan
}{lexers: map[string]chroma.Lexer{}, lines: map[chatSyntaxKey][]chatSyntaxSpan{}}

// chatSyntaxCached looks a line up, moving it into the current generation.
func chatSyntaxCached(key chatSyntaxKey) ([]chatSyntaxSpan, bool) {
	chatSyntaxCache.Lock()
	defer chatSyntaxCache.Unlock()
	if spans, ok := chatSyntaxCache.lines[key]; ok {
		return spans, true
	}
	spans, ok := chatSyntaxCache.earlier[key]
	if ok {
		chatSyntaxStore(key, spans)
	}
	return spans, ok
}

// chatSyntaxStore adds a line; the caller holds the lock.
func chatSyntaxStore(key chatSyntaxKey, spans []chatSyntaxSpan) {
	if len(chatSyntaxCache.lines) >= chatSyntaxCacheLimit {
		chatSyntaxCache.earlier, chatSyntaxCache.lines = chatSyntaxCache.lines, map[chatSyntaxKey][]chatSyntaxSpan{}
	}
	chatSyntaxCache.lines[key] = spans
}

// chatSyntaxLexer finds a lexer for a fence language ("go") or a file name
// ("internal/app.go"), or nil for plain text.
func chatSyntaxLexer(name string) chroma.Lexer {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || name == "text" || name == "plain" || name == "diff" {
		return nil
	}
	chatSyntaxCache.Lock()
	defer chatSyntaxCache.Unlock()
	if lexer, ok := chatSyntaxCache.lexers[name]; ok {
		return lexer
	}
	lexer := lexers.Get(name)
	if lexer == nil {
		lexer = lexers.Match(path.Base(name))
	}
	if lexer != nil {
		lexer = chroma.Coalesce(lexer)
	}
	chatSyntaxCache.lexers[name] = lexer
	return lexer
}

// chatSyntaxSpans tokenizes one line of code; nil means no highlighting.
func chatSyntaxSpans(language, code string) []chatSyntaxSpan {
	lexer := chatSyntaxLexer(language)
	if lexer == nil || strings.TrimSpace(code) == "" {
		return nil
	}
	key := chatSyntaxKey{language, code}
	if cached, ok := chatSyntaxCached(key); ok {
		return cached
	}
	var spans []chatSyntaxSpan
	if iterator, err := lexer.Tokenise(nil, code); err == nil {
		for _, token := range iterator.Tokens() {
			text := strings.TrimRight(token.Value, "\n")
			if text != "" {
				spans = append(spans, chatSyntaxSpan{text: text, token: token.Type})
			}
		}
	}
	chatSyntaxCache.Lock()
	chatSyntaxStore(key, spans)
	chatSyntaxCache.Unlock()
	return spans
}

// chatDiffSyntax splits a unified-diff line into its kind and the highlighted
// code after the +, -, or space marker.
func chatDiffSyntax(file, raw string) (kind string, spans []chatSyntaxSpan) {
	switch {
	case strings.HasPrefix(raw, "@@"):
		return "hunk", nil
	case strings.HasPrefix(raw, "+++ "), strings.HasPrefix(raw, "--- "), strings.HasPrefix(raw, "diff --git"), strings.HasPrefix(raw, "index "):
		return "meta", nil
	case strings.HasPrefix(raw, "+"):
		kind = "add"
	case strings.HasPrefix(raw, "-"):
		kind = "delete"
	case strings.HasPrefix(raw, " "), raw == "":
		kind = "context"
	default:
		return "meta", nil
	}
	if raw == "" {
		return kind, nil
	}
	return kind, chatSyntaxSpans(file, raw[1:])
}

// wrapChatSyntaxSpans splits spans into rows of at most width cells.
func wrapChatSyntaxSpans(spans []chatSyntaxSpan, width int) [][]chatSyntaxSpan {
	return wrapChatSyntaxSpanRows(spans, width, width)
}

// wrapChatSyntaxSpanRows wraps spans into a first row of firstWidth cells and
// later rows of nextWidth cells.
func wrapChatSyntaxSpanRows(spans []chatSyntaxSpan, firstWidth, nextWidth int) [][]chatSyntaxSpan {
	width := max(1, firstWidth)
	rows := [][]chatSyntaxSpan{nil}
	used := 0
	for _, span := range spans {
		var current strings.Builder
		flush := func() {
			if current.Len() > 0 {
				rows[len(rows)-1] = append(rows[len(rows)-1], chatSyntaxSpan{text: current.String(), token: span.token, style: span.style})
				current.Reset()
			}
		}
		graphemes := uniseg.NewGraphemes(span.text)
		for graphemes.Next() {
			cell := max(0, graphemes.Width())
			if used+cell > width && used > 0 {
				flush()
				rows = append(rows, nil)
				used, width = 0, max(1, nextWidth)
			}
			current.WriteString(graphemes.Str())
			used += cell
		}
		flush()
	}
	return rows
}

func chatSyntaxText(spans []chatSyntaxSpan) string {
	var b strings.Builder
	for _, span := range spans {
		b.WriteString(span.text)
	}
	return b.String()
}

type chatSyntaxStyleKey struct {
	token chroma.TokenType
	light bool
}

type chatSyntaxStyle struct {
	color string
	bold  bool
}

var chatSyntaxStyles = struct {
	sync.RWMutex
	colors map[chatSyntaxStyleKey]chatSyntaxStyle
}{colors: map[chatSyntaxStyleKey]chatSyntaxStyle{}}

// chatSyntaxColor returns "r;g;b" for a token, or "" to keep the line color.
func chatSyntaxColor(token chroma.TokenType, light bool) (color string, bold bool) {
	key := chatSyntaxStyleKey{token, light}
	chatSyntaxStyles.RLock()
	cached, ok := chatSyntaxStyles.colors[key]
	chatSyntaxStyles.RUnlock()
	if ok {
		return cached.color, cached.bold
	}
	name := "github-dark"
	if light {
		name = "github"
	}
	entry := styles.Get(name).Get(token)
	text := styles.Get(name).Get(chroma.Text)
	if entry.Colour.IsSet() && entry.Colour != text.Colour {
		color = fmt.Sprintf("%d;%d;%d", entry.Colour.Red(), entry.Colour.Green(), entry.Colour.Blue())
	}
	bold = entry.Bold == chroma.Yes
	chatSyntaxStyles.Lock()
	chatSyntaxStyles.colors[key] = chatSyntaxStyle{color, bold}
	chatSyntaxStyles.Unlock()
	return color, bold
}

// paintChatSyntax writes prefix in prefixFG, then the spans in their syntax
// colors (defaultFG where a token has none), clipped and padded to width.
func paintChatSyntax(prefix string, spans []chatSyntaxSpan, width int, bg, prefixFG, defaultFG, style string, light bool) string {
	var b strings.Builder
	b.WriteString(menuBG(bg) + menuFG(prefixFG) + style)
	used := 0
	write := func(text string) bool {
		graphemes := uniseg.NewGraphemes(text)
		for graphemes.Next() {
			if used+graphemes.Width() > width {
				return false
			}
			b.WriteString(graphemes.Str())
			used += graphemes.Width()
		}
		return true
	}
	if write(prefix) {
		for _, span := range spans {
			color, bold := chatSyntaxColor(span.token, light)
			b.WriteString(menuFG(textutil.FirstNonEmpty(color, defaultFG)))
			if bold {
				b.WriteString("\x1b[1m")
			}
			full := write(span.text)
			if bold {
				b.WriteString("\x1b[22m" + style)
			}
			if !full {
				break
			}
		}
	}
	b.WriteString(strings.Repeat(" ", max(0, width-used)) + "\x1b[0m")
	return b.String()
}
