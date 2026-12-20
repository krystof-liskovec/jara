package jara

import (
	"strings"
	"testing"
)

func TestQueueMenuEditsAndRemoves(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	u := term.u
	u.thread = "th-1"
	u.queuedPrompts = []chatQueuedPrompt{u.newQueuedPrompt("th-1", "first"), u.newQueuedPrompt("other", "elsewhere"),
		u.newQueuedPrompt("th-1", "second")}
	typeChatKeys(t, term, "/queue\r")
	if got := pickerRows(term); got != "Queued prompts|>first|second" {
		t.Fatalf("/queue lists this conversation's prompts: %s", got)
	}
	typeChatKeys(t, term, "\x1b[3~") // Delete
	if got := pickerRows(term); got != "Queued prompts|>second" || len(u.queuedPrompts) != 2 {
		t.Fatalf("Delete removes the chosen prompt: %s, queue %d", got, len(u.queuedPrompts))
	}
	typeChatKeys(t, term, "\r")
	if term.picker.active() || !term.queueEditor.active() || term.editor.Text() != "second" {
		t.Fatalf("Enter edits it: picker %v editing %v text %q", term.picker.active(), term.queueEditor.active(), term.editor.Text())
	}
}

func TestAgentsMenuShowsTheChosenAgent(t *testing.T) {
	term, _ := newTestChatTerminal(t)
	u := term.u
	agent := &chatAgent{id: "a-1", name: "explorer", status: "running"}
	u.agents = []*chatAgent{agent}
	u.agentByID = map[string]*chatAgent{"a-1": agent}
	typeChatKeys(t, term, "/agents\r")
	if got := pickerRows(term); !strings.HasPrefix(got, "Agents|>Main agent|explorer") {
		t.Fatalf("/agents lists the agents: %s", got)
	}
	typeChatKeys(t, term, "\x1b[B\r")
	if term.picker.active() || u.viewing != "a-1" {
		t.Fatalf("Enter shows the agent: picker %v viewing %q", term.picker.active(), u.viewing)
	}
}
