package jara

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// /copy copies the agent's last answer as it wrote it, in Markdown;
// /copy code copies the answer's last code block and /copy code N its Nth.
// What it did shows briefly at the bottom right, as after a selection.
func (t *chatTerminal) copyCommand(args string) {
	t.dirty, t.copiedAt = true, time.Now()
	answer := t.transcript.lastAnswer()
	if answer == "" {
		t.copied = "No answer to copy yet"
		return
	}
	fields := strings.Fields(args)
	text, what := answer, "the answer"
	switch {
	case len(fields) == 0:
	case fields[0] == "code" && len(fields) <= 2:
		blocks := chatCodeBlocks(answer)
		if len(blocks) == 0 {
			t.copied = "The last answer has no code block"
			return
		}
		n := len(blocks)
		if len(fields) == 1 && n > 1 { // which one: a menu of them
			t.u.copyBlocks = blocks
			t.picker.close()
			t.picker.kind, t.picker.selected = "copy", n-1
			t.copied = ""
			return
		}
		if len(fields) == 2 {
			var err error
			if n, err = strconv.Atoi(fields[1]); err != nil || n < 1 || n > len(blocks) {
				t.copied = fmt.Sprintf("The last answer has code blocks 1 to %d", len(blocks))
				return
			}
		}
		text, what = blocks[n-1], "code block "+strconv.Itoa(n)
	default:
		t.copied = "Use /copy, /copy code or /copy code N"
		return
	}
	t.copyToClipboard(text)
	t.copied = fmt.Sprintf("Copied %s · %d characters", what, len([]rune(text)))
}

// lastAnswer is the text of the agent's last answer in the conversation.
func (o *chatTerminalOutput) lastAnswer() string {
	for i := len(o.entries) - 1; i >= 0; i-- {
		if e := o.entries[i]; e.role == "assistant" && e.tool == nil {
			if text := strings.TrimSpace(e.text.String()); text != "" {
				return text
			}
		}
	}
	return ""
}

// chatCodeBlocks are the contents of the fenced code blocks in Markdown,
// in order; an unclosed last fence runs to the end.
func chatCodeBlocks(markdown string) []string {
	var blocks []string
	var current []string
	fence := ""
	for _, line := range strings.Split(markdown, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if fence == "" {
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				fence, current = trimmed[:3], nil
			}
			continue
		}
		if strings.HasPrefix(trimmed, fence) && strings.TrimSpace(strings.TrimLeft(trimmed, fence[:1])) == "" {
			blocks, fence = append(blocks, strings.Join(current, "\n")), ""
			continue
		}
		current = append(current, line)
	}
	if fence != "" && len(current) > 0 {
		blocks = append(blocks, strings.Join(current, "\n"))
	}
	return blocks
}

// chatCopyPickerChoices lists the last answer's code blocks by their first
// line, for /copy code to copy the one chosen.
func chatCopyPickerChoices(u *chatUI, selected int) []chatCompletionChoice {
	choices := []chatCompletionChoice{{Value: "Copy a code block", Description: "from the last answer · Esc closes"}}
	for index, block := range u.copyBlocks {
		first, _, _ := strings.Cut(strings.TrimSpace(block), "\n")
		lines := strings.Count(strings.TrimRight(block, "\n"), "\n") + 1
		choices = append(choices, chatCompletionChoice{Value: compactChatSessionText(first, 60), Description: chatCount(lines, "line"),
			Selected: index == selected, Index: index, Total: len(u.copyBlocks)})
	}
	return choices
}
