package jara

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

// These benchmarks measure what a redraw costs on a large terminal (200×50)
// with a long conversation: CPU and allocations per frame, and the bytes
// written to the terminal, which matter over SSH from a phone.

func benchChatTerminal(b *testing.B, output *os.File, diff bool) *chatTerminal {
	b.Setenv("TMUX", "")
	var out, wire bytes.Buffer
	u := newChatCommandTestUI(&out, &wire)
	u.connected = true
	t := newChatTerminal(u, output)
	t.motion = true
	for i := 0; i < 300; i++ {
		t.transcript.WriteChatRole("user", fmt.Sprintf("question %d please do the thing\n", i))
		t.transcript.WriteChatRole("assistant", strings.Repeat("Some **bold** answer text with `code` and more words here. ", 8)+"\n```go\nfunc main() { fmt.Println(\"hi\") }\n```\n")
	}
	if diff {
		var changes []protocol.FileChange
		for f := 0; f < 30; f++ {
			var d strings.Builder
			d.WriteString("@@ -1,400 +1,400 @@\n")
			for l := 0; l < 400; l++ {
				fmt.Fprintf(&d, "+\tvalue%d := compute(%d, \"str\") // comment %d\n", l, l, f)
			}
			changes = append(changes, protocol.FileChange{Path: fmt.Sprintf("pkg/file%d.go", f), Diff: d.String()})
		}
		u.diff.record(changes, false)
	}
	u.busy = true
	u.activityLabel = "Thinking"
	u.turnStartedAt = time.Now()
	return t
}

func benchDevNull(b *testing.B) *os.File {
	output, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = output.Close() })
	return output
}

// benchChatFrames redraws a busy screen once per shimmer step.
func benchChatFrames(b *testing.B, diff bool) {
	t := benchChatTerminal(b, benchDevNull(b), diff)
	var written int
	now := time.Now()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		now = now.Add(chatShimmerStep)
		written += len(t.screen.update(t.frame(200, 50, now), 200, 50))
	}
	b.ReportMetric(float64(written)/float64(b.N), "termbytes/frame")
}

func BenchmarkChatFrameBusy(b *testing.B)            { benchChatFrames(b, false) }
func BenchmarkChatFrameBusyWithChanges(b *testing.B) { benchChatFrames(b, true) }

// BenchmarkChatFrameStreaming adds a word to the reply before each frame,
// in paragraphs of 20 words.
func BenchmarkChatFrameStreaming(b *testing.B) {
	t := benchChatTerminal(b, benchDevNull(b), false)
	now := time.Now()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		word := "word "
		if i%20 == 19 {
			word = "end.\n"
		}
		t.transcript.WriteChatRole("assistant", word)
		now = now.Add(16 * time.Millisecond)
		t.screen.update(t.frame(200, 50, now), 200, 50)
	}
}

func BenchmarkChatFrameScroll(b *testing.B) {
	t := benchChatTerminal(b, benchDevNull(b), false)
	var written int
	now := time.Now()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t.scrollOffset = (i % 500) * 3
		written += len(t.screen.update(t.frame(200, 50, now), 200, 50))
	}
	b.ReportMetric(float64(written)/float64(b.N), "termbytes/frame")
}

// benchChatSecond runs the terminal's ticker for a second of wall time and
// reports the bytes written to the terminal.
func benchChatSecond(b *testing.B, busy, remote bool) {
	file, err := os.Create(b.TempDir() + "/screen")
	if err != nil {
		b.Fatal(err)
	}
	defer file.Close()
	t := benchChatTerminal(b, file, false)
	t.u.busy, t.remote = busy, remote
	now := time.Now()
	if err := t.redraw(now); err != nil {
		b.Fatal(err)
	}
	start, _ := file.Seek(0, 1)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for tick := 0; tick < int(time.Second/chatTerminalRefresh); tick++ {
			now = now.Add(chatTerminalRefresh)
			if err := t.tick(now); err != nil {
				b.Fatal(err)
			}
		}
	}
	end, _ := file.Seek(0, 1)
	b.ReportMetric(float64(end-start)/float64(b.N), "termbytes/s")
}

func BenchmarkChatSecondIdle(b *testing.B)        { benchChatSecond(b, false, false) }
func BenchmarkChatSecondBusy(b *testing.B)        { benchChatSecond(b, true, false) }
func BenchmarkChatSecondBusyOverSSH(b *testing.B) { benchChatSecond(b, true, true) }
