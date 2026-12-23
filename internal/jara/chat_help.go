package jara

import "strings"

// /help lists the chat commands by topic, as markdown the conversation view
// styles: a heading per topic and one bullet per command, so long lines wrap
// under their own text. The same table drives slash-command completion: an
// entry with args completes with a space after it.

type chatHelpEntry struct{ command, args, about string }

// chatLineModeCommands are for the line-by-line interface: the terminal
// has menus, keys or another command for them, so its help panel and
// command menu leave them out. Typed, they still work.
var chatLineModeCommands = map[string]bool{
	"/send": true, "/discard": true, // Ctrl+G and Shift+Enter write long messages
	"/approve": true, "/deny": true, "/answer": true, // the approval and question menus
	"/models": true, "/sessions": true, // /model and /resume
}

var chatHelpSections = []struct {
	title   string
	entries []chatHelpEntry
}{
	{"Conversations", []chatHelpEntry{
		{"/new", "", "Start a new conversation; its transcript replaces this one (/clear does the same)"},
		{"/sessions", "[query]", "Search the saved conversations in this folder"},
		{"/resume", "[N or ID]", "Search the saved conversations and open one, or open one by ID"},
		{"/rewind", "[N]", "Go back to before a prompt: the conversation, the files, or both, from a menu"},
		{"/export", "[md or html] [PATH]", "Save the conversation as Markdown, or as one web page to open or send; bare, it asks"},
		{"/copy", "[code [N]]", "Copy the last answer to the clipboard; /copy code picks one of its code blocks"},
		{"/find", "TEXT", "Search the conversation (Ctrl+F); Enter goes to older matches"},
		{"/compose", "", "Write a long message in your editor (Ctrl+G); line by line outside the terminal"},
		{"/send", "", "Send the composed message"},
		{"/discard", "", "Discard the composed message"},
		{"/vim", "[on or off or status]", "Toggle Vim editing in this terminal's composer (F7)"},
		{"/settings", "", "Settings in one menu: modes, models, theme, animations, Vim, alerts, the bar; kept between windows"},
		{"/statusline", "[ITEMS or all]", "Choose what the bar below the input and the project row show"},
	}},
	{"Models", []chatHelpEntry{
		{"/model", "[ID or N]", "Select a model for this conversation, from the menu or directly"},
		{"/models", "", "Browse and select models, by provider"},
		{"/reasoning", "[EFFORT]", "Select the reasoning effort"},
		{"/default", "[ID or N]", "Set the default model and provider for new conversations"},
		{"/fallback", "[ID or N or off]", "Continue on another model when a usage limit is reached"},
	}},
	{"During a turn", []chatHelpEntry{
		{"/cancel", "", "Stop the current turn"},
		{"/approve", "", "Allow the oldest pending request"},
		{"/deny", "", "Reject the oldest pending request"},
		{"/answer", "N X", "Answer question N with option X or text"},
		{"/queue", "[clear]", "The queued prompts, in a menu: Enter edits one, Delete removes it"},
		{"/btw", "QUESTION", "Ask a side question; works during a turn and is not saved"},
		{"/review", "[codex or claude] [FOCUS]", "A second opinion on the changes from the other agent; /review send hands it to this one"},
		{"/tasks", "", "Open or close the agent's pinned task list (Ctrl+T)"},
	}},
	{"Working modes", []chatHelpEntry{
		{"/plan", "[PROMPT or off or status]", "Use Plan mode for this and later turns"},
		{"/auto", "[on or off or status]", "Let an automatic reviewer handle approvals (on by default)"},
		{"/goal", "[ARGS]", "Set or manage a persistent goal for this conversation"},
		{"/compact", "[idle ...]", "Compact now; /compact idle on, off or DURATION sets idle compaction"},
		{"/crunch", "PROMPT", "Work until done, waiting out usage limits; bare /crunch shows its status or stops it"},
		{"/goalcrunch", "OBJECTIVE", "Like /crunch, until the goal is marked complete"},
		{"/schedule", "[in 30m or at 9:00] PROMPT", "Run a prompt later, also when you are away; bare /schedule lists them, Delete cancels; /schedule agents off keeps agents from setting follow-ups"},
		{"/compare", "PROMPT", "Run a prompt with Codex and Claude Code in two new worktrees; bare /compare picks the winner"},
	}},
	{"Workspace", []chatHelpEntry{
		{"/diff", "", "Show or hide the changes pane, or list the changes"},
		{"/image", "PATH", "Attach an image; Ctrl+V pastes one from the clipboard"},
		{"/agents", "", "The subagents, in a menu: Enter shows one; Ctrl+↓/↑ switches, Esc returns"},
		{"!COMMAND", "", "Run a shell command in this workspace"},
		{"@PATH", "", "Mention a workspace file; typing @ lists matches"},
	}},
	{"Git", []chatHelpEntry{
		{"/undo", "", "Restore the files to before the last turn; /rewind goes further back"},
		{"/redo", "", "Put back the files the last /undo restored"},
		{"/bring", "[NAME]", "Merge the changes of this repository's clone on another machine here, uncommitted; bare /bring lists them"},
		{"/commit", "[MESSAGE]", "Commit all changes; without MESSAGE the agent writes one for you to review in the input box"},
		{"/land", "[MESSAGE]", "Catch up with the main branch, run the tests, commit and push there; --no-test skips them, --on BRANCH picks another; /land agents off keeps agents from it"},
		{"/pr", "[TITLE]", "Push this branch and open a pull request (GitHub, GitLab, Gitea, Forgejo); the agent's text waits for review"},
		{"/test", "[COMMAND or set COMMAND]", "Run the tests; when they fail, the agent is asked to fix them"},
		{"/init", "", "Have the agent write or improve the project's AGENTS.md"},
	}},
	{"Session", []chatHelpEntry{
		{"/status", "", "Where it runs, the connection and its latency, the turn; one panel with /context, /usage, /mcp"},
		{"/context", "", "What fills the context window, as far as the agent reports it (a tab of /status)"},
		{"/alerts", "[on or off]", "Bell and desktop alerts for long turns and pending requests"},
		{"/notify", "[URL or off or test]", "Push notifications to a phone (ntfy.sh topic or webhook)"},
		{"/mcp", "", "The MCP servers this conversation loaded (a tab of /status)"},
		{"/usage", "", "The usage limits of the logins the control plane lends (a tab of /status)"},
		{"/update", "", "Have the control plane update Codex and Claude Code on every machine now"},
		{"/restart", "", "Restart the session on the newest installed Codex and Claude Code; the conversation continues"},
		{"/exit", "", "The ways to leave this window, explained, in a menu"},
		{"/menu", "", "Back to the launcher; the session keeps running"},
		{"/detach", "", "Disconnect and leave the session running"},
		{"/quit", "", "Stop idle sessions; leave active agents running"},
		{"/stop", "", "Stop the remote session and release the workspace"},
		{"/help", "", "Show the commands and keys"},
	}},
}

// chatHelpKeys pairs each key with what it does.
var chatHelpKeys = [][2]string{
	{"Enter", "sends; while a turn runs, the message joins that turn"},
	{"Tab", "while a turn runs queues the message for after it"},
	{"F1", "shows this help"},
	{"F2 · F3", "open the model and reasoning menus; `Shift+↑/↓` raises or lowers reasoning"},
	{"Shift+Tab", "toggles auto mode"},
	{"Ctrl+T", "opens or closes the task list pinned above the input"},
	{"F4", "shows or hides the changes pane"},
	{"Ctrl+F", "searches the conversation: `Enter` or `n` goes to older matches, `Shift+Enter` or `N` to newer ones"},
	{"PgUp · PgDn", "scroll the conversation; `End` on the input's end, or `Ctrl+End`, follows new output again"},
	{"Esc", "closes menus or enters Vim Normal mode. With Vim off and nothing open, it stops a running turn"},
	{"Ctrl+C", "stops a running turn; on an idle one it closes the session and the next `jara` starts a new conversation (`jara resume --latest` returns)"},
	{"Ctrl+D", "on an empty input detaches: the session keeps running and the next `jara` comes back to it"},
	{"←", "on an empty input goes back to the launcher when it opened this window, and otherwise opens recent sessions; in menus `→` chooses and `←` goes back"},
	{"Ctrl+G", "edits the input in `$VISUAL` or `$EDITOR`; the edited text comes back to the input unsent"},
	{"Ctrl+R", "searches earlier prompts: type to narrow, `Ctrl+R` again for older matches, `Enter` puts one in the input, `Esc` cancels"},
	{"Shift+drag", "selects text to copy with your terminal"},
}

// chatHelpCommandFiles says where prompt files become slash commands.
const chatHelpCommandFiles = "Prompt files in ~/.codex/prompts, ~/.claude/commands and the project's .claude/commands work as slash commands with either provider"

func (u *chatUI) help() string {
	var b strings.Builder
	for _, section := range chatHelpSections {
		b.WriteString("### " + section.title + "\n")
		for _, entry := range section.entries {
			command := entry.command
			if entry.args != "" {
				command += " " + entry.args
			}
			b.WriteString("- `" + command + "` — " + entry.about + "\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("### Keys\n")
	for _, key := range chatHelpKeys {
		b.WriteString("- `" + key[0] + "` " + key[1] + "\n")
	}
	b.WriteString("- " + chatHelpCommandFiles + "\n")
	return b.String()
}

// chatHelpRows lists the help panel's rows: each topic's heading and the
// commands and keys that match filter by name or description.
func chatHelpRows(filter string) []chatHelpRow {
	filter = strings.TrimSpace(filter)
	matches := func(key, about string) bool {
		return filter == "" || chatFuzzyScore(strings.TrimPrefix(key, "/"), strings.TrimPrefix(filter, "/")) > 0 ||
			strings.Contains(strings.ToLower(about), strings.ToLower(filter))
	}
	var rows []chatHelpRow
	add := func(heading string, entries []chatHelpRow) {
		if len(entries) > 0 {
			rows = append(append(rows, chatHelpRow{Heading: heading}), entries...)
		}
	}
	for _, section := range chatHelpSections {
		var entries []chatHelpRow
		for _, entry := range section.entries {
			key := entry.command
			if entry.args != "" {
				key += " " + entry.args
			}
			if chatLineModeCommands[entry.command] || !matches(entry.command, entry.about) {
				continue
			}
			insert := ""
			if strings.HasPrefix(entry.command, "/") {
				insert = entry.command
				if entry.args != "" {
					insert += " "
				}
			}
			entries = append(entries, chatHelpRow{Key: key, About: entry.about, Insert: insert})
		}
		add(section.title, entries)
	}
	var keys []chatHelpRow
	for _, key := range chatHelpKeys {
		about := strings.ReplaceAll(key[1], "`", "")
		if matches(key[0], about) {
			keys = append(keys, chatHelpRow{Key: key[0], About: about})
		}
	}
	if matches("", chatHelpCommandFiles) {
		keys = append(keys, chatHelpRow{Key: "Prompt files", About: strings.TrimPrefix(chatHelpCommandFiles, "Prompt files in ")})
	}
	add("Keys", keys)
	return rows
}
