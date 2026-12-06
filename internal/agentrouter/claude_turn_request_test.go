package agentrouter

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/protocol"
)

// A turn's images and settings belong to it: a rejected turn leaves none
// behind, and turns queued behind a goal turn each keep their own.
func TestClaudeTurnsKeepTheirOwnImagesAndSettings(t *testing.T) {
	isolateAccounts(t)
	var ui, input bytes.Buffer
	thread := &Thread{ID: "th", Model: "sonnet", Segments: []ThreadSegment{{Agent: protocol.AgentClaude, BackendID: "b1"}}}
	r := &agentRouter{out: &ui, threads: map[string]*Thread{"th": thread}}
	s := newClaudeSession(r, thread, "b1", false)
	s.cmd, s.stdin, s.model, s.credentials = &exec.Cmd{}, nopWriteCloser{&input}, protocol.ClaudeCLIModel("sonnet"), claudeCredentialStamp()
	image := func(name string) claudeTurnRequest {
		return claudeTurnRequest{images: []map[string]any{{"type": "image", "name": name}}}
	}

	s.openTurn(nil)
	rejected := image("Z")
	rejected.model = "opus"
	_ = s.startRequestedTurn([]byte(`1`), "rejected", "rejected", rejected)
	if !strings.Contains(ui.String(), "already running") || thread.Model != "sonnet" {
		t.Fatalf("model %q after a rejected turn: %s", thread.Model, ui.String())
	}

	s.finishTurn("interrupted", "")
	s.goalTurn = true
	_ = s.startTurn(nil, "goal", "goal")
	if strings.Contains(input.String(), `"Z"`) {
		t.Fatalf("the rejected turn's image reached the next turn: %s", input.String())
	}
	_ = s.startRequestedTurn([]byte(`2`), "A", "A", image("X"))
	_ = s.startRequestedTurn([]byte(`3`), "B", "B", image("Y"))
	for _, want := range []string{"X", "Y"} {
		input.Reset()
		s.finishTurn("completed", "")
		if sent := input.String(); !strings.Contains(sent, `"name":"`+want+`"`) || strings.Count(sent, `"type":"image"`) != 1 {
			t.Fatalf("queued turn with %s sent %s; ui %s", want, sent, ui.String())
		}
	}
}
