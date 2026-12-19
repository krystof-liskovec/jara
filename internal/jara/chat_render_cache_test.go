package jara

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

func TestChatDiffLinesFollowChanges(t *testing.T) {
	var d chatDiffState
	d.record([]protocol.FileChange{{Path: "a.go", Diff: "@@ -1 +1 @@\n-old\n+new\n"}}, false)
	first := chatDiffLines(&d, 60)
	if again := chatDiffLines(&d, 60); &again[0] != &first[0] {
		t.Fatal("unchanged changes reuse the laid-out rows")
	}
	d.changes[0].Diff = "@@ -1 +1,2 @@\n-old\n+new\n+more\n" // edited in place
	if lines := chatDiffLines(&d, 60); !strings.Contains(lines[0].text, "+2 −1") {
		t.Fatalf("an edited change is laid out again: %q", lines[0].text)
	}
	d.git.available, d.git.changes = true, nil
	if lines := chatDiffLines(&d, 60); !strings.Contains(lines[0].text, "Uncommitted") {
		t.Fatalf("switching to Git's changes is laid out again: %q", lines[0].text)
	}
}

func TestChatShimmerSetsEachColorOnce(t *testing.T) {
	text := strings.Repeat("x", 40)
	shimmer := paintChatShimmer(text, 0, "100;100;100", "250;250;250", "0;0;0", "")
	// The band sits at the start; the rest of the text is in the base color.
	if count := strings.Count(shimmer, "100;100;100"); count != 1 {
		t.Fatalf("the base color is set %d times: %q", count, shimmer)
	}
	if !strings.HasSuffix(shimmer, strings.Repeat("x", 30)) {
		t.Fatalf("cells after the band need no color codes: %q", shimmer)
	}
}

func TestChatAnimationOnlyRunsForWhatIsShown(t *testing.T) {
	var out, wire bytes.Buffer
	u := newChatCommandTestUI(&out, &wire)
	now := time.UnixMilli(10_000)
	if frame := chatAnimationFrame(u, true, false, false, now); frame != -1 {
		t.Fatalf("an idle screen without the welcome mark does not animate: %d", frame)
	}
	if frame := chatAnimationFrame(u, true, true, false, now); frame < 0 {
		t.Fatal("the welcome mark twinkles")
	}
	u.busy = true
	local, remote := map[int]bool{}, map[int]bool{}
	for at := now; at.Before(now.Add(time.Second)); at = at.Add(chatTerminalRefresh) {
		local[chatAnimationFrame(u, true, false, false, at)] = true
		remote[chatAnimationFrame(u, true, false, true, at)] = true
	}
	if len(local) < 20 || len(remote) > 9 {
		t.Fatalf("frames per second: %d locally, %d over SSH", len(local), len(remote))
	}
}

func TestChatFrameReportsTheWelcomeMark(t *testing.T) {
	palette := menuColorsForBackground(terminalRGB{r: 30, g: 30, b: 30})
	if frame := renderChatView(chatViewModel{Motion: true, Mark: "✶"}, 80, 24, palette, true); !frame.Twinkle {
		t.Fatal("an empty conversation shows the welcome mark")
	}
	model := chatViewModel{Motion: true, TranscriptLines: []chatViewLine{{text: "hello", kind: "body"}}}
	if frame := renderChatView(model, 80, 24, palette, true); frame.Twinkle {
		t.Fatal("a conversation hides the welcome mark")
	}
}
