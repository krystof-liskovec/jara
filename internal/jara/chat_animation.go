package jara

import (
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rivo/uniseg"
	"krystof.liskovec/jara/internal/textutil"
)

// Animation timing. Frames are derived from wall-clock time so every redraw
// path agrees on the current frame without shared counters.
const (
	chatShimmerStep  = 45 * time.Millisecond
	chatShimmerBand  = 6
	chatTwinklePace  = 700 * time.Millisecond
	chatRevealPerRow = 12 * time.Millisecond
	chatFlashLength  = 1500 * time.Millisecond
)

// chatMotionEnabled honors JARA_REDUCED_MOTION and colorless terminals.
func chatMotionEnabled() bool {
	if os.Getenv("JARA_REDUCED_MOTION") == "1" || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	return true
}

type chatRGB struct{ r, g, b float64 }

func parseChatRGB(value string) chatRGB {
	parts := strings.Split(value, ";")
	if len(parts) != 3 {
		return chatRGB{}
	}
	channel := func(s string) float64 { v, _ := strconv.Atoi(s); return float64(min(255, max(0, v))) }
	return chatRGB{channel(parts[0]), channel(parts[1]), channel(parts[2])}
}

func (c chatRGB) String() string {
	return strconv.Itoa(int(math.Round(c.r))) + ";" + strconv.Itoa(int(math.Round(c.g))) + ";" + strconv.Itoa(int(math.Round(c.b)))
}

// blendChatColor mixes two "r;g;b" colors; amount 0 is a, 1 is b.
func blendChatColor(a, b string, amount float64) string {
	return parseChatRGB(a).blend(parseChatRGB(b), amount).String()
}

func (c chatRGB) blend(to chatRGB, amount float64) chatRGB {
	amount = min(1, max(0, amount))
	return chatRGB{c.r + (to.r-c.r)*amount, c.g + (to.g-c.g)*amount, c.b + (to.b-c.b)*amount}
}

func chatColorIsLight(color string) bool {
	c := parseChatRGB(color)
	return 0.2126*c.r+0.7152*c.g+0.0722*c.b > 140
}

// chatDiffColors derives addition and deletion tints from the theme so diffs
// stay legible on light and dark terminals.
func chatDiffColors(palette menuPalette) (addBG, delBG, delFG string) {
	red := "232;92;92"
	if chatColorIsLight(palette.canvas) {
		red = "190;40;40"
	}
	return blendChatColor(palette.canvas, palette.green, 0.2), blendChatColor(palette.canvas, red, 0.22), red
}

func chatTwinkleMark(now time.Time) string {
	marks := []string{"✦", "✧", "✦", "✶", "✷", "✶"}
	return marks[int(now.UnixMilli()/chatTwinklePace.Milliseconds())%len(marks)]
}

// paintChatShimmer colors text with a highlight band sweeping left to right,
// leaving the cell layout unchanged.
func paintChatShimmer(text string, tick int, base, glow, bg, bold string) string {
	cells := uniseg.StringWidth(text)
	cycle := cells + 2*chatShimmerBand
	center := float64(tick%max(1, cycle) - chatShimmerBand)
	var b strings.Builder
	b.WriteString(menuBG(bg) + bold)
	position, current := 0, ""
	from, to := parseChatRGB(base), parseChatRGB(glow)
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		distance := math.Abs(float64(position) - center)
		intensity := max(0, 1-distance/chatShimmerBand)
		// Cells outside the band share the base color: set a color only
		// when it changes, which keeps busy frames small over slow links.
		if color := from.blend(to, intensity*intensity).String(); color != current {
			b.WriteString(menuFG(color))
			current = color
		}
		b.WriteString(g.Str())
		position += g.Width()
	}
	return b.String()
}

// The activity row shows a spinner, the label with a trailing ellipsis
// under a sweeping shimmer, and muted details in parentheses, e.g.
// "⠹ Thinking… (12s · ctrl+c to interrupt)". The spinner is one braille
// cell, the same as the launcher's wait screen, so the row never shifts.
//
// The frames match internal/tui's spinner; once the shared theme package
// exports one, use it here.
var chatSpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func chatSpinnerGlyph(frame int) string {
	return chatSpinnerFrames[max(0, frame)%len(chatSpinnerFrames)]
}

func chatActivityViewLine(model chatViewModel) chatViewLine {
	label, detail, _ := strings.Cut(strings.TrimSpace(textutil.SanitizeText(model.Activity)), " · ") // "Thinking · ~N tokens"
	kind := "activity-progress"
	switch label {
	case "Running command", "Applying changes", "Compacting context":
		kind = "activity-working"
	case "Thinking", "Planning", "Waiting for approval", "Waiting for input", "Opening conversation", "Retrying", "Reconnecting", "Stopping":
		kind = "activity"
	}
	if verb := chatThinkingVerb(label, model.ActivitySeed); verb != "" {
		label = verb
	}
	var details []string
	for _, part := range []string{textutil.SanitizeText(model.ActivityElapsed), detail, model.ActivityHint} {
		if part = strings.TrimSpace(part); part != "" {
			details = append(details, part)
		}
	}
	text := chatSpinnerGlyph(model.ActivityFrame) + " " + strings.TrimSuffix(label, "…") + "…"
	if len(details) > 0 {
		text += " (" + strings.Join(details, " · ") + ")"
	}
	return chatViewLine{text: text, kind: kind}
}

// chatThinkingVerbs replace the generic "Thinking" label, one per turn, as
// Claude Code does.
var chatThinkingVerbs = []string{"Thinking", "Pondering", "Cogitating", "Mulling", "Considering", "Deliberating",
	"Reasoning", "Ruminating", "Musing", "Contemplating", "Noodling", "Percolating", "Brewing", "Synthesizing"}

func chatThinkingVerb(label string, seed int64) string {
	if label != "Thinking" || seed == 0 {
		return ""
	}
	return chatThinkingVerbs[uint64(seed)%uint64(len(chatThinkingVerbs))]
}

// paintChatActivity colors the spinner and label in the activity color with
// the shimmer over the label, and the parenthetical details muted.
func paintChatActivity(line chatViewLine, model chatViewModel, width int, palette menuPalette, color bool) string {
	plain := paintChatViewLine(line.text, line.kind, "", false, width, palette, color)
	if !color || os.Getenv("NO_COLOR") != "" {
		return plain
	}
	text := fitChatView(line.text, width)
	glyph, rest, found := strings.Cut(text, " ")
	if !found {
		return plain
	}
	label, details := rest, ""
	if split := strings.LastIndex(rest, " ("); split >= 0 {
		label, details = rest[:split], rest[split:]
	}
	base := palette.accent
	if line.kind == "activity-working" {
		base = palette.green
	}
	painted := menuFG(base) + "\x1b[1m" + label
	if model.Motion {
		painted = paintChatShimmer(label, model.Tick, base, blendChatColor(base, palette.text, 0.85), palette.canvas, "\x1b[1m")
	}
	padding := strings.Repeat(" ", max(0, width-uniseg.StringWidth(text)))
	return menuBG(palette.canvas) + menuFG(base) + "\x1b[1m" + glyph + " " + painted + "\x1b[22m" +
		menuFG(palette.muted) + details + padding + "\x1b[0m"
}
