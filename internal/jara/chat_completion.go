package jara

import (
	"slices"
	"strconv"
	"strings"
)

type chatCompletionOption struct {
	Value       string
	Description string
}

type chatCompletionContext struct {
	Models    []chatCompletionOption
	Reasoning []chatCompletionOption
	Sessions  []chatCompletionOption
	Files     []chatCompletionOption // @file matches
	// The folder an @query browses, once listed, and its entries.
	Folder        string
	FolderListed  bool
	FolderEntries []chatCompletionOption
	Commands      []chatCommandCompletion // custom commands
}

type chatEditorCandidate struct {
	choice      chatCompletionChoice
	start, end  int
	replacement string
	append      string
	keepOpen    bool // completions continue after applying it (a folder)
}

type chatCommandCompletion struct {
	name        string
	description string
	arguments   bool
}

// chatCommandCompletions are the built-in commands, as /help lists them.
var chatCommandCompletions = builtinChatCommandCompletions()

func builtinChatCommandCompletions() []chatCommandCompletion {
	var completions []chatCommandCompletion
	for _, section := range chatHelpSections {
		for _, entry := range section.entries {
			if strings.HasPrefix(entry.command, "/") && !chatLineModeCommands[entry.command] {
				completions = append(completions, chatCommandCompletion{name: entry.command, description: entry.about, arguments: entry.args != ""})
			}
		}
	}
	return completions
}

func chatCompletionContextFromUI(u *chatUI) chatCompletionContext {
	var context chatCompletionContext
	if u == nil {
		return context
	}
	context.Files = chatMentionOptions(u.mentions)
	if key := u.mentions.folderKey; key != "" && key == u.mentions.folderRequested {
		_, folder, _ := strings.Cut(key, "\x00")
		context.Folder, context.FolderListed, context.FolderEntries = folder, true, u.mentions.entries
	}
	context.Commands = u.customCommandCompletions()
	if u.models != nil && u.models.complete {
		for _, model := range u.models.models {
			id := model.Model
			if id == "" {
				id = model.ID
			}
			if id == "" {
				continue
			}
			label := model.DisplayName
			if label == "" {
				label = id
			}
			context.Models = append(context.Models, chatCompletionOption{Value: id, Description: label})
		}
		if model := u.reasoningModel(); model != nil {
			for _, option := range model.SupportedReasoningEfforts {
				context.Reasoning = append(context.Reasoning, chatCompletionOption(option))
			}
		}
	}
	if u.sessions != nil && u.sessions.complete {
		for index, session := range u.sessions.matches {
			title := session.Name
			if strings.TrimSpace(title) == "" {
				title = session.Preview
			}
			if strings.TrimSpace(title) == "" {
				title = session.ID
			}
			context.Sessions = append(context.Sessions, chatCompletionOption{
				Value:       strconv.Itoa(index + 1),
				Description: compactChatSessionText(title, chatSessionTitleRunes),
			})
		}
	}
	return context
}

func chatCompletionCandidates(text string, cursor int, context chatCompletionContext) []chatEditorCandidate {
	if start, query, ok := chatMentionToken(text, cursor); ok {
		return chatMentionCandidates(text, start, cursor, query, context)
	}
	if cursor != len(text) || text == "" || !strings.HasPrefix(text, "/") || strings.HasPrefix(text, "//") || strings.ContainsAny(text, "\r\n") {
		return nil
	}
	lower := strings.ToLower(text)
	if strings.ContainsRune(text, ' ') {
		return argumentCompletions(text, context)
	}
	commands := append(slices.Clip(chatCommandCompletions), context.Commands...)
	for _, command := range commands {
		// An exact, unambiguous command is already complete; closing the menu
		// leaves it submission-ready rather than forcing a second Enter.
		if strings.EqualFold(command.name, text) && !hasLongerCommandPrefix(command.name, commands) {
			return nil
		}
	}
	type scored struct {
		candidate chatEditorCandidate
		score     int
	}
	var matches []scored
	query := strings.TrimPrefix(lower, "/")
	for _, command := range commands {
		score := chatFuzzyScore(strings.TrimPrefix(command.name, "/"), query)
		if score == 0 {
			continue
		}
		appendText := ""
		if command.arguments {
			appendText = " "
		}
		matches = append(matches, scored{score: score, candidate: chatEditorCandidate{
			choice:      chatCompletionChoice{Value: command.name, Description: command.description},
			start:       0,
			end:         len(text),
			replacement: command.name,
			append:      appendText,
		}})
	}
	// The best matches first; equal ones keep the /help order.
	slices.SortStableFunc(matches, func(a, b scored) int { return b.score - a.score })
	candidates := make([]chatEditorCandidate, len(matches))
	for index, match := range matches {
		candidates[index] = match.candidate
	}
	return candidates
}

// chatCommandCount is how many commands the slash menu searches: the
// built-in ones and the custom prompt files.
func chatCommandCount(context chatCompletionContext) int {
	return len(chatCommandCompletions) + len(context.Commands)
}

// hasLongerCommandPrefix reports whether another of commands, built-in or
// custom, starts with name, such as /models for /model: the menu then stays
// open on an exact name.
func hasLongerCommandPrefix(name string, commands []chatCommandCompletion) bool {
	for _, command := range commands {
		if len(command.name) > len(name) && strings.HasPrefix(command.name, name) {
			return true
		}
	}
	return false
}

func argumentCompletions(text string, context chatCompletionContext) []chatEditorCandidate {
	for _, command := range chatCommandCompletions {
		if !command.arguments {
			continue
		}
		space := len(command.name)
		if len(text) <= space || !strings.EqualFold(text[:space], command.name) || text[space] != ' ' {
			continue
		}
		start := space + 1
		prefix := text[start:]
		if strings.ContainsRune(prefix, ' ') {
			return nil
		}
		choices := argumentOptions(command.name, context)
		var candidates []chatEditorCandidate
		for _, option := range choices {
			if !strings.HasPrefix(strings.ToLower(option.Value), strings.ToLower(prefix)) &&
				!strings.HasPrefix(strings.ToLower(option.Description), strings.ToLower(prefix)) {
				continue
			}
			candidates = append(candidates, chatEditorCandidate{
				choice: chatCompletionChoice{
					Value:       strings.TrimSuffix(command.name, " ") + " " + option.Value,
					Description: option.Description,
				},
				start:       0,
				end:         len(text),
				replacement: command.name + " " + option.Value,
			})
		}
		// What is typed in full comes first, so Enter sends it.
		slices.SortStableFunc(candidates, func(a, b chatEditorCandidate) int {
			exact := func(c chatEditorCandidate) int {
				if strings.EqualFold(c.replacement, text) {
					return 0
				}
				return 1
			}
			return exact(a) - exact(b)
		})
		return candidates
	}
	return nil
}

func argumentOptions(command string, context chatCompletionContext) []chatCompletionOption {
	switch command {
	case "/model", "/default":
		return context.Models
	case "/fallback":
		return append(slices.Clip(context.Models), chatCompletionOption{Value: "off", Description: "Wait for the reset instead"})
	case "/resume":
		return context.Sessions
	case "/reasoning":
		return context.Reasoning
	default:
		return nil
	}
}
