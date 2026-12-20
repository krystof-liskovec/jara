package jara

import (
	"strconv"
	"strings"

	"github.com/rivo/uniseg"
)

// /status, /context, /usage and /mcp open one panel over the conversation,
// in the look of the help panel, with a tab for each: Status and Context
// follow the session as it changes, Usage and MCP fill in when their
// answers arrive. Tab or ←/→ switch tabs, ↑/↓ scroll, Escape closes.
// Outside the terminal the commands print their reports as before.

var chatInfoTabs = []struct{ key, name string }{
	{"status", "Status"}, {"context", "Context"}, {"usage", "Usage"}, {"mcp", "MCP"},
}

// chatInfoState is the open panel.
type chatInfoState struct {
	tab    int
	scroll int // rows scrolled down
}

// chatInfoView is what the panel shows.
type chatInfoView struct {
	Tab    int
	Text   string
	Scroll int
}

// chatInfoTab returns the tab a command opens, or -1.
func chatInfoTab(command string) int {
	for index, tab := range chatInfoTabs {
		if command == "/"+tab.key {
			return index
		}
	}
	return -1
}

// openInfo opens the panel on tab and asks for the reports that take a
// round trip: the latency, the usage limits and the MCP servers.
func (t *chatTerminal) openInfo(tab int) {
	u := t.u
	t.help, t.info = nil, &chatInfoState{tab: tab}
	t.closeResumePanel()
	t.picker.close()
	u.infoPanel, u.infoReports = true, map[string]string{}
	t.dirty = true
	if err := u.showStatus(""); err != nil {
		u.infoReports["status"] = "Could not measure the latency: " + err.Error()
	}
	if err := u.runChatUsageCommand(); err != nil {
		u.infoReports["usage"] = "Usage limits are not available: " + err.Error()
	}
	if err := u.runChatMCPCommand(""); err != nil {
		u.infoReports["mcp"] += "Could not ask the agent about its MCP servers: " + err.Error()
	}
}

func (t *chatTerminal) closeInfo() {
	t.info, t.u.infoPanel, t.u.lastLatency = nil, false, nil
	t.dirty = true
}

// infoView is the open panel, or nil.
func (t *chatTerminal) infoView() *chatInfoView {
	if t.info == nil {
		return nil
	}
	u := t.u
	var text string
	switch chatInfoTabs[t.info.tab].key {
	case "status":
		text = strings.TrimPrefix(u.status(), "Status\n") + u.infoReports["status"]
	case "context":
		text = u.contextReport()
	case "usage":
		text = u.infoReports["usage"]
	case "mcp":
		text = u.infoReports["mcp"]
	}
	return &chatInfoView{Tab: t.info.tab, Text: text, Scroll: t.info.scroll}
}

// noteInfoReport keeps a report for the open panel and reports whether it
// did; a closed panel leaves the report to be printed.
func (u *chatUI) noteInfoReport(key, text string) bool {
	if !u.infoPanel {
		return false
	}
	if u.infoReports == nil {
		u.infoReports = map[string]string{}
	}
	u.infoReports[key] += text
	return true
}

// handleInfoKey drives the open panel, which takes every key.
func (t *chatTerminal) handleInfoKey(event chatTerminalKeyEvent) bool {
	info := t.info
	if info == nil || event.tap != nil || event.interrupt || event.leave {
		return false
	}
	t.dirty = true
	switch {
	case event.help:
		t.closeInfo()
		return false // F1 goes on to open the help
	case event.scrollRows != 0:
		info.scroll = max(0, info.scroll-event.scrollRows)
	case event.scroll != 0:
		info.scroll = max(0, info.scroll-10*event.scroll)
	case event.input != nil:
		switch event.input.Key {
		case chatEditorEscape:
			t.closeInfo()
		case chatEditorTab, chatEditorRight:
			info.tab, info.scroll = (info.tab+1)%len(chatInfoTabs), 0
		case chatEditorLeft:
			info.tab, info.scroll = (info.tab+len(chatInfoTabs)-1)%len(chatInfoTabs), 0
		case chatEditorUp:
			info.scroll = max(0, info.scroll-1)
		case chatEditorDown:
			info.scroll++
		case chatEditorHome:
			info.scroll = 0
		case chatEditorText:
			if n, err := strconv.Atoi(event.input.Text); err == nil && n >= 1 && n <= len(chatInfoTabs) {
				info.tab, info.scroll = n-1, 0
			}
		}
	}
	return true
}

// tapInfo switches tabs on a tab's name and closes the panel on ✕ or
// outside it.
func (t *chatTerminal) tapInfo(action string) {
	t.dirty = true
	switch {
	case action == "info-none":
	case strings.HasPrefix(action, "info-tab:"):
		tab, _ := strconv.Atoi(strings.TrimPrefix(action, "info-tab:"))
		t.info.tab, t.info.scroll = tab, 0
	default:
		t.closeInfo()
	}
}

// chatInfoLines wraps the report to inner cells, without the Markdown
// marks the transcript would have styled.
func chatInfoLines(text string, inner int) []string {
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		line = strings.ReplaceAll(strings.TrimPrefix(line, "### "), "`", "")
		indent := len(line) - len(strings.TrimLeft(line, " "))
		for index, part := range wrapChatWords(strings.TrimLeft(line, " "), max(8, inner-indent), max(8, inner-indent-2)) {
			lead := strings.Repeat(" ", indent)
			if index > 0 {
				lead += "  "
			}
			lines = append(lines, lead+part)
		}
		if line == "" {
			lines = append(lines, "")
		}
	}
	return lines
}

// paintChatInfoOverlay draws the panel over rows top to top+rows-1.
func paintChatInfoOverlay(frame *chatFrame, top, rows int, view chatInfoView, width int, palette menuPalette, color bool) {
	if rows < 4 || width < 20 {
		return
	}
	panel := min(width-2, 100)
	if width < chatNarrowColumns {
		panel = width
	}
	left := (width - panel) / 2
	inner := panel - 4
	topBorder, closeLabel := "╭─", " ✕ "
	type tabSpan struct {
		text string
		tab  int
	}
	var spans []tabSpan
	for index, tab := range chatInfoTabs {
		text := " " + tab.name + " "
		if index == view.Tab {
			text = "[" + tab.name + "]"
		}
		spans = append(spans, tabSpan{text, index})
		topBorder += text + "─"
	}
	topBorder = fitChatView(topBorder, panel-2-uniseg.StringWidth(closeLabel)-1)
	topBorder += strings.Repeat("─", max(0, panel-1-uniseg.StringWidth(topBorder+closeLabel)-1)) + closeLabel + "─╮"
	frame.Lines[top] = paintChatPanelRow(left, topBorder, "", "help-border", width, palette, color)
	bordered := strings.Repeat(" ", left) + topBorder
	for _, span := range spans {
		frame.addTarget(top, bordered, span.text, "info-tab:"+strconv.Itoa(span.tab))
	}
	frame.addTarget(top, bordered, closeLabel, "info-close")

	body := rows - 2
	lines := chatInfoLines(view.Text, inner)
	if len(lines) == 0 || len(lines) == 1 && lines[0] == "" {
		lines = []string{"Asking…"}
	}
	start := min(view.Scroll, max(0, len(lines)-body))
	for row := 0; row < body; row++ {
		text, kind := "", "help-entry"
		if start+row < len(lines) {
			text = lines[start+row]
		}
		if row == body-1 && start+body < len(lines) {
			text, kind = "↓ "+strconv.Itoa(len(lines)-start-body)+" more rows", "help-more"
		}
		text = fitChatView(text, inner)
		text += strings.Repeat(" ", max(0, inner-uniseg.StringWidth(text)))
		frame.Lines[top+1+row] = paintChatPanelRow(left, "│ ", text+" │", kind, width, palette, color)
		frame.Targets = append(frame.Targets, chatTapTarget{row: top + 1 + row, from: left, to: left + panel, action: "info-none"})
	}
	footer := "─ ←→ tabs · ↑↓ scroll · Esc close "
	if panel < 46 {
		footer = "─ Esc close "
	}
	footer = "╰" + fitChatView(footer, panel-2)
	footer += strings.Repeat("─", max(0, panel-1-uniseg.StringWidth(footer))) + "╯"
	frame.Lines[top+rows-1] = paintChatPanelRow(left, footer, "", "help-border", width, palette, color)
	frame.Targets = append(frame.Targets, chatTapTarget{row: top + rows - 1, from: left, to: left + panel, action: "info-none"})
}
