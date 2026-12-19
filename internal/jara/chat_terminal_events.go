package jara

import (
	"strings"
	"time"

	"github.com/rivo/uniseg"
)

// Events, such as the conversation moving to another machine or the
// connection dropping, show as a divider across the transcript:
// "──── moved to jellyfish · 18:49 ────", with any detail centered below.
// A reconnect keeps the transcript on screen, dimmed as stale, until the
// resumed history replaces it, so the screen never flashes empty.

// Event kinds: a move stands out in the accent color; others are muted.
const (
	chatEventNote = "event"
	chatEventMove = "event-move"
)

// WriteChatEvent adds a divider labeled label, stamped with at, and detail
// below it.
func (o *chatTerminalOutput) WriteChatEvent(kind, label, detail string, at time.Time) {
	label = chatText(strings.TrimSpace(label))
	if label == "" {
		return
	}
	if !at.IsZero() {
		label += " · " + chatMessageTimestamp(at)
	}
	entry := &chatTerminalEntry{role: "event", agent: kind, at: at}
	o.entries = append(o.entries, entry)
	o.appendTo(entry, label+"\n"+chatText(strings.TrimSpace(detail)))
}

// chatEventLines lays an event out in width cells: the divider, then the
// detail wrapped and centered.
func chatEventLines(entry *chatTerminalEntry, width int) []chatViewLine {
	label, detail, _ := strings.Cut(entry.text.String(), "\n")
	label = fitChatView(label, max(1, width-10))
	rule := max(0, width-uniseg.StringWidth(label)-2)
	text := strings.Repeat("─", rule/2) + " " + label + " " + strings.Repeat("─", rule-rule/2)
	kind := entry.agent
	if kind != chatEventMove {
		kind = chatEventNote
	}
	lines := []chatViewLine{{text: text, kind: kind, role: "event"}}
	if detail = strings.TrimSpace(detail); detail != "" {
		for _, part := range wrapChatWords(detail, max(1, width-4), max(1, width-4)) {
			lines = append(lines, chatViewLine{text: centerChatViewText(part, width), kind: chatEventNote, role: "event"})
		}
	}
	return lines
}

// MarkChatStale marks the transcript shown as from before a reconnect: it
// stays, dimmed, until DropStaleChat replaces it with the resumed history.
func (o *chatTerminalOutput) MarkChatStale() {
	o.staleEntries = len(o.entries)
	o.viewDirty = true
}

// DropStaleChat removes the entries MarkChatStale marked, keeping any that
// arrived since.
func (o *chatTerminalOutput) DropStaleChat() {
	if o.staleEntries == 0 {
		return
	}
	for _, entry := range o.entries[:o.staleEntries] {
		o.bytes -= entry.bytes
	}
	o.entries = append([]*chatTerminalEntry(nil), o.entries[o.staleEntries:]...)
	o.staleEntries, o.trimmed = 0, false
	o.viewLines, o.viewStarts, o.viewDirty = nil, nil, true
}

// staleRows counts the transcript rows of the stale entries, as last laid
// out.
func (o *chatTerminalOutput) staleRows() int {
	if o.staleEntries == 0 {
		return 0
	}
	if o.staleEntries < len(o.viewStarts) {
		return o.viewStarts[o.staleEntries]
	}
	return len(o.viewLines)
}

// printEvent adds an event divider to the transcript, or a plain line where
// output is not the interactive window.
func (u *chatUI) printEvent(kind, label, detail string) {
	if writer, ok := u.out.(interface {
		WriteChatEvent(string, string, string, time.Time)
	}); ok {
		writer.WriteChatEvent(kind, label, detail, time.Now())
		return
	}
	text := label + "."
	if detail != "" {
		text += " " + detail
	}
	u.printRole("system", text+"\n")
}

// replaceStaleTranscript drops the transcript kept through a reconnect, just
// before the resumed history is written in its place.
func (u *chatUI) replaceStaleTranscript() {
	if writer, ok := u.out.(interface{ DropStaleChat() }); ok {
		writer.DropStaleChat()
	}
}

// chatLinkState is the connection state the header shows.
func (u *chatUI) chatLinkState() string {
	switch {
	case u.chatOffline() && u.reconnectFailures > 0:
		return chatLinkOffline
	case u.chatOffline():
		return chatLinkReconnecting
	case !u.connected:
		return chatLinkConnecting
	}
	return chatLinkConnected
}
