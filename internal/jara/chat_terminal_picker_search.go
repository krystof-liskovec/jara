package jara

import (
	"slices"
	"strconv"
	"strings"
	"unicode"

	"krystof.liskovec/jara/internal/tui"
)

// The pickers above the input box search as Jara's other menus do: typing
// filters the rows, matched as tui.Matches matches them, and while no search
// is active 1–9 choose the numbered rows, quick on a phone keyboard.

// choices lists the rows the open picker shows: every row numbered, or the
// ones a search matches.
func (p *chatTerminalPicker) choices(u *chatUI) []chatCompletionChoice {
	all := p.listChoices(u)
	if p.filter == "" {
		return numberChatPickerChoices(all)
	}
	shown := make([]chatCompletionChoice, 0, len(all))
	matched := false
	for _, choice := range all {
		switch {
		case choice.Pinned:
		case choice.Total == 0:
			if len(shown) == 0 { // the heading shows what is searched
				choice.Description = "search: " + p.filter
			}
		case !tui.Matches(choice.Value+" "+choice.Description+" "+choice.Search, p.filter):
			continue
		default:
			matched = true
		}
		shown = append(shown, choice)
	}
	if !matched {
		shown = slices.DeleteFunc(shown, func(choice chatCompletionChoice) bool { return choice.Pinned })
		shown = append(shown, chatCompletionChoice{Value: "Nothing matches", Description: "Esc clears the search"})
	}
	return shown
}

// numberChatPickerChoices numbers the first nine choices, the ones digits
// choose; rows that carry their number already keep it.
func numberChatPickerChoices(choices []chatCompletionChoice) []chatCompletionChoice {
	number := 0
	for index := range choices {
		choice := &choices[index]
		if choice.Total == 0 {
			continue
		}
		if number++; number > 9 {
			break
		}
		if prefix := strconv.Itoa(number) + ". "; !strings.HasPrefix(choice.Value, prefix) {
			choice.Value = prefix + choice.Value
		}
	}
	return choices
}

// chatPickerShown lists the picker indexes of the choices shown, in order.
func chatPickerShown(choices []chatCompletionChoice) []int {
	var shown []int
	for _, choice := range choices {
		if choice.Total > 0 {
			shown = append(shown, choice.Index)
		}
	}
	return shown
}

// searchKey applies a typed key to the picker: a digit picks a numbered row
// (reported as pick), other text extends the search and Backspace shortens
// it. It reports whether it used the key.
func (p *chatTerminalPicker) searchKey(u *chatUI, input chatEditorInput) (used, pick bool) {
	switch input.Key {
	case chatEditorBackspace:
		runes := []rune(p.filter)
		if len(runes) == 0 {
			return false, false
		}
		p.setFilter(u, string(runes[:len(runes)-1]))
		return true, false
	case chatEditorText:
	default:
		return false, false
	}
	text := input.Text
	if text == "" || strings.IndexFunc(text, unicode.IsControl) >= 0 {
		return false, false
	}
	if digit := text[0] - '0'; p.filter == "" && len(text) == 1 && digit >= 1 && digit <= 9 {
		if shown := chatPickerShown(p.choices(u)); int(digit) <= len(shown) {
			p.selected = shown[digit-1]
			return true, true
		}
		return true, false
	}
	if p.filter == "" && strings.TrimSpace(text) == "" {
		return true, false // a search does not start with a space
	}
	p.setFilter(u, p.filter+text)
	return true, false
}

// setFilter searches for filter, selecting the first row it matches.
func (p *chatTerminalPicker) setFilter(u *chatUI, filter string) {
	p.filter = filter
	if shown := chatPickerShown(p.choices(u)); len(shown) > 0 {
		p.selected = shown[0]
	}
}
