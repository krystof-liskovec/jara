package jara

import (
	"slices"
	"strings"
	"testing"
)

func TestUpRecallsAReopenedConversationsPrompts(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	term.u.promptLog = []chatPromptEntry{{text: "first"}, {text: "second\n"}}
	up := func() string {
		term.editor.Apply(chatEditorInput{Key: chatEditorUp})
		return term.editor.Text()
	}
	if a, b, c := up(), up(), up(); a != "second" || b != "first" || c != "first" {
		t.Fatalf("up gave %q, %q, %q", a, b, c)
	}
	// What this window sent stays the newest, also a command.
	term.editor.SetText("")
	for _, text := range []string{"third", "/diff"} {
		term.editor.SetText(text)
		if result := term.editor.Apply(chatEditorInput{Key: chatEditorEnter}); !result.Submitted {
			t.Fatalf("%s was not sent", text)
		}
	}
	term.u.promptLog = append(term.u.promptLog, chatPromptEntry{text: "from the phone"}, chatPromptEntry{text: "third"})
	up()
	if want := []string{"first", "second", "from the phone", "third", "/diff"}; !slices.Equal(term.editor.history, want) {
		t.Fatalf("history %q", term.editor.history)
	}
	if term.editor.Text() != "/diff" {
		t.Fatalf("up gave %q", term.editor.Text())
	}
}

func TestEnterSendsAnArgumentTypedInFull(t *testing.T) {
	e := newChatEditor(1024)
	e.SetCompletionContext(chatCompletionContext{
		Reasoning: []chatCompletionOption{{Value: "xhigh", Description: "High, and more"}, {Value: "high"}},
		Models:    []chatCompletionOption{{Value: "gpt-5-mini"}, {Value: "gpt-5"}},
	})
	for _, command := range []string{"/reasoning high", "/model gpt-5"} {
		editorText(e, command)
		if result := e.Apply(chatEditorInput{Key: chatEditorEnter}); !result.Submitted || result.Value != command {
			t.Fatalf("%s: %+v, text %q", command, result, e.Text())
		}
	}
	// Another choice picked with the arrows is still completed first.
	editorText(e, "/model gpt-5")
	e.Apply(chatEditorInput{Key: chatEditorDown})
	if result := e.Apply(chatEditorInput{Key: chatEditorEnter}); result.Submitted || e.Text() != "/model gpt-5-mini" {
		t.Fatalf("%+v, text %q", result, e.Text())
	}
}

func TestCompletingKeepsAPasteCollapsed(t *testing.T) {
	e := newChatEditor(1 << 20)
	paste := strings.Repeat("line\n", 300)
	editorText(e, "see @ma")
	e.Apply(chatEditorInput{Key: chatEditorPaste, Text: paste}) // after the mention
	e.cursor = len("see @ma")
	e.candidates = []chatEditorCandidate{{start: 4, end: 7, replacement: "@main.go", append: " "}}
	if !e.applySelectedCompletion() || e.Text() != "see @main.go "+paste {
		t.Fatalf("text %.40q", e.Text())
	}
	if shown, _ := e.previewText(); !strings.HasPrefix(shown, "see @main.go [Pasted Content ") || strings.Contains(shown, "\n") {
		t.Fatalf("shown %.80q", shown)
	}
}
