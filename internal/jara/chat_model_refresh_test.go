package jara

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/protocol"
)

// answerModels answers the refresh under way with models, or an error.
func answerModels(t *testing.T, u *chatUI, wire *bytes.Buffer, failure string, models ...protocol.CodexModel) {
	t.Helper()
	id := ""
	for _, line := range strings.Split(wire.String(), "\n") {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal([]byte(line), &m) == nil && m.Method == "model/list" {
			id = string(m.ID)
		}
	}
	if id == "" {
		t.Fatalf("no model/list was sent: %s", wire)
	}
	wire.Reset()
	answer := `{"id":` + id + `,"error":{"code":-1,"message":"` + failure + `"}}`
	if failure == "" {
		data, _ := json.Marshal(map[string]any{"data": models})
		answer = `{"id":` + id + `,"result":` + string(data) + `}`
	}
	var m appMessage
	if err := json.Unmarshal([]byte(answer), &m); err != nil {
		t.Fatal(err)
	}
	if err := u.response(m); err != nil {
		t.Fatal(err)
	}
}

func claudeModel(id, name string, older bool) protocol.CodexModel {
	return protocol.CodexModel{ID: "claude/" + id, Model: "claude/" + id, DisplayName: name, Older: older,
		DefaultReasoningEffort: "medium", SupportedReasoningEfforts: effortOptions("low", "medium", "high")}
}

// The controls name the version without a picker having been opened.
func TestTheFooterNamesTheModelVersionAtStart(t *testing.T) {
	term, wire := newTestChatTerminal(t)
	u := term.u
	u.setEffectiveModel("claude/opus")
	if got := u.modelControlLabel() + ", " + u.reasoningControlLabel(); got != "Claude Opus, Default reasoning" {
		t.Fatalf("before %q", got)
	}
	if err := u.completeChatInitialization(false); err != nil {
		t.Fatal(err)
	}
	shown := len(term.transcript.transcriptLines(80))
	answerModels(t, u, wire, "", claudeModel("opus", "Claude Opus 5.6", false))
	if got := u.modelControlLabel() + ", " + u.reasoningControlLabel(); got != "Claude Opus 5.6, Medium · default" {
		t.Fatalf("after %q", got)
	}
	if term.picker.sync(u); term.picker.active() || len(term.transcript.transcriptLines(80)) != shown {
		t.Fatal("loading the models showed something")
	}
}

// An open picker takes over the list as it is now, with the same model
// selected.
func TestAnOpenPickerRefreshesItsModels(t *testing.T) {
	term, wire := newTestChatTerminal(t)
	u := term.u
	u.models = testModelBrowser(claudeModel("opus", "Claude Opus 5.5", false), claudeModel("haiku", "Claude Haiku 5.5", false),
		claudeModel("claude-opus-5", "Claude Opus 5", true))
	u.setEffectiveModel("claude/opus")
	now := []protocol.CodexModel{claudeModel("opus", "Claude Opus 5.6", false), claudeModel("sonnet", "Claude Sonnet 5.6", false),
		claudeModel("haiku", "Claude Haiku 5.5", false), claudeModel("claude-opus-5-5", "Claude Opus 5.5", true), claudeModel("claude-opus-5", "Claude Opus 5", true)}
	refresh := func(failure string) string {
		answerModels(t, u, wire, failure, now...)
		term.picker.sync(u)
		return pickerRows(term)
	}
	typeChatKeys(t, term, "\x1bOQ"+keyDown+keyRight) // Haiku, at High
	if got := refresh("busy"); got != "Choose a model|Claude Opus 5.5|>Claude Haiku 5.5|▸ More models" {
		t.Fatalf("after a failure %s", got)
	}
	term.handlePickerKey(chatEditorInput{Key: chatEditorEscape})
	typeChatKeys(t, term, "\x1bOQ"+keyDown+keyRight)
	if got := refresh(""); got != "Choose a model|Claude Opus 5.6|Claude Sonnet 5.6|>Claude Haiku 5.5|▸ More models" {
		t.Fatalf("refreshed %s", got)
	}
	if got := effortRow(term); !strings.Contains(got, "High effort") {
		t.Fatalf("the effort set was lost: %s", got)
	}
	typeChatKeys(t, term, "\r")
	if u.nextModel != "claude/haiku" || u.nextReasoning != "high" {
		t.Fatalf("chose %s at %s", u.nextModel, u.nextReasoning)
	}
}
