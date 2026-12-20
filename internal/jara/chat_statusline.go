package jara

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"krystof.liskovec/jara/internal/fsutil"
)

// The bottom bar below the input box shows what the user chose with
// /statusline, like Codex's: each item can be turned off. The choice is
// this device's, kept in statusline.json; items it does not name show, so
// an item added later appears until turned off.

// chatStatusItem is one item the bottom bar can show.
type chatStatusItem struct {
	key, name, description string
}

var chatStatusItems = []chatStatusItem{
	{"model", "Model", "the model running the conversation; tap or F2 to change"},
	{"reasoning", "Reasoning", "the reasoning effort; tap or F3 to change"},
	{"context", "Context", "how full the model's context window is"},
	{"auto", "Auto mode", "whether approvals ask you; Shift+Tab toggles"},
	{"machine", "Machine", "where the conversation runs, on short screens"},
	{"changes", "Changes", "the files changed, while the pane is closed; F4 opens it"},
	{"keys", "Key hints", "reminders such as / commands and F1 help"},
	{"labels", "Key labels", "the keys beside the controls, such as (F2/F3)"},
	{"project", "Project", "the row above the input: folder and branch"},
	{"git", "Git changes", "in the project row: files changed in the working tree, lines added and removed"},
}

// chatStatusHidden is the set of hidden items as a bitmask, in
// chatStatusItems order, so it can key the painted controls.
type chatStatusHidden uint16

func (h chatStatusHidden) shows(key string) bool {
	index := slices.IndexFunc(chatStatusItems, func(item chatStatusItem) bool { return item.key == key })
	return index < 0 || h&(1<<index) == 0
}

func (h chatStatusHidden) toggle(index int) chatStatusHidden { return h ^ (1 << index) }

func chatStatusLinePath() string { return filepath.Join(fsutil.DataRoot(), "statusline.json") }

type chatStatusLineFile struct {
	Hidden []string `json:"hidden"`
}

// loadChatStatusLine reads the hidden items; a missing or unreadable file
// shows everything.
func loadChatStatusLine() chatStatusHidden {
	data, err := os.ReadFile(chatStatusLinePath())
	if err != nil {
		return 0
	}
	var file chatStatusLineFile
	if json.Unmarshal(data, &file) != nil {
		return 0
	}
	var hidden chatStatusHidden
	for index, item := range chatStatusItems {
		if slices.Contains(file.Hidden, item.key) {
			hidden |= 1 << index
		}
	}
	return hidden
}

func saveChatStatusLine(hidden chatStatusHidden) error {
	file := chatStatusLineFile{Hidden: []string{}}
	for index, item := range chatStatusItems {
		if hidden&(1<<index) != 0 {
			file.Hidden = append(file.Hidden, item.key)
		}
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(chatStatusLinePath()), 0700); err != nil {
		return err
	}
	return fsutil.ReplaceFile(chatStatusLinePath(), append(data, '\n'))
}

// runChatStatusLineCommand opens the picker, or sets the shown items from
// a list such as "/statusline model,context,auto"; "all" shows everything.
func (u *chatUI) runChatStatusLineCommand(args string) error {
	args = strings.TrimSpace(args)
	if args == "" {
		if chatUIIsInteractive(u) {
			u.pickerRequested = "statusline"
			return nil
		}
		u.printRole("system", u.statusLineSummary())
		return nil
	}
	var hidden chatStatusHidden
	if !strings.EqualFold(args, "all") {
		wanted := strings.FieldsFunc(strings.ToLower(args), func(r rune) bool { return r == ',' || r == ' ' })
		for _, key := range wanted {
			if !slices.ContainsFunc(chatStatusItems, func(item chatStatusItem) bool { return item.key == key }) {
				u.printRole("system", fmt.Sprintf("Unknown item %q.\n%s", key, u.statusLineSummary()))
				return nil
			}
		}
		for index, item := range chatStatusItems {
			if !slices.Contains(wanted, item.key) {
				hidden |= 1 << index
			}
		}
	}
	return u.setStatusLine(hidden)
}

func (u *chatUI) setStatusLine(hidden chatStatusHidden) error {
	if err := saveChatStatusLine(hidden); err != nil {
		return fmt.Errorf("could not save the bottom bar: %w", err)
	}
	u.statusHidden = hidden
	return nil
}

// statusLineSummary lists the items and which show.
func (u *chatUI) statusLineSummary() string {
	var b strings.Builder
	b.WriteString("Bottom bar items (/statusline opens the menu, or /statusline model,context,… or all):\n")
	for _, item := range chatStatusItems {
		mark := "[ ]"
		if u.statusHidden.shows(item.key) {
			mark = "[x]"
		}
		fmt.Fprintf(&b, "  %s %-10s %s\n", mark, item.key, item.description)
	}
	return b.String()
}

// chatStatusLinePickerChoices lists the items with their state; choosing
// one toggles it and keeps the menu open.
func chatStatusLinePickerChoices(u *chatUI, selected int) []chatCompletionChoice {
	choices := []chatCompletionChoice{{Value: "Bottom bar", Description: "Enter toggles · Esc closes"}}
	for index, item := range chatStatusItems {
		mark := "[ ] "
		if u.statusHidden.shows(item.key) {
			mark = "[x] "
		}
		choices = append(choices, chatCompletionChoice{Value: mark + item.name, Description: item.description,
			Selected: index == selected, Index: index, Total: len(chatStatusItems)})
	}
	return choices
}

func (u *chatUI) toggleStatusLineItem(index int) error {
	if index < 0 || index >= len(chatStatusItems) {
		return nil
	}
	return u.setStatusLine(u.statusHidden.toggle(index))
}
