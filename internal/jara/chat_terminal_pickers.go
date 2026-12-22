package jara

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

type chatTerminalPicker struct {
	kind     string
	selected int
	provider string            // the model picker's chosen provider; "" lists the providers
	filter   string            // typed to search the rows shown
	prompt   int               // the rewind picker's chosen prompt, from 1; 0 lists the prompts
	older    bool              // the model picker shows the older models too
	list     *chatModelBrowser // the models selected refers to
	effort   string            // the reasoning effort set with ←/→ in the model picker
}

func (p *chatTerminalPicker) request(u *chatUI, kind string) error {
	p.close()
	p.kind = kind
	if u.models != nil && u.models.complete && u.models.failure == "" {
		p.selectCurrent(u)
		u.refreshChatModels()
		return nil
	}
	u.pickerRequested = kind
	if err := u.startChatModelList(); err != nil {
		p.close()
		return err
	}
	return nil
}

func (p *chatTerminalPicker) sync(u *chatUI) {
	p.followModels(u)
	switch u.pickerRequested { // these need no model list
	case "rewind": // lists this conversation's prompts
		p.kind, p.selected, p.prompt, u.pickerRequested = "rewind", max(0, len(u.promptLog)-1), 0, ""
		return
	case "statusline", "queue", "agents", "schedule", "settings", "actions", "copy":
		p.kind, p.selected, p.filter, u.pickerRequested = u.pickerRequested, 0, "", ""
		if p.kind == "agents" {
			p.selected = max(0, slicesIndexAgent(u.agents, u.viewing)+1)
		}
		return
	}
	if chatLocalPicker(p.kind) {
		return
	}
	if u.pickerRequested != "" {
		p.kind = u.pickerRequested
	}
	if u.models == nil || !u.models.complete {
		return
	}
	if u.models.failure != "" {
		p.close()
		return
	}
	if u.pickerRequested != "" {
		p.close()
		p.kind = u.pickerRequested
		u.pickerRequested = ""
		p.selectCurrent(u)
	}
}

func (p *chatTerminalPicker) close() {
	*p = chatTerminalPicker{}
}

func (p *chatTerminalPicker) active() bool { return p.kind != "" }

func (p *chatTerminalPicker) selectCurrent(u *chatUI) {
	p.selected, p.list = 0, u.models
	switch p.kind {
	case "model", "default", "fallback":
		if u.models == nil {
			return
		}
		p.selectModel(u, u.pickerModelIndex(p.kind))
	case "reasoning":
		model := u.reasoningModel()
		if model == nil {
			return
		}
		current := u.currentChatReasoning()
		for index, option := range model.SupportedReasoningEfforts {
			if option.Value == current {
				p.selected = index
				return
			}
		}
	}
}

// listChoices lists every row of the open picker, before any search.
func (p *chatTerminalPicker) listChoices(u *chatUI) []chatCompletionChoice {
	if p.showsProviders(u) {
		return chatProviderPickerChoices(u, p.selected, p.kind)
	}
	switch p.kind {
	case "model":
		return p.withEffort(u, p.foldOlder(u, chatModelPickerChoices(u.models, u.nextModel, u.effectiveModel, p.selected, p.provider)))
	case "default", "fallback":
		return p.foldOlder(u, chatDefaultPickerChoices(u, p.selected, p.kind, p.provider))
	case "reasoning":
		return chatReasoningPickerChoices(u, p.selected)
	case "rewind":
		if p.prompt > 0 {
			return chatRewindModeChoices(u, p.prompt-1, p.selected)
		}
		return chatRewindPickerChoices(u, p.selected)
	case "statusline":
		return chatStatusLinePickerChoices(u, p.selected)
	case "queue":
		return chatQueuePickerChoices(u, p.selected)
	case "agents":
		return chatAgentsPickerChoices(u, p.selected)
	case "schedule":
		return chatSchedulePickerChoices(u, p.selected)
	case "settings":
		return chatSettingsPickerChoices(u, p.selected)
	case "actions":
		return chatActionPickerChoices(u, p.selected)
	case "copy":
		return chatCopyPickerChoices(u, p.selected)
	default:
		return nil
	}
}

// move steps the selection through the rows shown, skipping those a search
// hides.
func (p *chatTerminalPicker) move(u *chatUI, delta int) {
	shown := chatPickerShown(p.choices(u))
	if len(shown) == 0 {
		return
	}
	at := max(0, slices.Index(shown, p.selected))
	p.selected = shown[min(len(shown)-1, max(0, at+delta))]
}

func (p *chatTerminalPicker) choose(u *chatUI) error {
	switch p.kind {
	case "rewind":
		return p.chooseRewind(u)
	case "model", "default", "fallback":
		return p.chooseModel(u)
	case "statusline": // toggles and stays open
		return u.toggleStatusLineItem(p.selected)
	case "queue", "agents":
		p.chooseListEntry(u)
	case "schedule":
		p.close()
	case "settings":
		return p.chooseSetting(u)
	case "actions":
		p.chooseAction(u)
	case "copy":
		u.pendingLine = "/copy code " + strconv.Itoa(p.selected+1)
		p.close()
	case "reasoning":
		model := u.reasoningModel()
		if model == nil || p.selected >= len(model.SupportedReasoningEfforts) {
			return nil
		}
		effort := model.SupportedReasoningEfforts[p.selected].Value
		if err := u.chooseChatReasoning(effort); err != nil {
			return err
		}
		p.close()
	}
	return nil
}

// chatModelPickerChoices lists the models of one provider, or every model
// for an empty provider.
func chatModelPickerChoices(browser *chatModelBrowser, next, current string, selected int, provider string) []chatCompletionChoice {
	if browser == nil {
		return []chatCompletionChoice{{Value: "Loading models…"}}
	}
	if !browser.complete {
		return []chatCompletionChoice{{Value: "Loading models…"}}
	}
	if len(browser.models) == 0 {
		return []chatCompletionChoice{{Value: "No models found", Description: "Esc closes"}}
	}
	heading := chatCompletionChoice{Value: "Choose a model", Description: "For this conversation"}
	if provider != "" && len(chatModelProviders(browser.models)) > 1 {
		heading = chatCompletionChoice{Value: protocol.AgentDisplayName(provider) + " models", Description: "Esc goes back to the providers"}
	}
	choices := []chatCompletionChoice{heading}
	indexes := chatProviderModels(browser.models, provider)
	for index, at := range indexes {
		model := &browser.models[at]
		id, label, _ := modelOverride(*model)
		var marks []string
		if model.IsDefault {
			marks = append(marks, "default")
		}
		switch {
		case next != "" && (id == next || model.ID == next):
			marks = append(marks, "current") // a switch takes over from the running model
		case current != "" && (id == current || model.ID == current) && next != "":
			marks = append(marks, "running") // until the switch applies
		case current != "" && (id == current || model.ID == current):
			marks = append(marks, "current")
		}
		choices = append(choices, chatCompletionChoice{
			Value: label, Description: chatModelChoiceDescription(model, marks...), Selected: index == selected,
			Index: index, Total: len(indexes), Search: id,
		})
	}
	if browser.more && provider != protocol.AgentClaude { // further pages list Codex models
		choices = append(choices, chatCompletionChoice{Value: "More models available", Description: "Use /model ID to select one"})
	}
	return choices
}

func chatReasoningPickerChoices(u *chatUI, selected int) []chatCompletionChoice {
	model := u.reasoningModel()
	if model == nil {
		return []chatCompletionChoice{{Value: "Choose a listed model first", Description: "F2 opens model selection"}}
	}
	if len(model.SupportedReasoningEfforts) == 0 {
		return []chatCompletionChoice{{Value: "No reasoning choices", Description: chatModelDisplayName(model)}}
	}
	choices := []chatCompletionChoice{{Value: "Reasoning effort", Description: chatModelDisplayName(model)}}
	active := u.currentChatReasoning()
	for index, option := range model.SupportedReasoningEfforts {
		description := strings.TrimSpace(option.Description)
		if description == "" {
			description = "Reasoning effort"
		}
		if option.Value == active {
			description += " · selected"
		}
		choices = append(choices, chatCompletionChoice{
			Value: chatReasoningEffortLabel(option.Value), Description: description,
			Selected: index == selected, Index: index, Total: len(model.SupportedReasoningEfforts),
		})
	}
	return choices
}

func chatPickerErrorText(kind string, err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("%s: %s", kind, err.Error())
}

// chatConversationAge is how long ago a conversation changed, briefly.
func chatConversationAge(at int64) string {
	if at == 0 {
		return "saved"
	}
	age := time.Since(time.Unix(at, 0))
	if age < time.Hour {
		return "recent"
	}
	if age < 24*time.Hour {
		return fmt.Sprintf("%dh", int(age.Hours()))
	}
	return fmt.Sprintf("%dd", int(age.Hours()/24))
}

// slicesIndexAgent is the index of the agent with id, or -1.
func slicesIndexAgent(agents []*chatAgent, id string) int {
	return slices.IndexFunc(agents, func(agent *chatAgent) bool { return agent.id == id })
}
