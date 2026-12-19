package jara

import (
	"os"
	"strings"

	"github.com/rivo/uniseg"
)

func paintChatViewLine(text, kind, role string, selected bool, width int, palette menuPalette, color bool) string {
	return paintChatFittedLine(fitChatView(text, width), kind, role, selected, width, palette, color)
}

// paintChatFittedLine paints text that fitChatView already cut to width.
func paintChatFittedLine(text, kind, role string, selected bool, width int, palette menuPalette, color bool) string {
	padding := strings.Repeat(" ", max(0, width-uniseg.StringWidth(text)))
	plain := text + padding
	if !color || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return plain
	}
	bg, fg, bold := chatViewLineStyle(kind, role, selected, palette)
	return menuBG(bg) + menuFG(fg) + bold + plain + "\x1b[0m"
}

// fillChatCanvas paints every row blank; rows the layout leaves empty keep
// it. All rows share one painted string.
func fillChatCanvas(lines []string, width int, palette menuPalette, color bool) {
	blank := paintChatViewLine(strings.Repeat(" ", width), "canvas", "", false, width, palette, color)
	for i := range lines {
		lines[i] = blank
	}
}

// chatViewLineStyle returns a row's background and text colors, and the
// bold sequence when the row is bold.
func chatViewLineStyle(kind, role string, selected bool, palette menuPalette) (bg, fg, bold string) {
	bg, fg = palette.canvas, palette.text
	switch kind {
	case "message-gap":
		bg = palette.canvas
	case "scroll", "empty":
		fg = palette.muted
	case "welcome-space":
		bg = palette.canvas
	case "welcome-mark", "welcome-hint":
		fg = palette.accent
		bold = "\x1b[1m"
	case "welcome-title":
		fg = palette.text
		bold = "\x1b[1m"
	case "welcome-copy":
		fg = palette.muted
	case "welcome-note":
		fg, bold = palette.muted, "\x1b[3m"
	case "activity", "approval":
		fg, bold = palette.accent, "\x1b[1m"
	case "activity-working":
		fg, bold = palette.green, "\x1b[1m"
	case "activity-progress":
		fg = menuSelectionText(palette.canvas)
	case "controls", "stale", "header", "event":
		fg = palette.muted
	case "event-move":
		fg, bold = palette.accent, "\x1b[1m"
	case "new-below":
		bg, fg, bold = palette.surface, palette.accent, "\x1b[1m"
	case "role-user":
		bg, fg, bold = palette.canvas, palette.green, "\x1b[1m"
	case "role-assistant", "heading", "bullet":
		bg, fg = palette.canvas, palette.accent
		if kind != "bullet" {
			bold = "\x1b[1m"
		}
	case "role-progress":
		bg, fg = palette.canvas, menuSelectionText(palette.canvas)
	case "role-subagent":
		bg, fg = palette.canvas, palette.accent
	case "role-tool", "role-system", "tool-call":
		bg, fg = palette.canvas, palette.muted
	case "body":
		switch role {
		case "user":
			bg = palette.canvas
		case "tool":
			bg, fg = palette.canvas, palette.muted
		case "progress":
			bg, fg, bold = palette.canvas, menuSelectionText(palette.canvas), "\x1b[3m"
		case "subagent", "btw":
			bg, fg = palette.canvas, palette.text
		}
	case "code":
		fg = palette.green
	case "code-add", "code-delete", "code-hunk", "code-meta":
		bg, fg = chatCodeLineColors(kind, palette)
	case "completion":
		bg = palette.surface // menus sit apart from the conversation
		if selected {
			bg, fg, bold = palette.selection, menuSelectionText(palette.selection), "\x1b[1m"
		}
	case "queued-prompt":
		fg = palette.text
	case "queued-prompt-edit":
		fg, bold = palette.green, "\x1b[1m"
	case "queued-prompt-header", "queued-prompt-more":
		fg = palette.muted
	case "composer", "composer-border":
		// The composer sits on the canvas; its accent border sets it apart.
		if kind == "composer-border" {
			fg, bold = palette.accent, "\x1b[1m"
		}
	}
	return bg, fg, bold
}
