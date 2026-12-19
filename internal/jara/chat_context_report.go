package jara

import (
	"encoding/json"
	"fmt"
	"strings"

	"krystof.liskovec/jara/internal/protocol"
)

// /context says what fills the context window, as far as the agent reports
// it: per model call, the prompt (input, part of it from the prompt cache)
// and the answer (output, part of it reasoning). Neither agent reports how
// the prompt splits into system prompt, tools, files and messages.

// chatCompactSuggestPercent is how full the window is when /context
// suggests /compact.
const chatCompactSuggestPercent = 70

type chatTokenCounts struct {
	Total     int64 `json:"totalTokens"`
	Input     int64 `json:"inputTokens"`
	Cached    int64 `json:"cachedInputTokens"`
	Output    int64 `json:"outputTokens"`
	Reasoning int64 `json:"reasoningOutputTokens"`
}

type chatTokenBreakdown struct {
	last, total chatTokenCounts
	reported    bool // the agent sent a breakdown, not only a total
}

// acceptChatTokenBreakdown keeps the parts of a token usage update.
func (u *chatUI) acceptChatTokenBreakdown(params json.RawMessage) {
	var update struct {
		ThreadID   string `json:"threadId"`
		TokenUsage struct {
			Last  chatTokenCounts `json:"last"`
			Total chatTokenCounts `json:"total"`
		} `json:"tokenUsage"`
	}
	if json.Unmarshal(params, &update) != nil || update.ThreadID != "" && update.ThreadID != u.thread {
		return
	}
	last := update.TokenUsage.Last
	u.tokens = chatTokenBreakdown{last: last, total: update.TokenUsage.Total, reported: last.Input > 0 || last.Output > 0}
}

func (u *chatUI) contextReport() string {
	agent := u.conversationAgent()
	var b strings.Builder
	b.WriteString("Context window · " + protocol.AgentDisplayName(agent))
	if model := chatText(u.effectiveModel); model != "" {
		b.WriteString(" · " + model)
	}
	b.WriteString("\n")
	usage := u.contextUsage
	if usage.used <= 0 {
		b.WriteString("  Not reported yet: the agent reports it after its first model call.\n")
		return b.String()
	}
	percent := -1
	if usage.window > 0 {
		percent = int(usage.used * 100 / usage.window)
		fmt.Fprintf(&b, "  Used      %s of %s tokens · %d%% used, %s\n  %s\n", chatTokenCount(usage.used), chatTokenCount(usage.window),
			percent, u.contextControlLabel(), chatContextBar(percent, 30))
	} else {
		fmt.Fprintf(&b, "  Used      %s tokens; the window's size is not reported\n", chatTokenCount(usage.used))
	}
	t := u.tokens
	if t.reported {
		last := t.last
		b.WriteString("  The latest model call:\n")
		fmt.Fprintf(&b, "    Prompt     %8s  the conversation, instructions and tools sent to the model\n", chatTokenCount(last.Input))
		if last.Input > 0 {
			fmt.Fprintf(&b, "    · cached   %8s  %d%% reused from the prompt cache\n", chatTokenCount(last.Cached), last.Cached*100/last.Input)
		}
		fmt.Fprintf(&b, "    Answer     %8s  what the model wrote\n", chatTokenCount(last.Output))
		if agent == protocol.AgentClaude {
			b.WriteString("    · reasoning    not reported apart from the answer\n")
		} else {
			fmt.Fprintf(&b, "    · reasoning%8s\n", chatTokenCount(last.Reasoning))
		}
		if total := t.total; agent != protocol.AgentClaude && total.Total > last.Total {
			fmt.Fprintf(&b, "  All calls in this conversation: %s tokens (%s prompt, %s of it cached; %s answer)\n",
				chatTokenCount(total.Total), chatTokenCount(total.Input), chatTokenCount(total.Cached), chatTokenCount(total.Output))
		}
	}
	b.WriteString("  Unknown: how the prompt splits into system prompt, tools, files read and messages; the agents do not report it.\n")
	switch {
	case percent >= chatCompactSuggestPercent:
		b.WriteString("  The window is filling up: /compact summarizes the conversation to free it; /clear starts over.\n")
	case percent >= 0:
		b.WriteString("  /compact frees the window when it fills up.\n")
	}
	return b.String()
}

// chatContextBar draws percent of width cells as a meter.
func chatContextBar(percent, width int) string {
	filled := min(width, max(0, percent*width/100))
	return "[" + strings.Repeat("█", filled) + strings.Repeat("░", width-filled) + "]"
}
