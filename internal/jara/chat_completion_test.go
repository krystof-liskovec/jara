package jara

import (
	"fmt"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/protocol"
)

func TestChatCompletionCatalogIsTheHelpTable(t *testing.T) {
	var help []string
	for _, section := range chatHelpSections {
		for _, entry := range section.entries {
			if strings.HasPrefix(entry.command, "/") {
				help = append(help, entry.command+"|"+entry.about)
			}
		}
	}
	var catalog []string
	for _, choice := range chatCompletionCatalog() {
		if choice.Description == "" {
			t.Errorf("command %s has no description", choice.Value)
		}
		catalog = append(catalog, choice.Value+"|"+choice.Description)
	}
	if strings.Join(help, "\n") != strings.Join(catalog, "\n") {
		t.Fatalf("completion and help differ:\n%v\n%v", catalog, help)
	}
	for _, command := range chatCommandCompletions {
		if command.name == "/model" && !command.arguments || command.name == "/models" && command.arguments {
			t.Errorf("%s arguments %v", command.name, command.arguments)
		}
	}
}

func TestChatCompletionOffersModelsToDefaultAndFallback(t *testing.T) {
	context := chatCompletionContext{Models: []chatCompletionOption{{Value: "gpt-6", Description: "GPT-6"}, {Value: "claude/opus", Description: "Claude Opus"}}}
	for _, test := range []struct{ text, want string }{
		{"/default cla", "/default claude/opus"},
		{"/fallback gpt", "/fallback gpt-6"},
		{"/fallback of", "/fallback off"},
	} {
		choices := chatCompletionCandidates(test.text, len(test.text), context)
		if len(choices) != 1 || choices[0].replacement != test.want {
			t.Errorf("%s: %+v", test.text, choices)
		}
	}
}

func TestChatCompletionKeepsAnExactCommandOpenForALongerCustomOne(t *testing.T) {
	context := chatCompletionContext{Commands: []chatCommandCompletion{
		{name: "/ship", description: "Ship it", arguments: true},
		{name: "/ship-docs", description: "Ship the docs", arguments: true},
	}}
	choices := chatCompletionCandidates("/ship", 5, context)
	if len(choices) != 2 || choices[0].replacement != "/ship" || choices[1].replacement != "/ship-docs" {
		t.Fatalf("exact custom command with a longer one: %+v", choices)
	}
	if choices = chatCompletionCandidates("/ship-docs", 10, context); len(choices) != 0 {
		t.Fatalf("an exact, unambiguous command needs no menu: %+v", choices)
	}
}

func TestChatCompletionUsesCachedModelChoicesAndScrolls(t *testing.T) {
	e := newChatEditor(1024)
	context := chatCompletionContext{}
	for i := 1; i <= 10; i++ {
		context.Models = append(context.Models, chatCompletionOption{
			Value:       fmt.Sprintf("provider:model-%02d", i),
			Description: fmt.Sprintf("Model %02d", i),
		})
	}
	e.SetCompletionContext(context)
	editorText(e, "/model ")
	choices := e.Completions()
	if len(choices) != chatEditorCompletionWindow || !choices[0].Selected || choices[0].Total != 10 {
		t.Fatalf("initial completion window is incorrect: %+v", choices)
	}
	for i := 0; i < 8; i++ {
		if !e.Apply(chatEditorInput{Key: chatEditorDown}).Changed {
			t.Fatal("completion selection stopped before the final choice")
		}
	}
	choices = e.Completions()
	if len(choices) != chatEditorCompletionWindow || choices[0].Index != 3 || !choices[len(choices)-1].Selected {
		t.Fatalf("completion window did not scroll with selection: %+v", choices)
	}
	result := e.Apply(chatEditorInput{Key: chatEditorTab})
	if result.Submitted || e.Text() != "/model provider:model-09" {
		t.Fatalf("Tab did not insert the selected provider-qualified model: result=%+v text=%q", result, e.Text())
	}
	if len(e.Completions()) != 0 {
		t.Fatal("applied completion menu remained open")
	}
}

func TestChatCompletionFiltersModelAndSessionArgumentsFromFrozenCaches(t *testing.T) {
	context := chatCompletionContext{
		Models: []chatCompletionOption{
			{Value: "gpt-5-codex", Description: "GPT 5 Codex"},
			{Value: "gpt-5-mini", Description: "GPT 5 Mini"},
			{Value: "other", Description: "Other"},
		},
		Sessions: []chatCompletionOption{
			{Value: "1", Description: "Fix mobile composer"},
			{Value: "2", Description: "Refactor sync flow"},
		},
	}
	e := newChatEditor(1024)
	e.SetCompletionContext(context)
	editorText(e, "/model gpt-5-c")
	choices := e.Completions()
	if len(choices) != 1 || choices[0].Value != "/model gpt-5-codex" {
		t.Fatalf("model argument filter returned wrong choices: %+v", choices)
	}
	result := e.Apply(chatEditorInput{Key: chatEditorEnter})
	if result.Submitted || e.Text() != "/model gpt-5-codex" {
		t.Fatalf("Enter executed or altered model choice: %+v text=%q", result, e.Text())
	}

	e.SetText("/resume 2")
	e.SetCompletionContext(context)
	choices = e.Completions()
	if len(choices) != 1 || choices[0].Value != "/resume 2" || choices[0].Description != "Refactor sync flow" {
		t.Fatalf("session completion did not use displayed choice: %+v", choices)
	}
	e.Apply(chatEditorInput{Key: chatEditorEscape})
	if len(e.Completions()) != 0 {
		t.Fatal("Escape did not dismiss completion choices")
	}
}

func TestChatCompletionContextOnlyExposesCompletedServerCaches(t *testing.T) {
	u := &chatUI{
		models:   &chatModelBrowser{models: []protocol.CodexModel{{ID: "gpt-5"}}, complete: false},
		sessions: &chatSessionBrowser{matches: []Conversation{{ID: "thread-1", Name: "One"}}, complete: false},
	}
	context := chatCompletionContextFromUI(u)
	if len(context.Models) != 0 || len(context.Sessions) != 0 {
		t.Fatalf("incomplete lookup was exposed for numeric selection: %+v", context)
	}
	u.models.complete = true
	u.sessions.complete = true
	context = chatCompletionContextFromUI(u)
	if len(context.Models) != 1 || context.Models[0].Value != "gpt-5" || len(context.Sessions) != 1 || context.Sessions[0].Value != "1" {
		t.Fatalf("completed catalog choices missing from context: %+v", context)
	}
}
