package jara

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/textutil"
	"krystof.liskovec/jara/internal/tui"
)

// A project with a workspace on this host can be deleted from the launcher
// (and the plain menus): its files, Jara's Git worktrees and its metadata go,
// as with `jara workspace delete`. Its row comes last, and asks first.

const deleteProjectKind = "delete-project"

// deleteProjectRow is the project's last row, or nothing without a workspace.
func deleteProjectRow(p conversationProject) []menuItem {
	if p.Workspace.ID == "" {
		return nil
	}
	return []menuItem{{Title: "Delete project", Detail: "Remove its files from this host", Workspace: p.Workspace.ID, Kind: deleteProjectKind}}
}

// deleteProjectQuestion asks before the launcher deletes p; the first,
// selected answer keeps it.
func deleteProjectQuestion(p conversationProject) *tui.Question {
	return &tui.Question{Prompt: "Delete " + textutil.SanitizeText(projectName(p)) + " from " + launcherHostName() + "? This cannot be undone.",
		Options: []tui.Item{
			{Icon: "←", Title: "Keep it", Detail: "Go back", Tone: tui.ToneMuted},
			{Icon: "✕", Title: "Delete permanently", Detail: "Its files, Jara's Git worktrees and unpushed work", Tone: tui.ToneWarn},
		}}
}

// deleteProjectAnswers pairs deleteProjectQuestion's answers with what they
// open: nothing, or the deletion.
func deleteProjectAnswers(row menuItem) []menuItem {
	return []menuItem{{}, row}
}

// deleteHostProject deletes workspace id on this host and says what it did.
// A device running the project keeps it, so the deletion waits for it.
func deleteHostProject(id, name string) (string, error) {
	if r := readProjectRunner(id); r.device != "" && r.online {
		return "", fmt.Errorf("%s runs %s now; stop it there (or let it go offline) before deleting", r.device, name)
	}
	if err := remoteDeleteWorkspace(id); err != nil {
		return "", fmt.Errorf("delete %s: %w", name, err)
	}
	return "Deleted " + name + ".", nil
}

// deleteProjectFromMenu asks in a plain menu, then deletes p.
func deleteProjectFromMenu(p conversationProject) error {
	name := textutil.SanitizeText(projectName(p))
	rows := []menuItem{{Title: "Keep it", Kind: "back"},
		{Title: "Delete permanently", Detail: "Its files, Jara's Git worktrees and unpushed work", Kind: deleteProjectKind}}
	i, err := selectMenu("Delete "+name+"?", rows)
	if err != nil || rows[i].Kind == "back" {
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return err
	}
	notice, err := deleteHostProject(p.Workspace.ID, name)
	if err != nil {
		notice = err.Error()
	}
	return showMenuNotice(name, notice)
}

// dropDeletedWorkspaceConversations hides conversations held in a workspace
// directory that no longer exists, such as one deleted here: their folder is
// gone, so they cannot be opened.
func dropDeletedWorkspaceConversations(workspaces []Workspace, threads []Conversation) []Conversation {
	root := filepath.Join(fsutil.DataRoot(), "workspaces") + string(os.PathSeparator)
	known := map[string]bool{}
	for _, w := range workspaces {
		known[w.ID] = true
	}
	kept := threads[:0:0]
	for _, c := range threads {
		rest, inside := strings.CutPrefix(filepath.Clean(c.CWD), root)
		if id, _, _ := strings.Cut(rest, string(os.PathSeparator)); inside && id != "" && !known[id] {
			if _, err := os.Stat(filepath.Join(root, id)); os.IsNotExist(err) {
				continue
			}
		}
		kept = append(kept, c)
	}
	return kept
}
