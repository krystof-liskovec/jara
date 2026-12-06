package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
)

type conversationProject struct {
	HistoryError error
	Label        string
	Workspace    Workspace
	Path         string
	Threads      []Conversation
	Terminals    []Session
	Recent       int64
}

func readBrowserWorkspaces() ([]Workspace, error) {
	files, err := filepath.Glob(filepath.Join(fsutil.DataRoot(), "workspaces", "*.json"))
	if err != nil {
		return nil, err
	}
	var workspaces []Workspace
	for _, file := range files {
		b, e := os.ReadFile(file)
		if e != nil {
			return nil, e
		}
		var w Workspace
		if e = json.Unmarshal(b, &w); e != nil {
			return nil, e
		}
		if w.Ready && w.URL != "" {
			w.Branch, _ = gitOutput(w.Path, "symbolic-ref", "--short", "-q", "HEAD")
		}
		workspaces = append(workspaces, w)
	}
	return workspaces, nil
}

func conversationProjects(workspaces []Workspace, threads []Conversation, terminals []Session) []conversationProject {
	projects := make([]conversationProject, 0, len(workspaces))
	byPath := map[string]int{}
	for _, w := range workspaces {
		byPath[filepath.Clean(w.Path)] = len(projects)
		projects = append(projects, conversationProject{Workspace: w, Path: w.Path})
	}
	for _, c := range threads {
		path := ""
		if c.CWD != "" {
			path = filepath.Clean(c.CWD)
		}
		index, ok := byPath[path]
		if !ok {
			best := 0
			for i, p := range projects {
				if p.Path != "" && strings.HasPrefix(path, filepath.Clean(p.Path)+string(os.PathSeparator)) && len(p.Path) > best {
					index, ok, best = i, true, len(p.Path)
				}
			}
		}
		if !ok {
			index = len(projects)
			byPath[path] = index
			projects = append(projects, conversationProject{Path: path})
		}
		p := &projects[index]
		p.Threads = append(p.Threads, c)
		p.Recent = max(p.Recent, c.Updated, c.Created)
	}
	for _, s := range terminals {
		for i := range projects {
			if s.Workspace != "" && projects[i].Workspace.ID == s.Workspace {
				projects[i].Terminals = append(projects[i].Terminals, s)
				break
			}
		}
	}
	for i := range projects {
		sort.SliceStable(projects[i].Threads, func(a, b int) bool {
			return max(projects[i].Threads[a].Updated, projects[i].Threads[a].Created) > max(projects[i].Threads[b].Updated, projects[i].Threads[b].Created)
		})
	}
	labelDuplicateProjects(projects)
	sort.SliceStable(projects, func(i, j int) bool {
		if projects[i].Recent != projects[j].Recent {
			return projects[i].Recent > projects[j].Recent
		}
		return projectName(projects[i]) < projectName(projects[j])
	})
	return projects
}
func projectName(p conversationProject) string {
	if p.Label != "" {
		return p.Label
	}
	return projectBaseName(p)
}

func projectBaseName(p conversationProject) string {
	if _, name, _, _, ok := workspaceOriginParts(p.Workspace.URL); ok {
		return name
	}
	if p.Workspace.Name != "" && !isGeneratedWorkspaceID(p.Workspace.Name) {
		return p.Workspace.Name
	}
	if p.Path == "" {
		return "Other conversations"
	}
	return filepath.Base(p.Path)
}
func projectDetail(p conversationProject) string {
	detail := fmt.Sprintf("%d chats", len(p.Threads))
	if p.HistoryError != nil {
		if len(p.Threads) == 0 {
			detail = "History unavailable"
		} else {
			detail = fmt.Sprintf("%d+ chats · history incomplete", len(p.Threads))
		}
	}
	if p.Workspace.Branch != "" {
		detail = p.Workspace.Branch + " · " + detail
	}
	if p.Workspace.ID != "" && !p.Workspace.Ready {
		detail += " · setup needed"
	}
	if _, _, host, owner, ok := workspaceOriginParts(p.Workspace.URL); ok {
		detail += " · " + owner + "@" + host
	}
	if p.Workspace.SourcePath != "" {
		detail += " · " + p.Workspace.SourcePath
	}
	return detail
}

// browseProjects opens the launcher on a terminal, or plain menus without one.
// browseProjects shows the launcher, with notice above it when not empty,
// or the line-based menus without a terminal.
func browseProjects(notice string) (menuItem, error) {
	if menuTerminal() {
		return browseProjectLauncher(notice)
	}
	return browseProjectMenus()
}

// Each level has one job: choose a project, then a conversation.
// Starting something new comes first, since a phone keyboard makes search slow.
func browseProjectMenus() (menuItem, error) {
	selectedWorkspace, selectedPath, selected := "", "", 0
	for {
		data, err := loadProjectBrowser()
		if err != nil {
			return menuItem{}, err
		}
		projects := data.Projects
		items := []menuItem{{Title: "New conversation", Detail: "Start one in a project", Kind: "new-conversation"}}
		for _, p := range projects {
			items = append(items, menuItem{Title: projectName(p), Detail: projectDetail(p), Kind: "project"})
		}
		if devices := onlineDeviceNames(); len(devices) > 0 {
			items = append(items, menuItem{Title: "Devices", Detail: strings.Join(devices, ", "), Kind: "devices"})
		}
		if hosts := otherNetworkHosts(); len(hosts) > 0 {
			names := make([]string, len(hosts))
			for i, h := range hosts {
				names[i] = h.Name
			}
			items = append(items, menuItem{Title: "Other hosts", Detail: strings.Join(names, ", "), Kind: "hosts"})
		}
		items = append(items, blankProjectEntry, browseRepositoriesEntry, menuItem{Title: "Diagnostics", Detail: "Host health", Kind: "diagnostics"}, menuItem{Title: "Refresh projects", Detail: "Reload conversations", Kind: "refresh"})
		if selectedWorkspace != "" || selectedPath != "" {
			selected = 1 + projectBrowserSelection(projects, selectedWorkspace, selectedPath)
		}
		n, e := selectMenuAt("Projects", items, selected)
		if e != nil {
			return menuItem{}, e
		}
		selectedWorkspace, selectedPath, selected = "", "", n
		var chosen menuItem
		switch items[n].Kind {
		case "refresh":
			continue
		case "diagnostics":
			e = showHostDiagnostics()
		case blankProjectEntry.Kind:
			chosen, e = newBlankProjectFromBrowser()
		case browseRepositoriesEntry.Kind:
			chosen, e = browseHostRepositories()
		case "new-conversation":
			chosen, e = chooseNewConversation(projects)
		case "devices":
			chosen, e = browseDevices()
		case "hosts":
			chosen, e = browseNetworkHosts()
		case "project":
			p := projects[n-1]
			selectedWorkspace, selectedPath = p.Workspace.ID, p.Path
			chosen, e = browseProject(p)
		}
		if errors.Is(e, io.EOF) || e == nil && chosen.Kind == "" {
			continue
		}
		return chosen, e
	}
}

func browseProject(p conversationProject) (menuItem, error) {
	rows := newConversationRows(p)
	rows = append(rows, projectConversationRows(p, readProjectRunner(p.Workspace.ID))...)
	rows = append(rows, deleteProjectRow(p)...)
	rows = append(rows, menuItem{Title: "Back to projects", Kind: "back"})
	i, e := selectMenu(projectName(p), rows)
	if e != nil {
		return menuItem{}, e
	}
	switch rows[i].Kind {
	case "back":
		return menuItem{}, io.EOF
	case deleteProjectKind:
		if e = deleteProjectFromMenu(p); e != nil {
			return menuItem{}, e
		}
		return menuItem{}, io.EOF
	}
	return rows[i], nil
}

func conversationAge(at int64) string {
	if at == 0 {
		return "saved"
	}
	age := time.Since(time.Unix(at, 0))
	if age < time.Hour {
		return "recent"
	}
	if age < 24*time.Hour {
		return fmt.Sprintf("%dh", int(age.Hours()))
	}
	return fmt.Sprintf("%dd", int(age.Hours()/24))
}
