package protocol

import (
	"encoding/json"
	"strings"
)

// Claude Code models appear in the conversation UI's model list with a
// "claude/" prefix, which also tells the router which agent serves them.
const ClaudeModelPrefix = "claude/"

// ClaudeBaseModel is the Claude model Jara uses when neither Jara nor Claude
// Code's settings name one.
const ClaudeBaseModel = ClaudeModelPrefix + "opus"

// LegacyClaudeDefaultModel was a list entry that left the model to Claude
// Code's settings; conversations and preferences that saved it resolve to a
// named model instead.
const LegacyClaudeDefaultModel = ClaudeModelPrefix + "default"

var claudeModelAliases = []struct{ alias, name string }{
	{"opus", "Claude Opus"},
	{"sonnet", "Claude Sonnet"},
	{"haiku", "Claude Haiku"},
	{"fable", "Claude Fable"},
}

var ClaudeEfforts = []string{"low", "medium", "high", "xhigh", "max"}

// ClaudeCLIModel converts a UI model ID to Claude Code's --model value; an
// empty or legacy default ID leaves Claude Code's own configuration in charge.
func ClaudeCLIModel(model string) string {
	alias := strings.TrimPrefix(model, ClaudeModelPrefix)
	if alias == "default" || alias == "" || alias == model {
		return ""
	}
	return alias
}

// ClaudeAliases are the names Claude Code has for its current models.
func ClaudeAliases() []string {
	out := make([]string, 0, len(claudeModelAliases))
	for _, alias := range claudeModelAliases {
		out = append(out, alias.alias)
	}
	return out
}

// ClaudeModelEntries lists the aliases, named with the version each stands
// for where versions (alias to model) says so.
func ClaudeModelEntries(versions map[string]string) []CodexModel {
	if !ClaudeAvailable() {
		return nil
	}
	options := make([]ReasoningEffortOption, 0, len(ClaudeEfforts))
	for _, effort := range ClaudeEfforts {
		options = append(options, ReasoningEffortOption{Value: effort, Description: "Claude Code --effort " + effort})
	}
	entries := make([]CodexModel, 0, len(claudeModelAliases))
	for _, alias := range claudeModelAliases {
		id := ClaudeModelPrefix + alias.alias
		name := alias.name
		if version := versions[alias.alias]; version != "" {
			name = ClaudeModelPrettyName(version)
		}
		entries = append(entries, CodexModel{ID: id, Model: id, DisplayName: name,
			DefaultReasoningEffort: "medium", SupportedReasoningEfforts: options})
	}
	return entries
}

// MergeModels shapes a page of Codex's model list for the picker: Codex's
// own entries stay only while Codex is signed in, and Claude entries join
// the final page only while Claude Code is, so an agent without a login
// offers nothing to choose. versions names the Claude entries.
func MergeModels(result json.RawMessage, codex, claude bool, versions map[string]string) json.RawMessage {
	var page map[string]json.RawMessage
	if json.Unmarshal(result, &page) != nil {
		return result
	}
	var data []json.RawMessage
	if codex {
		_ = json.Unmarshal(page["data"], &data)
	}
	var cursor *string
	_ = json.Unmarshal(page["nextCursor"], &cursor)
	if claude && (cursor == nil || *cursor == "") {
		for _, entry := range ClaudeModelEntries(versions) {
			encoded, _ := json.Marshal(entry)
			data = append(data, encoded)
		}
	}
	if data == nil {
		data = []json.RawMessage{}
	}
	page["data"], _ = json.Marshal(data)
	out, err := json.Marshal(page)
	if err != nil {
		return result
	}
	return out
}

// ClaudeModelDisplayName names Claude entries before the model list loads;
// other model IDs are returned unchanged.
func ClaudeModelDisplayName(model string) string {
	for _, alias := range claudeModelAliases {
		if model == ClaudeModelPrefix+alias.alias {
			return alias.name
		}
	}
	return model
}

// ClaudeModelPrettyName turns IDs such as claude-opus-5-5 or
// claude-sonnet-4-5-20250929[1m] into "Claude Opus 5.5".
func ClaudeModelPrettyName(id string) string {
	id = strings.TrimPrefix(strings.TrimSpace(id), "claude-")
	suffix := ""
	if base, found := strings.CutSuffix(id, "[1m]"); found {
		id, suffix = base, " (1M)"
	}
	var words, numbers []string
	for _, part := range strings.Split(id, "-") {
		switch {
		case part == "":
		case strings.Trim(part, "0123456789") != "":
			words = append(words, strings.ToUpper(part[:1])+part[1:])
		case len(part) < 8: // skip date stamps such as 20250929
			numbers = append(numbers, part)
		}
	}
	name := strings.Join(append([]string{"Claude"}, words...), " ")
	if len(numbers) > 0 {
		name += " " + strings.Join(numbers, ".")
	}
	return name + suffix
}
