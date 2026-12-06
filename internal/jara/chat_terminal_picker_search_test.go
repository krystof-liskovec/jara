//go:build linux || darwin

package jara

import (
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/protocol"
)

func pickerSearchModels() *chatModelBrowser {
	return testModelBrowser(
		protocol.CodexModel{ID: "gpt-5.5", Model: "gpt-5.5", DisplayName: "GPT-5.5", IsDefault: true},
		protocol.CodexModel{ID: "gpt-6", Model: "gpt-6", DisplayName: "GPT-6"},
		protocol.CodexModel{ID: "claude/opus", Model: "claude/opus", DisplayName: "Claude Opus"},
		protocol.CodexModel{ID: "claude/sonnet", Model: "claude/sonnet", DisplayName: "Claude Sonnet"},
	)
}

func TestChatPickerSearchesAndPicksByNumber(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	u := term.u
	u.models = pickerSearchModels()

	// Rows are numbered; a digit opens the provider it numbers.
	typeChatKeys(t, term, "\x1bOQ")
	if choices := term.suggestions(); choices[1].Value != "1. Codex" || choices[2].Value != "2. Claude Code" {
		t.Fatalf("numbered rows %+v", choices)
	}
	typeChatKeys(t, term, "2")
	if got := pickerRows(term); got != "Claude Code models|>Claude Opus|Claude Sonnet" {
		t.Fatalf("2 opens Claude Code: %s", got)
	}
	// Typing searches the rows instead of closing the menu.
	typeChatKeys(t, term, "SON")
	if got := pickerRows(term); got != "Claude Code models|>Claude Sonnet" || !term.picker.active() {
		t.Fatalf("search %s", got)
	}
	if choices := term.suggestions(); choices[0].Description != "search: SON" {
		t.Fatalf("heading %+v", choices[0])
	}
	// A search that matches nothing shows so; Enter does nothing then.
	typeChatKeys(t, term, "x\r")
	if got := pickerRows(term); got != "Claude Code models|Nothing matches" || !term.picker.active() {
		t.Fatalf("no match %s", got)
	}
	// Backspace edits the search.
	typeChatKeys(t, term, "\x7f")
	if term.picker.filter != "SON" {
		t.Fatalf("backspace left %q", term.picker.filter)
	}
	// Escape clears the search, then goes back to the providers.
	term.handlePickerKey(chatEditorInput{Key: chatEditorEscape})
	if term.picker.filter != "" || term.picker.provider != protocol.AgentClaude {
		t.Fatalf("escape: filter %q provider %q", term.picker.filter, term.picker.provider)
	}
	term.handlePickerKey(chatEditorInput{Key: chatEditorEscape})
	if term.picker.provider != "" || !term.picker.active() {
		t.Fatalf("second escape: provider %q", term.picker.provider)
	}
	// A search, then Enter, chooses the match.
	typeChatKeys(t, term, "cod\rgpt-6\r")
	if term.picker.active() || u.nextModel != "gpt-6" {
		t.Fatalf("chose %q, picker %q", u.nextModel, term.picker.kind)
	}
	if term.editor.Text() != "" {
		t.Fatalf("picker keys reached the input box: %q", term.editor.Text())
	}
}

func TestDefaultAndFallbackPickersOpenOnProviders(t *testing.T) {
	term, wire := newTestChatTerminal(t)
	u := term.u
	u.models = pickerSearchModels()
	u.defaults = &protocol.DefaultModels{Agent: protocol.AgentClaude, Default: "claude/opus", Fallback: "gpt-6"}

	term.openPicker("default")
	if got := pickerRows(term); got != "Choose a provider|Codex|>Claude Code" {
		t.Fatalf("default providers %s", got)
	}
	if choices := term.suggestions(); !strings.HasSuffix(choices[2].Description, " · default") {
		t.Fatalf("default provider marked %+v", choices[2])
	}
	typeChatKeys(t, term, "\r")
	if got := pickerRows(term); got != "Claude Code models|>Claude Opus|Claude Sonnet" {
		t.Fatalf("default models %s", got)
	}
	typeChatKeys(t, term, "\x1b[B\r")
	if term.picker.active() || !strings.Contains(wire.String(), `"model":"claude/sonnet"`) || !strings.Contains(wire.String(), "jara/defaultModel/set") {
		t.Fatalf("default not set: %s", wire.String())
	}

	wire.Reset()
	term.openPicker("fallback")
	if got := pickerRows(term); got != "Choose a provider|>Codex|Claude Code" {
		t.Fatalf("fallback providers %s", got)
	}
	typeChatKeys(t, term, "1")
	if got := pickerRows(term); got != "Codex models|GPT-5.5|>GPT-6" {
		t.Fatalf("fallback models %s", got)
	}
	typeChatKeys(t, term, "1")
	if term.picker.active() || !strings.Contains(wire.String(), `"model":"gpt-5.5"`) || !strings.Contains(wire.String(), "jara/fallbackModel/set") {
		t.Fatalf("fallback not set: %s", wire.String())
	}
}
