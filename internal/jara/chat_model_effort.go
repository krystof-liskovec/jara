package jara

import (
	"slices"
	"strconv"
	"strings"

	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/textutil"
)

// The model picker sets the reasoning effort along with the model: ←/→ step
// through the levels of the model selected, shown in the picker's last row,
// and Enter applies both. Older models wait behind "More models".

// chatModelChoiceDescription describes a model's row: its marks, which a
// narrow screen must not cut off, and what it is for, or else its ID.
func chatModelChoiceDescription(model *protocol.CodexModel, marks ...string) string {
	if model.Description != "" {
		return strings.Join(append(marks, model.Description), " · ")
	}
	id, _, _ := modelOverride(*model)
	return strings.Join(append([]string{id}, marks...), " · ")
}

// foldOlder puts one row in place of the older models, until it is chosen
// or a search looks through all of them.
func (p *chatTerminalPicker) foldOlder(u *chatUI, choices []chatCompletionChoice) []chatCompletionChoice {
	if p.older || p.filter != "" || u.models == nil {
		return choices
	}
	indexes := chatProviderModels(u.models.models, p.provider)
	if p.selected < len(indexes) && u.models.models[indexes[p.selected]].Older {
		return choices // one a search found
	}
	shown, older := make([]chatCompletionChoice, 0, len(choices)), 0
	for _, choice := range choices {
		if choice.Total > 0 && u.models.models[indexes[choice.Index]].Older {
			older++
			continue
		}
		shown = append(shown, choice)
	}
	if older == 0 {
		return choices
	}
	description := strconv.Itoa(older) + " older versions"
	if older == 1 {
		description = "1 older version"
	}
	return append(shown, chatCompletionChoice{Value: "▸ More models", Description: description,
		Selected: p.selected == len(indexes), Index: len(indexes), Total: len(indexes)})
}

// effortModel is the model whose effort ←/→ set: the one selected in the
// model picker.
func (p *chatTerminalPicker) effortModel(u *chatUI) *protocol.CodexModel {
	if p.kind != "model" || u.models == nil || !u.models.complete || p.showsProviders(u) {
		return nil
	}
	if indexes := chatProviderModels(u.models.models, p.provider); p.selected < len(indexes) {
		return &u.models.models[indexes[p.selected]]
	}
	return nil
}

// effortFor is the level choosing model would set.
func (p *chatTerminalPicker) effortFor(u *chatUI, model *protocol.CodexModel) string {
	return chatNearestReasoning(model, textutil.FirstNonEmpty(p.effort, u.nextReasoning, u.effectiveReasoning))
}

// stepEffort moves the effort by delta levels; wrap goes on from the
// highest at the lowest, for taps. It reports whether the open picker sets
// an effort at all.
func (p *chatTerminalPicker) stepEffort(u *chatUI, delta int, wrap bool) bool {
	model := p.effortModel(u)
	if model == nil {
		return false
	}
	options := model.SupportedReasoningEfforts
	if len(options) == 0 {
		return true
	}
	current := p.effortFor(u, model)
	at := max(0, slices.IndexFunc(options, func(option protocol.ReasoningEffortOption) bool { return option.Value == current })) + delta
	if wrap {
		at = (at + len(options)) % len(options)
	}
	p.effort = options[min(len(options)-1, max(0, at))].Value
	return true
}

// withEffort adds the row that shows the effort.
func (p *chatTerminalPicker) withEffort(u *chatUI, choices []chatCompletionChoice) []chatCompletionChoice {
	if len(chatPickerShown(choices)) == 0 {
		return choices
	}
	row := chatCompletionChoice{Pinned: true}
	model := p.effortModel(u)
	switch {
	case model == nil:
		row.Value, row.Description = "◌ Effort", "choose a model first"
	case len(model.SupportedReasoningEfforts) == 0:
		row.Value, row.Description = "◌ No effort levels", chatModelDisplayName(model)
	default:
		effort, options := p.effortFor(u, model), model.SupportedReasoningEfforts
		at := slices.IndexFunc(options, func(option protocol.ReasoningEffortOption) bool { return option.Value == effort })
		dials := []rune("○◔◑◕●")
		dial := dials[max(0, at)*(len(dials)-1)/max(1, len(options)-1)]
		row.Value, row.Description = string(dial)+" "+chatReasoningEffortLabel(effort)+" effort", "←/→ to adjust"
		if effort == model.DefaultReasoningEffort {
			row.Description += " · default"
		}
	}
	return append(choices, row)
}
