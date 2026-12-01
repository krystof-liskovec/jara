package jara

import (
	"errors"
	"io"
)

// newConversationRows offers a new conversation at the top of a project, so
// starting one never needs paging past its history. It starts on the default
// provider (Codex or Claude Code); /model switches inside it.
func newConversationRows(p conversationProject) []menuItem {
	if !p.Workspace.Ready {
		return []menuItem{}
	}
	return []menuItem{{Title: "New conversation", Detail: "Default provider; /model switches", Workspace: p.Workspace.ID, Kind: "new"}}
}

// chooseNewConversation is the Projects menu's shortcut: pick a project the
// host has files for.
func chooseNewConversation(projects []conversationProject) (menuItem, error) {
	var ready []conversationProject
	rows := []menuItem{}
	for _, p := range projects {
		if p.Workspace.Ready {
			ready = append(ready, p)
			rows = append(rows, menuItem{Title: projectName(p), Detail: projectDetail(p), Kind: "project"})
		}
	}
	if len(ready) == 0 {
		return menuItem{}, showMenuNotice("New conversation",
			"No project is ready on this host",
			"Attach a folder from a computer: jara --remote NAME")
	}
	for {
		n, err := selectMenu("New conversation in…", rows)
		if err != nil {
			return menuItem{}, err
		}
		agents := newConversationRows(ready[n])
		if len(agents) == 1 {
			return agents[0], nil
		}
		i, err := selectMenu(projectName(ready[n])+" · agent", agents)
		if errors.Is(err, io.EOF) {
			continue
		}
		if err != nil {
			return menuItem{}, err
		}
		return agents[i], nil
	}
}

// showMenuNotice shows a short message as a menu, which any key leaves.
func showMenuNotice(title string, lines ...string) error {
	rows := make([]menuItem, len(lines))
	for i, line := range lines {
		rows[i] = menuItem{Title: line, Kind: "notice"}
	}
	_, err := selectMenu(title, rows)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
