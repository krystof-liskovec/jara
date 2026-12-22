package jara

import (
	"slices"

	"krystof.liskovec/jara/internal/protocol"
)

// The model list loads by itself: once connected, so the controls name the
// model's version, and again whenever a model picker opens, which meanwhile
// shows the list it has. The agents' models change under a running window:
// a new version of an agent, or what its provider offers. A refresh says
// nothing, also when it fails.

const chatModelRefresh = "refresh" // the action of its model/list requests

func (u *chatUI) refreshChatModels() {
	if !u.connected || u.chatOffline() || !chatUIIsInteractive(u) {
		return
	}
	u.dropChatModelRefresh()
	u.modelRefresh = newChatModelBrowser()
	u.requestChatModelRefresh()
}

func (u *chatUI) requestChatModelRefresh() {
	if u.requestWithAction("model/list", u.modelRefresh.requestParams(), chatModelRefresh) != nil {
		u.modelRefresh = nil
	}
}

// dropChatModelRefresh forgets the refresh under way.
func (u *chatUI) dropChatModelRefresh() {
	u.modelRefresh = nil
	for id, pending := range u.pending {
		if pending.method == "model/list" && pending.action == chatModelRefresh {
			delete(u.pending, id)
		}
	}
}

// acceptChatModelRefresh takes a page of the refresh; the whole list
// replaces the one shown, unless that is still loading itself.
func (u *chatUI) acceptChatModelRefresh(m appMessage) {
	browser := u.modelRefresh
	if browser == nil || m.Error != nil {
		u.modelRefresh = nil
		return
	}
	more, err := browser.acceptPage(m.Result)
	if err != nil {
		u.modelRefresh = nil
		return
	}
	if more {
		u.requestChatModelRefresh()
		return
	}
	u.modelRefresh = nil
	if len(browser.models) == 0 || u.models != nil && !u.models.complete {
		return
	}
	u.models = browser
	if u.nextModel != "" {
		u.nextModelLabel = u.modelName(u.nextModel)
	}
	u.labelReplies()
}

// followModels keeps the selection on its model when a refresh replaced the
// list.
func (p *chatTerminalPicker) followModels(u *chatUI) {
	if !chatModelPickerKind(p.kind) || u.models == nil || !u.models.complete {
		return
	}
	old := p.list
	if p.list = u.models; old == nil || old == u.models {
		return
	}
	was, now := old.models, u.models.models
	if p.provider == "" && len(chatModelProviders(was)) > 1 { // on a provider
		providers, name := chatModelProviders(was), ""
		if p.selected < len(providers) {
			name = providers[p.selected]
		}
		if len(chatModelProviders(now)) > 1 {
			p.selected = max(0, slices.Index(chatModelProviders(now), name))
			return
		}
		p.selectModel(u, u.pickerModelIndex(p.kind))
		return
	}
	indexes := chatProviderModels(was, p.provider)
	if p.selected >= len(indexes) { // on "More models"
		p.selected = len(chatProviderModels(now, p.provider))
		return
	}
	id := was[indexes[p.selected]].ID
	index := slices.IndexFunc(now, func(model protocol.CodexModel) bool { return model.ID == id })
	older := p.older
	if index < 0 {
		index = u.pickerModelIndex(p.kind)
	}
	p.selectModel(u, index)
	p.older = p.older || older
}
