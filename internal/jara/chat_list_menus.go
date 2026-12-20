package jara

import (
	"strconv"

	"krystof.liskovec/jara/internal/textutil"
)

// /queue and /agents open menus in the interactive terminal instead of
// numbered lists: the queue's prompts, where Enter edits one and Delete
// removes it, and the agents, where Enter shows one's transcript.

// chatLocalPicker reports whether a picker of kind lists what the window
// already has, or (the schedule) what a reply brought, so it opens without
// the model list.
func chatLocalPicker(kind string) bool {
	switch kind {
	case "rewind", "statusline", "queue", "agents", "schedule", "settings", "actions", "copy":
		return true
	}
	return false
}

// threadQueue lists this conversation's queued prompts in the order they run.
func (u *chatUI) threadQueue() []chatQueuedPrompt {
	var prompts []chatQueuedPrompt
	for _, prompt := range u.queuedPrompts {
		if prompt.threadID == u.thread {
			prompts = append(prompts, prompt)
		}
	}
	return prompts
}

func chatQueuePickerChoices(u *chatUI, selected int) []chatCompletionChoice {
	prompts := u.threadQueue()
	if len(prompts) == 0 {
		return []chatCompletionChoice{{Value: "No queued prompts", Description: "Tab queues the typed prompt while a turn runs · Esc closes"}}
	}
	choices := []chatCompletionChoice{{Value: "Queued prompts", Description: "Enter edits · Delete removes · Esc closes"}}
	for index, prompt := range prompts {
		description := "runs next"
		if index > 0 {
			description = "after " + strconv.Itoa(index) + " more"
		}
		choices = append(choices, chatCompletionChoice{Value: compactScheduledPrompt(prompt.text), Description: description,
			Selected: index == selected, Index: index, Total: len(prompts)})
	}
	return choices
}

// removeQueuedPrompt drops the prompt with id from the queue, and from the
// session's when it keeps one.
func (u *chatUI) removeQueuedPrompt(id uint64) {
	index, _, prompt, ok := u.queuedPromptByID(id)
	if !ok {
		return
	}
	u.queuedPrompts = append(u.queuedPrompts[:index], u.queuedPrompts[index+1:]...)
	if prompt.session != "" {
		_ = u.request("jara/queue/remove", map[string]string{"id": prompt.session})
	}
}

func chatAgentsPickerChoices(u *chatUI, selected int) []chatCompletionChoice {
	total := len(u.agents) + 1
	choices := []chatCompletionChoice{
		{Value: "Agents", Description: "Enter shows one · Ctrl+↓/↑ steps through them · Esc closes"},
		{Value: "Main agent", Description: "the conversation", Selected: selected == 0, Index: 0, Total: total},
	}
	for index, agent := range u.agents {
		description := agent.status
		if agent.id == u.viewing {
			description += " · shown"
		}
		choices = append(choices, chatCompletionChoice{Value: textutil.SanitizeText(agent.name), Description: description,
			Selected: index+1 == selected, Index: index + 1, Total: total})
	}
	return choices
}

// chooseListEntry acts on the chosen entry of the queue or agents menu.
func (p *chatTerminalPicker) chooseListEntry(u *chatUI) {
	selected, kind := p.selected, p.kind
	p.close()
	switch kind {
	case "queue":
		if prompts := u.threadQueue(); selected < len(prompts) {
			u.queueEditRequest = prompts[selected].id
		}
	case "agents":
		switch {
		case selected == 0:
			u.agentViewRequest = "main"
		case selected <= len(u.agents):
			u.agentViewRequest = u.agents[selected-1].id
		}
	}
}

// deleteListEntry removes the chosen queued prompt and keeps the menu open.
func (p *chatTerminalPicker) deleteListEntry(u *chatUI) bool {
	if p.kind != "queue" {
		return false
	}
	prompts := u.threadQueue()
	if p.selected < len(prompts) {
		u.removeQueuedPrompt(prompts[p.selected].id)
		p.selected = max(0, min(p.selected, len(prompts)-2))
	}
	return true
}
