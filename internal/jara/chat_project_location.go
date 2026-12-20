package jara

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/rivo/uniseg"
	"krystof.liskovec/jara/internal/textutil"
)

const (
	chatProjectLocationMethod  = "jara/project/location"
	chatProjectLocationRefresh = 5 * time.Second
)

type chatProjectLocation struct {
	Path   string `json:"path"`
	Branch string `json:"branch,omitempty"`
	// The working tree against HEAD: files changed, added or removed (new
	// files included), and the lines tracked files gained and lost.
	Git     bool `json:"git,omitempty"`
	Files   int  `json:"files,omitempty"`
	Added   int  `json:"added,omitempty"`
	Removed int  `json:"removed,omitempty"`
}

type chatProjectStatus struct {
	location                chatProjectLocation
	lastCheck               time.Time
	requesting, unsupported bool
	localResult             <-chan chatProjectLocation
}

func abbreviateChatProjectPath(cwd string) string {
	home, err := os.UserHomeDir()
	if err != nil || cwd == "" {
		return cwd
	}
	rel, err := filepath.Rel(home, cwd)
	switch {
	case err != nil, rel == "..", strings.HasPrefix(rel, ".."+string(filepath.Separator)):
		return cwd
	case rel == ".":
		return "~"
	default:
		return "~" + string(filepath.Separator) + rel
	}
}

func collectChatProjectLocation(cwd string) chatProjectLocation {
	location := chatProjectLocation{Path: abbreviateChatProjectPath(cwd)}
	if cwd == "" {
		return location
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if head, err := chatGit(ctx, cwd, "symbolic-ref", "--quiet", "HEAD"); err == nil {
		if branch, ok := strings.CutPrefix(strings.TrimSpace(string(head)), "refs/heads/"); ok {
			location.Branch = branch
		}
	}
	status, err := chatGit(ctx, cwd, "status", "--porcelain=v1", "-z", "--untracked-files=normal")
	if err != nil {
		return location
	}
	location.Git, location.Files = true, chatGitStatusFiles(status)
	if numstat, err := chatGit(ctx, cwd, "diff", "--numstat", "HEAD"); err == nil {
		for _, line := range strings.Split(string(numstat), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 3 {
				continue
			}
			added, _ := strconv.Atoi(fields[0]) // "-" for binary files
			removed, _ := strconv.Atoi(fields[1])
			location.Added += added
			location.Removed += removed
		}
	}
	return location
}

// chatGitStatusFiles counts the files in `git status --porcelain=v1 -z`
// output, where a rename or copy carries its old path as the next entry.
func chatGitStatusFiles(status []byte) int {
	entries := strings.Split(string(status), "\x00")
	files := 0
	for index := 0; index < len(entries); index++ {
		if len(entries[index]) < 4 {
			continue
		}
		files++
		if entries[index][0] == 'R' || entries[index][0] == 'C' {
			index++
		}
	}
	return files
}

func handleChatProjectLocationRequest(id json.RawMessage, cwd string, client *chatDaemonClient) {
	go func() {
		result := collectChatProjectLocation(cwd)
		if line, err := json.Marshal(map[string]any{"id": id, "result": result}); err == nil {
			_ = client.write(line)
		}
	}()
}

// shownProjectLocation is the project row as /statusline leaves it: none,
// or without the working tree's changes.
func (u *chatUI) shownProjectLocation() chatProjectLocation {
	if !u.statusHidden.shows("project") {
		return chatProjectLocation{}
	}
	location := u.chatProjectLocation()
	if !u.statusHidden.shows("git") {
		location.Git = false
	}
	return location
}

func (u *chatUI) chatProjectLocation() chatProjectLocation {
	if u.project.location.Path != "" {
		return u.project.location
	}
	if u.persistentSession {
		return chatProjectLocation{Path: u.cwd}
	}
	return chatProjectLocation{Path: abbreviateChatProjectPath(u.cwd)}
}

// The branch can change during a session. Check the workspace in the
// background so the composer stays responsive to input.
func (u *chatUI) refreshChatProjectLocation(now time.Time) bool {
	p := &u.project
	if p.localResult != nil {
		select {
		case location := <-p.localResult:
			changed := location != p.location
			p.location, p.localResult = location, nil
			return changed
		default:
			return false
		}
	}
	if u.cwd == "" || p.requesting || p.unsupported || now.Sub(p.lastCheck) < chatProjectLocationRefresh {
		return false
	}
	if u.persistentSession {
		if u.chatOffline() || !u.connected || u.c == nil || u.c.encoder == nil {
			return false
		}
		p.requesting = u.request(chatProjectLocationMethod, nil) == nil
	} else {
		result := make(chan chatProjectLocation, 1)
		p.localResult = result
		go func(cwd string) { result <- collectChatProjectLocation(cwd) }(u.cwd)
	}
	p.lastCheck = now
	return false
}

func (u *chatUI) acceptChatProjectLocation(m appMessage) {
	u.project.requesting = false
	if m.Error != nil {
		u.project.unsupported = true
		return
	}
	var location chatProjectLocation
	if json.Unmarshal(m.Result, &location) == nil && location.Path != "" {
		u.project.location = location
	}
}

// label lays the row out: the path, the branch and the working tree's
// changes, which go first when the row is too narrow.
func (p chatProjectLocation) label(width int) string {
	if changes := p.changesLabel(); changes != "" && width-uniseg.StringWidth(changes) >= 16 {
		if place := p.placeLabel(width - uniseg.StringWidth(changes)); place != "" {
			return place + changes
		}
	}
	return p.placeLabel(width)
}

// changesLabel summarizes the working tree, as " · clean" or
// " · 3 files +12 −4"; "" outside a Git repository.
func (p chatProjectLocation) changesLabel() string {
	switch {
	case !p.Git:
		return ""
	case p.Files == 0:
		return " · clean"
	}
	label := " · " + strconv.Itoa(p.Files) + " file"
	if p.Files != 1 {
		label += "s"
	}
	if p.Added > 0 {
		label += " +" + strconv.Itoa(p.Added)
	}
	if p.Removed > 0 {
		label += " −" + strconv.Itoa(p.Removed)
	}
	return label
}

func (p chatProjectLocation) placeLabel(width int) string {
	path, branch := textutil.SanitizeText(p.Path), textutil.SanitizeText(p.Branch)
	if path == "" {
		return ""
	}
	if branch == "" {
		return fitChatProjectPath(path, width)
	}
	const separator = " on  "
	if width < len(separator)+4 {
		return textutil.FitText(path, width)
	}
	branchWidth := uniseg.StringWidth(branch)
	pathWidth := max((width-len(separator))/2, width-len(separator)-branchWidth)
	path = fitChatProjectPath(path, pathWidth)
	return path + separator + textutil.FitText(branch, width-len(separator)-uniseg.StringWidth(path))
}

func fitChatProjectPath(path string, width int) string {
	if uniseg.StringWidth(path) > width {
		if slash := strings.LastIndexByte(path, '/'); slash >= 0 && slash < len(path)-1 && width > 3 {
			path = "…" + path[slash:]
		}
	}
	return textutil.FitText(path, width)
}
