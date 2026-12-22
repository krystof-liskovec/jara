package jara

import (
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

func effortOptions(levels ...string) []protocol.ReasoningEffortOption {
	var out []protocol.ReasoningEffortOption
	for _, level := range levels {
		out = append(out, protocol.ReasoningEffortOption{Value: level})
	}
	return out
}

func effortPicker(t *testing.T) *chatTerminal {
	t.Helper()
	term, _ := newTestChatTerminal(t)
	model := func(id, name, description string, older bool, levels ...string) protocol.CodexModel {
		return protocol.CodexModel{ID: id, Model: id, DisplayName: name, Description: description, Older: older,
			DefaultReasoningEffort: "medium", SupportedReasoningEfforts: effortOptions(levels...)}
	}
	term.u.models = testModelBrowser(
		model("claude/opus", "Claude Opus 5.6", "For complex work", false, "low", "medium", "high", "xhigh", "max"),
		model("claude/haiku", "Claude Haiku 5.5", "Fastest for quick answers", false, "low", "medium", "high"),
		model("claude/claude-opus-5-5", "Claude Opus 5.5", "For complex work", true, "low", "medium", "high", "max"),
		model("claude/claude-haiku-4-5", "Claude Haiku 4.5", "Fastest for quick answers", true),
	)
	term.u.setEffectiveModel("claude/opus")
	term.u.effectiveReasoning = "medium"
	typeChatKeys(t, term, "\x1bOQ")
	return term
}

func effortRow(term *chatTerminal) string {
	choices := term.suggestions()
	if last := choices[len(choices)-1]; last.Pinned {
		return last.Value + "|" + last.Description
	}
	return ""
}

const (
	keyUp, keyDown    = "\x1b[A", "\x1b[B"
	keyRight, keyLeft = "\x1b[C", "\x1b[D"
)

func TestTheModelPickerSetsTheEffortToo(t *testing.T) {
	term := effortPicker(t)
	if got := pickerRows(term); got != "Choose a model|>Claude Opus 5.6|Claude Haiku 5.5|▸ More models" {
		t.Fatalf("rows %s", got)
	}
	if got := effortRow(term); got != "◔ Medium effort|←/→ to adjust · default" {
		t.Fatalf("effort %q", got)
	}
	typeChatKeys(t, term, keyRight+keyRight+keyRight+keyRight) // stops at the highest
	if got := effortRow(term); got != "● Maximum effort|←/→ to adjust" {
		t.Fatalf("raised %q", got)
	}
	if term.u.nextReasoning != "" {
		t.Fatal("the effort applied before Enter")
	}
	// Another model shows the closest level it has, and moving back the one set.
	typeChatKeys(t, term, keyDown)
	if got := effortRow(term); !strings.HasPrefix(got, "● High effort") {
		t.Fatalf("on Haiku %q", got)
	}
	typeChatKeys(t, term, keyUp+keyLeft)
	if got := effortRow(term); !strings.HasPrefix(got, "◕ Extra high effort") {
		t.Fatalf("lowered %q", got)
	}
	typeChatKeys(t, term, "\r")
	if u := term.u; term.picker.active() || u.nextModel != "claude/opus" || u.nextReasoning != "xhigh" {
		t.Fatalf("chose %s at %s", u.nextModel, u.nextReasoning)
	}
}

func TestOlderModelsWaitBehindMoreModels(t *testing.T) {
	term := effortPicker(t)
	typeChatKeys(t, term, keyDown+keyDown+keyRight) // Right opens it
	if got := pickerRows(term); got != "Choose a model|Claude Opus 5.6|Claude Haiku 5.5|>Claude Opus 5.5|Claude Haiku 4.5" {
		t.Fatalf("opened %s", got)
	}
	typeChatKeys(t, term, keyDown+keyRight)
	if got := effortRow(term); got != "◌ No effort levels|Claude Haiku 4.5" {
		t.Fatalf("effort %q", got)
	}
	typeChatKeys(t, term, "\r")
	if u := term.u; u.nextModel != "claude/claude-haiku-4-5" || u.nextReasoning != "medium" {
		t.Fatalf("chose %s at %q", u.nextModel, u.nextReasoning)
	}
	// It opens on the older model in use, and a search finds them all, by ID too.
	typeChatKeys(t, term, "\x1bOQ")
	if got := pickerRows(term); !strings.HasSuffix(got, "|>Claude Haiku 4.5") {
		t.Fatalf("reopened %s", got)
	}
	term = effortPicker(t)
	typeChatKeys(t, term, "opus-5-5")
	if got := pickerRows(term); got != "Choose a model|>Claude Opus 5.5" {
		t.Fatalf("search %s", got)
	}
	term.handlePickerKey(chatEditorInput{Key: chatEditorEscape})
	if got := pickerRows(term); !strings.Contains(got, ">Claude Opus 5.5") {
		t.Fatalf("after the search %s", got)
	}
	typeChatKeys(t, term, "nothing like it")
	if got := pickerRows(term); !strings.HasSuffix(got, "|Nothing matches") || effortRow(term) != "" {
		t.Fatalf("no match %s", got)
	}
}

// The effort stays in view on small screens, and a tap raises it.
func TestTheEffortRowStaysInViewAndTakesTaps(t *testing.T) {
	term := effortPicker(t)
	term.picker.older = true
	for _, size := range [][2]int{{100, 30}, {40, 20}, {30, 12}} {
		frame := term.frame(size[0], size[1], time.Now())
		if chatRowContaining(frame, "Medium effort") < 0 || chatRowContaining(frame, "1. Claude Opus") < 0 {
			t.Fatalf("%v lacks the effort or the selection:\n%s", size, strings.Join(frame.Lines, "\n"))
		}
		if size[0] >= 40 && chatRowContaining(frame, "Claude Haiku 5.5") < 0 {
			t.Fatalf("%v cuts off a version", size)
		}
	}
	for _, want := range []string{"High", "Extra high", "Maximum", "Low"} { // round again
		term.targets = term.frame(40, 20, time.Now())
		if _, err := term.tap(4, chatRowContaining(term.targets, "effort")); err != nil {
			t.Fatal(err)
		}
		if got := effortRow(term); !strings.Contains(got, want+" effort") {
			t.Fatalf("after a tap %q, want %s", got, want)
		}
	}
}

func TestLevelsAboveMaximumKeepTheirRank(t *testing.T) {
	upToMax := &protocol.CodexModel{DefaultReasoningEffort: "medium", SupportedReasoningEfforts: effortOptions("low", "medium", "high", "xhigh", "max")}
	upToUltra := &protocol.CodexModel{DefaultReasoningEffort: "medium", SupportedReasoningEfforts: effortOptions("low", "medium", "high", "xhigh", "max", "ultra")}
	if got := chatNearestReasoning(upToMax, "ultra"); got != "max" {
		t.Fatalf("ultra became %s", got)
	}
	if got := chatNearestReasoning(upToUltra, "persistent"); got != "ultra" {
		t.Fatalf("persistent became %s", got)
	}
}
