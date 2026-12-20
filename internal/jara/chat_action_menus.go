package jara

import "strings"

// Commands whose bare form used to print a usage line open a menu of what
// they can do instead: /crunch and /goalcrunch, /compare while a comparison
// is open, and /exit, which explains the ways to leave. Choosing an entry
// runs its command, which still works typed.

type chatAction struct {
	label, description, line string
}

// chatActionMenu is the open menu's title and entries.
type chatActionMenu struct {
	title, hint string
	actions     []chatAction
}

var chatExitMenu = chatActionMenu{"Leave this window", "the session runs on the control plane's machine", []chatAction{
	{"Back to the launcher", "the session keeps running: /menu", "/menu"},
	{"Detach", "disconnect; the session keeps running: /detach", "/detach"},
	{"Quit", "stop the session if it is idle; running agents go on: /quit", "/quit"},
	{"Stop the session", "stop it now and release the workspace: /stop", "/stop"},
}}

func chatCrunchMenu(command string) chatActionMenu {
	return chatActionMenu{strings.TrimPrefix(command, "/"), "type " + command + " " + map[bool]string{true: "OBJECTIVE", false: "PROMPT"}[command == "/goalcrunch"] + " to start one", []chatAction{
		{"Status", "what the crunch is doing and what it waits for", command + " status"},
		{"Stop", "stop the crunch in this conversation", command + " stop"},
	}}
}

var chatCompareMenu = chatActionMenu{"The open comparison", "Codex worked in A, Claude Code in B", []chatAction{
	{"Status", "how far each one got", "/compare status"},
	{"Keep A", "apply Codex's changes here", "/compare pick a"},
	{"Keep B", "apply Claude Code's changes here", "/compare pick b"},
	{"Forget it", "close the comparison; its worktrees stay in the launcher", "/compare forget"},
}}

// openActionMenu opens menu in the terminal, or prints its commands.
func (u *chatUI) openActionMenu(menu chatActionMenu) {
	if !chatUIIsInteractive(u) {
		var b strings.Builder
		for _, action := range menu.actions {
			b.WriteString(action.line + "  " + action.description + "\n")
		}
		u.printRole("system", b.String())
		return
	}
	u.actionMenu, u.pickerRequested = &menu, "actions"
}

func chatActionPickerChoices(u *chatUI, selected int) []chatCompletionChoice {
	menu := u.actionMenu
	if menu == nil {
		return nil
	}
	choices := []chatCompletionChoice{{Value: menu.title, Description: menu.hint + " · Esc closes"}}
	for index, action := range menu.actions {
		choices = append(choices, chatCompletionChoice{Value: action.label, Description: action.description,
			Selected: index == selected, Index: index, Total: len(menu.actions)})
	}
	return choices
}

// chooseAction closes the menu and has the terminal run the chosen command.
func (p *chatTerminalPicker) chooseAction(u *chatUI) {
	selected := p.selected
	p.close()
	if menu := u.actionMenu; menu != nil && selected >= 0 && selected < len(menu.actions) {
		u.pendingLine = menu.actions[selected].line
	}
	u.actionMenu = nil
}
