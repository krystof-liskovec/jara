package jara

import (
	"os"
	"time"

	"golang.org/x/term"

	"krystof.liskovec/jara/internal/access"
)

// chatTerminalQueue returns the queued prompts' rows and the number of the
// one being edited, or 0.
func chatTerminalQueue(u *chatUI, queueEditor *chatQueueEditor) ([]chatViewLine, int) {
	editNumber := 0
	if queueEditor.active() {
		_, editNumber, _, _ = u.queuedPromptByID(queueEditor.id)
	}
	return u.queueViewLines(queueEditor.id), editNumber
}

func handleChatPaneKey(d *chatDiffState, event chatTerminalKeyEvent, output *os.File) {
	if event.diffPane {
		width, height, err := term.GetSize(int(output.Fd()))
		if err != nil {
			width, height = 80, 24
		}
		d.toggle(width, height)
		return
	}
	d.scroll = max(0, d.scroll-event.paneScroll) // the offset counts up from the newest change
}

// chatRemoteFrameStep paces the busy animation over SSH, where every frame
// crosses the network: about 8 frames a second, in step with the spinner.
const chatRemoteFrameStep = 120 * time.Millisecond

// chatRemoteRefresh is the least time between redraws over a network that
// input did not ask for, such as a streaming reply's: about 15 a second.
const chatRemoteRefresh = 64 * time.Millisecond

// drawDue reports whether something changed, the terminal has taken the last
// frame, and enough time passed to draw. Input and resizes draw at the local pace even over a network.
func (t *chatTerminal) drawDue(now time.Time) bool {
	pace := chatTerminalRefresh
	if t.remote && !t.urgent {
		pace = chatRemoteRefresh
	}
	return t.dirty && !t.writer.busy && (t.lastDraw.IsZero() || now.Sub(t.lastDraw) >= pace)
}

// chatRemoteTerminal reports whether the terminal is reached over SSH or
// through a worker's shell.
func chatRemoteTerminal() bool {
	return os.Getenv(access.RemoteTerminalEnv) != "" || os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != ""
}

// chatAnimationFrame returns the current animation frame, or -1 when nothing
// on screen is animating, so idle sessions do not redraw. twinkle says the
// welcome mark is on screen; remote slows the busy animation.
func chatAnimationFrame(u *chatUI, motion, twinkle, remote bool, now time.Time) int {
	switch {
	case u.busy && motion && !remote:
		return int(now.UnixMilli() / chatShimmerStep.Milliseconds())
	case u.busy && motion:
		return int(now.UnixMilli() / chatRemoteFrameStep.Milliseconds())
	case u.busy:
		return int(now.UnixMilli() / 120)
	case motion && u.diff.animating(now):
		return int(now.UnixMilli() / 16)
	case motion && twinkle:
		return int(now.UnixMilli() / chatTwinklePace.Milliseconds())
	}
	return -1
}

func chatWelcomeMark(motion bool, now time.Time) string {
	if !motion {
		return "✦"
	}
	return chatTwinkleMark(now)
}

// chatTerminalAttachImages turns Ctrl+V and pasted image paths into
// [Image #N] placeholders before the editor sees the input.
func chatTerminalAttachImages(u *chatUI, input *chatEditorInput) {
	switch input.Key {
	case chatEditorClipboardImage:
		input.Key, input.Text = chatEditorText, u.clipboardChatImagePlaceholder()
	case chatEditorPaste:
		if text, ok := u.pastedChatImage(input.Text); ok {
			input.Key, input.Text = chatEditorText, text
		}
	}
}
