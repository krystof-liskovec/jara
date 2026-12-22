package controlplane

import (
	"errors"
	"io"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/tui"
)

// searchResult is where the launcher goes after a search: back to it,
// perhaps at a conversation's row, or into the conversation it opened.
type searchResult struct {
	notice          string
	side, row       int
	focus, selected bool // selected: side and row name the found conversation
}

// searchConversations searches every conversation for query, lists what it
// found and opens the one chosen: at once when it needs no answer, or by
// selecting its row so Enter asks where to start its workspace.
func searchConversations(b LauncherBackend, d launcherData, l tui.Launcher, actions [][][]LauncherAction, query string) (searchResult, error) {
	a, err := b.ask("Searching every conversation", AdminRequest{Command: "search", Value: query})
	if errors.Is(err, tui.ErrLeft) {
		return searchResult{}, nil
	}
	if errors.Is(err, tui.ErrQuit) {
		return searchResult{}, err
	}
	if err != nil {
		return searchResult{notice: err.Error()}, nil
	}
	names := map[string]string{}
	for _, ws := range d.Workspaces {
		names[ws.ID] = ws.Name
	}
	now := time.Now()
	type found struct{ workspace, conversation string }
	var items []tui.Item
	var hits []found
	for _, h := range a.Hits {
		name := names[h.Workspace]
		if name == "" {
			continue
		}
		title := strings.Join(strings.Fields(h.Title), " ")
		if title == "" {
			title = "Untitled conversation"
		}
		// The snippet right after the workspace, so a phone's narrow line
		// still shows the match; the age only when the title matched.
		detail := name + " · " + age(h.UpdatedAt, now)
		if h.Snippet != "" {
			detail = name + " · " + h.Snippet
		}
		items = append(items, tui.Item{Icon: "·", Title: title, Detail: detail})
		hits = append(hits, found{name, h.ID})
	}
	if len(items) == 0 {
		return searchResult{notice: "No conversation mentions “" + query + "”."}, nil
	}
	chosen, err := tui.Pick("Conversations with “"+query+"”", items, 0, tui.Options{})
	if errors.Is(err, io.EOF) {
		return searchResult{}, nil
	}
	if err != nil {
		return searchResult{}, err
	}
	hit := hits[chosen]
	for p, project := range l.Projects {
		if project.Section != "" || project.Title != hit.workspace {
			continue
		}
		for r, acts := range actions[p] {
			if len(acts) == 0 || acts[0].Conversation != hit.conversation || acts[0].Kind != "open" {
				continue
			}
			if len(acts) > 1 {
				return searchResult{notice: hit.workspace + " is not running: Enter asks where to start it.",
					side: p, row: r, focus: true, selected: true}, nil
			}
			notice, err := acts[0].Do(b)
			return searchResult{notice: notice, side: p, row: r, focus: true, selected: true}, err
		}
	}
	return searchResult{notice: "That conversation is gone."}, nil
}
