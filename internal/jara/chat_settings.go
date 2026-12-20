package jara

// /settings gathers the window's switches in one menu, as Codex's and
// Claude Code's settings do: Enter turns a switch on or off and the menu
// stays open; the entries that take a value put their command in the input
// box, and the bottom bar opens its own menu. Each switch's command still
// works on its own.

type chatSetting struct {
	name, description string
	state             func(u *chatUI) string // "on", "off", or "" for no state
	choose            func(u *chatUI) error
}

var chatSettings = []chatSetting{
	{"Auto mode", "an automatic reviewer handles approvals (Shift+Tab)",
		func(u *chatUI) string { return chatOnOff(!u.manualApprovals) },
		func(u *chatUI) error { u.toggleAutoMode(); return nil }},
	{"Plan mode", "the agent plans before it changes anything",
		func(u *chatUI) string { return chatOnOff(u.planMode) },
		func(u *chatUI) error {
			if u.planMode {
				return u.runChatPlanCommand("/plan off")
			}
			return u.runChatPlanCommand("/plan on")
		}},
	{"Vim editing", "Vim keys in the input box (F7)",
		func(u *chatUI) string {
			if u.vimOn == nil {
				return ""
			}
			return chatOnOff(u.vimOn())
		},
		func(u *chatUI) error { return u.runChatVimCommand("") }},
	{"Alerts", "the bell and a desktop notification for long turns and requests",
		func(u *chatUI) string { return chatOnOff(!u.alertsOff) },
		func(u *chatUI) error {
			u.runChatAlertsCommand(map[bool]string{true: "on", false: "off"}[u.alertsOff])
			return nil
		}},
	{"Push notifications…", "to your phone through ntfy.sh or a webhook: /notify URL",
		nil, func(u *chatUI) error { u.prefill = "/notify "; return nil }},
	{"Idle compaction…", "compact a large idle conversation before its cache expires: /compact idle",
		nil, func(u *chatUI) error { u.prefill = "/compact idle "; return nil }},
	{"Bottom bar…", "what the bar below the input shows: /statusline",
		nil, func(u *chatUI) error { u.pickerRequested = "statusline"; return nil }},
}

func chatOnOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func chatSettingsPickerChoices(u *chatUI, selected int) []chatCompletionChoice {
	choices := []chatCompletionChoice{{Value: "Settings", Description: "Enter switches · Esc closes"}}
	for index, setting := range chatSettings {
		value := setting.name
		if setting.state != nil {
			if state := setting.state(u); state != "" {
				value += " · " + state
			}
		}
		choices = append(choices, chatCompletionChoice{Value: value, Description: setting.description,
			Selected: index == selected, Index: index, Total: len(chatSettings)})
	}
	return choices
}

// chooseSetting switches the chosen setting and keeps the menu open, or
// closes it for an entry that goes on elsewhere.
func (p *chatTerminalPicker) chooseSetting(u *chatUI) error {
	if p.selected < 0 || p.selected >= len(chatSettings) {
		return nil
	}
	setting := chatSettings[p.selected]
	if setting.state == nil {
		p.close()
	}
	return setting.choose(u)
}
