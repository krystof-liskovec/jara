package jara

import (
	"encoding/json"
	"strings"
	"testing"
)

func chatSideReply(t *testing.T, answer string) appMessage {
	t.Helper()
	result, _ := json.Marshal(map[string]string{"answer": answer})
	return appMessage{Result: result}
}

func TestAgentWrittenCommitWaitsInTheInputBox(t *testing.T) {
	term, wire := newTestChatTerminal(t)
	u := term.u
	wire.Reset()
	u.acceptChatCommitMessage(chatSideReply(t, "feat: add the bar\n\nIt shows the model."), chatPending{})
	term.applyPrefill()
	if got := term.editor.Text(); got != "/commit feat: add the bar\n\nIt shows the model." {
		t.Fatalf("input box: %q", got)
	}
	if strings.Contains(wire.String(), chatCommitMethod) {
		t.Fatalf("committed before Enter: %s", wire.String())
	}
}

func TestAgentWrittenPullRequestWaitsInTheInputBox(t *testing.T) {
	term, wire := newTestChatTerminal(t)
	u := term.u
	wire.Reset()
	u.acceptChatPRText(chatSideReply(t, "Add the bar\n\nShows the model and context."), chatPending{})
	term.applyPrefill()
	if got := term.editor.Text(); got != "/pr Add the bar\n\nShows the model and context." {
		t.Fatalf("input box: %q", got)
	}
	if strings.Contains(wire.String(), chatPRMethod) {
		t.Fatalf("opened before Enter: %s", wire.String())
	}
	// Enter sends the title and the edited description.
	u.continueChatPR(chatPRInfo{Branch: "feature", Default: "main", Ahead: 1, Log: "commits"}, "Add the bar\n\nEdited.")
	if !strings.Contains(wire.String(), `"title":"Add the bar"`) || !strings.Contains(wire.String(), `"body":"Edited."`) {
		t.Fatalf("pull request request: %s", wire.String())
	}
}
