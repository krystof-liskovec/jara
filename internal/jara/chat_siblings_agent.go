package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/wire"
)

// The workspace_status and bring tools show the session's agent the other
// workspaces of its repository, such as its clone on the laptop, and merge
// one's changes in as /bring does. The session asks the control plane
// through its machine, which may ask only for a workspace it runs.

const (
	chatSiblingsAgentMethod = "jara/siblings/agent"
	chatBringAgentMethod    = "jara/git/bring/agent"
	siblingFilesShown       = 40
)

// chatSiblings is what workspace_status tells.
type chatSiblings struct {
	Workspace string        `json:"workspace"`
	Siblings  []chatSibling `json:"siblings"`
}

type chatSibling struct {
	controlplane.SiblingFiles
	Both []string `json:"both,omitempty"` // of Files, those changed here too
}

type chatBringAgentResult struct {
	chatBringResult
	At      int64 `json:"at"`
	Working bool  `json:"working,omitempty"`
	Nothing bool  `json:"nothing,omitempty"`
}

// askSiblings asks the control plane; tests replace it.
var askSiblings = func(method string, p wire.SiblingsParams, result any) error {
	raw, err := wire.AskMachine(map[string]any{"action": method, "siblings": p}, 2*time.Minute)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

func init() {
	// The agent asks in its own turn, so the session is busy.
	chatWorkflowHandlers[chatSiblingsAgentMethod] = chatWorkflowHandler{handle: func(env chatWorkflowEnv, _ json.RawMessage) (any, error) {
		return siblingsOf(env)
	}}
	chatWorkflowHandlers[chatBringAgentMethod] = chatWorkflowHandler{handle: func(env chatWorkflowEnv, params json.RawMessage) (any, error) {
		var request struct {
			From string `json:"from"`
		}
		if err := json.Unmarshal(params, &request); err != nil || request.From == "" {
			return nil, errors.New("name the workspace to bring changes from")
		}
		var changes controlplane.SiblingChanges
		if err := askSiblings(wire.MethodSiblingChanges, wire.SiblingsParams{Workspace: env.workspace, Name: request.From}, &changes); err != nil {
			return nil, err
		}
		result := chatBringAgentResult{At: changes.At, Working: changes.Working, Nothing: len(changes.Patch) == 0}
		result.Name = changes.Name
		if result.Nothing {
			return result, nil
		}
		var err error
		result.chatBringResult, err = bringChanges(env, chatBringRequest{Name: changes.Name, Base: changes.Base, Patch: changes.Patch})
		return result, err
	}}
}

// siblingsOf compares each sibling's changed files with those changed here
// as they are now, not as last checkpointed.
func siblingsOf(env chatWorkflowEnv) (chatSiblings, error) {
	result := chatSiblings{Workspace: env.name}
	var views []controlplane.SiblingFiles
	if err := askSiblings(wire.MethodSiblings, wire.SiblingsParams{Workspace: env.workspace}, &views); err != nil || len(views) == 0 {
		return result, err
	}
	tree, _, err := checkpoint.WorkingTree(env.cwd)
	if err != nil {
		return result, err
	}
	for _, view := range views {
		sibling := chatSibling{SiblingFiles: view}
		if view.Problem == "" {
			out, err := checkpoint.Git(env.cwd, "diff-tree", "-r", "-z", "--name-only", view.Base, tree)
			if err != nil {
				sibling.Problem = "this checkout lacks the commit both share; git fetch may bring it"
			}
			here := strings.Split(out, "\x00")
			for _, file := range view.Files {
				if slices.Contains(here, file) {
					sibling.Both = append(sibling.Both, file)
				}
			}
		}
		result.Siblings = append(result.Siblings, sibling)
	}
	return result, nil
}

func workspaceStatusTool() map[string]any {
	return map[string]any{"name": "workspace_status", "title": "Other workspaces of this repository",
		"description": "Show this workspace and the user's other workspaces of the same repository, such as its clone on their laptop or PC and other worktrees: " +
			"where each is, how far apart they are, which files changed there, and which of those changed here too and may conflict. Read-only. " +
			"Use it when the user mentions work on another machine or in another workspace, or before a large change that may overlap with it.",
		"inputSchema": schema(map[string]any{})}
}

func bringTool() map[string]any {
	return map[string]any{"name": "bring", "title": "Bring another workspace's changes",
		"description": "Merge the changes of another workspace of this repository into this checkout as uncommitted changes, both its commits and its uncommitted work. " +
			"Your own changes stay, and the other workspace is not touched; its machine may be off. Use it only when the user wants that work here. " +
			"Files here change, so read a file again before editing it.",
		"inputSchema": schema(map[string]any{"from": map[string]any{"type": "string",
			"description": "The other workspace's name, or its machine's, from workspace_status."}}, "from")}
}

func callWorkspaceStatus(json.RawMessage) (string, error) {
	var result chatSiblings
	if err := askSession(chatSiblingsAgentMethod, map[string]any{}, 3*time.Minute, &result); err != nil {
		return "", err
	}
	return describeSiblings(result, time.Now()), nil
}

func callBring(raw json.RawMessage) (string, error) {
	var args struct {
		From string `json:"from"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if args.From = strings.TrimSpace(args.From); args.From == "" {
		return "", errors.New("name the workspace to bring changes from; workspace_status lists them")
	}
	var result chatBringAgentResult
	if err := askSession(chatBringAgentMethod, args, 5*time.Minute, &result); err != nil {
		return "", err
	}
	return describeBrought(result, time.Now()), nil
}

func describeSiblings(s chatSiblings, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "This workspace is %s.", chatText(s.Workspace))
	if len(s.Siblings) == 0 {
		return b.String() + " The user has no other workspace of this repository."
	}
	b.WriteString(" Other workspaces of its repository:\n")
	for _, other := range s.Siblings {
		fmt.Fprintf(&b, "\n%s · %s\n", chatText(other.Name), chatText(other.Describe()))
		if other.At > 0 {
			b.WriteString("  " + siblingAge(other.At, other.Working, now) + "\n")
		}
		switch {
		case other.Problem != "":
			fmt.Fprintf(&b, "  Its changed files are unknown: %s\n", chatText(other.Problem))
		case len(other.Files) == 0:
			b.WriteString("  It has no changes since the commit both share.\n")
		default:
			fmt.Fprintf(&b, "  Changed there since the commit both share: %s\n", siblingFileList(other.Files))
			if len(other.Both) > 0 {
				fmt.Fprintf(&b, "  Of those, changed here too, so they may conflict: %s\n", siblingFileList(other.Both))
			}
		}
	}
	return b.String()
}

// siblingAge says how old what is known of a sibling's files is.
func siblingAge(at int64, working bool, now time.Time) string {
	age, ago := now.Sub(time.Unix(at, 0)), "less than a minute"
	switch {
	case age >= 48*time.Hour:
		ago = fmt.Sprintf("%d days", int(age.Hours())/24)
	case age >= 2*time.Hour:
		ago = fmt.Sprintf("%d hours", int(age.Hours()))
	case age >= time.Minute:
		ago = fmt.Sprintf("%d min", int(age.Minutes()))
	}
	text := "Its files as of " + ago + " ago"
	if working {
		text += "; an agent is working there now, so they may be half done"
	}
	return text + "."
}

func siblingFileList(files []string) string {
	text := chatText(strings.Join(files[:min(len(files), siblingFilesShown)], ", "))
	if more := len(files) - siblingFilesShown; more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return text
}

func describeBrought(result chatBringAgentResult, now time.Time) string {
	name, stat := chatText(result.Name), result.Stat
	switch {
	case result.Nothing:
		return name + " has no changes since the commit both share."
	case len(result.Conflicts) > 0:
		return fmt.Sprintf("Brought %s's changes here, uncommitted, but these files conflict:\n- %s\n"+
			"Between the markers, this workspace's lines come first, then %s's; a binary file has no markers and is this workspace's version. "+
			"Resolve them so that both changes keep their purpose. Do not bring the same changes again afterwards: they would conflict again.\n%s",
			name, chatText(strings.Join(result.Conflicts, "\n- ")), name, siblingAge(result.At, result.Working, now))
	case stat.Files == 0:
		return "This workspace already has all of " + name + "'s changes."
	}
	return fmt.Sprintf("Brought %s's changes here, uncommitted: %d file(s), +%d -%d. See them with git diff.\n%s",
		name, stat.Files, stat.Added, stat.Deleted, siblingAge(result.At, result.Working, now))
}
