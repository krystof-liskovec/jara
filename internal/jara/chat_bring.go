package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/controlplane"
)

// /bring NAME merges the files of another workspace of this repository,
// such as its clone on the laptop, into this one as uncommitted changes.
// The control plane gives them from the other's latest checkpoint, so its
// machine may be off; the session here merges them three-way with what
// this workspace changed.

const chatBringMethod = "jara/git/bring"

type chatBringRequest struct {
	Name  string `json:"name"`
	Base  string `json:"base"`
	Patch []byte `json:"patch"`
}

type chatBringResult struct {
	Name string `json:"name"`
	checkpoint.Merged
}

func init() {
	chatExtraCommands["/bring"] = (*chatUI).runChatBringCommand
	chatWorkflowHandlers[chatBringMethod] = chatWorkflowHandler{refuseBusy: true, handle: func(env chatWorkflowEnv, params json.RawMessage) (any, error) {
		var request chatBringRequest
		if err := json.Unmarshal(params, &request); err != nil || request.Base == "" {
			return nil, errors.New("invalid changes")
		}
		return bringChanges(env, request)
	}}
	chatWorkflowReplies[chatBringMethod] = chatWorkflowReply{"Bringing the changes", (*chatUI).acceptChatBring}
}

// bringChanges merges the changes into the session's checkout, which
// nothing else may be changing as a whole meanwhile.
func bringChanges(env chatWorkflowEnv, request chatBringRequest) (chatBringResult, error) {
	result := chatBringResult{Name: request.Name}
	unlock, err := chatLandLock(func(args ...string) (string, error) { return checkpoint.Git(env.cwd, args...) })
	if err != nil {
		return result, err
	}
	defer unlock()
	if err = noSharedTasks(env.name); err != nil {
		return result, err
	}
	result.Merged, err = checkpoint.Merge(env.cwd, request.Base, request.Patch)
	return result, err
}

func (u *chatUI) runChatBringCommand(args string) error {
	b := chatCompareBackendFor()
	if b == nil || u.workspaceLabel == "" {
		u.printRole("system", "/bring needs a window opened through the control plane (the jara launcher, or jara on a client).\n")
		return nil
	}
	workspace, name := u.workspaceLabel, strings.TrimSpace(args)
	if name == "" {
		u.inBackground(func() func() {
			text := chatBringList(b, workspace)
			return func() { u.printRole("system", text) }
		})
		return nil
	}
	if !u.chatWorkflowReady("/bring") {
		return nil
	}
	u.printRole("system", "Reading the changes of "+chatText(name)+"…\n")
	u.inBackground(func() func() {
		answer, err := b.Admin(controlplane.AdminRequest{Command: "sibling-changes", Target: workspace, Name: name})
		if err == nil && answer.Changes == nil {
			err = errors.New("the control plane gave no changes")
		}
		return func() {
			if err == nil {
				err = u.requestChatBring(*answer.Changes)
			}
			if err != nil {
				u.printRole("system", "Could not bring the changes: "+chatText(err.Error())+"\n")
			}
		}
	})
	return nil
}

// requestChatBring has the session merge changes into the workspace.
func (u *chatUI) requestChatBring(changes controlplane.SiblingChanges) error {
	if len(changes.Patch) == 0 {
		u.printRole("system", changes.Name+" has no changes since the commit both share.\n")
		return nil
	}
	text := "Merging " + changes.Name + "'s files as of " + time.Unix(changes.At, 0).Format("2 Jan 15:04")
	if changes.Working {
		text += "; a turn is running there, so they may be half done"
	}
	u.printRole("system", text+"…\n")
	_, err := u.requestTracked(chatBringMethod, chatBringRequest{Name: changes.Name, Base: changes.Base, Patch: changes.Patch},
		chatPending{deadline: time.Now().Add(chatGitTimeout)})
	return err
}

func (u *chatUI) acceptChatBring(m appMessage, _ chatPending) {
	if m.Error != nil {
		u.printRole("system", "Could not bring the changes: "+chatText(m.Error.Message)+"\nNothing changed here.\n")
		return
	}
	var result chatBringResult
	_ = json.Unmarshal(m.Result, &result)
	stat := result.Stat
	switch count := len(result.Conflicts); {
	case stat.Files == 0 && count == 0:
		u.printRole("system", "This workspace already has all of "+result.Name+"'s changes.\n")
	case count > 0:
		u.printRole("system", fmt.Sprintf("Brought %s's changes here, uncommitted, but %d %s with changes made here: %s. "+
			"Resolve them, or ask the agent to: between the markers, this workspace's lines come first, then %s's. A binary file keeps this workspace's version.\n",
			result.Name, count, chatPlural(count, "file conflicts", "files conflict"), chatText(strings.Join(result.Conflicts, ", ")), result.Name))
	default:
		u.printRole("system", fmt.Sprintf("Brought %s's changes here, uncommitted: %d %s +%d −%d. Review them with /diff.\n",
			result.Name, stat.Files, chatPlural(stat.Files, "file", "files"), stat.Added, stat.Deleted))
	}
	u.refreshGitDiff()
}

// chatBringList lists the workspaces /bring can take changes from.
func chatBringList(b chatCompareBackend, workspace string) string {
	answer, err := b.Admin(controlplane.AdminRequest{Command: "workspaces"})
	if err == nil {
		var siblings controlplane.AdminAnswer
		siblings, err = b.Admin(controlplane.AdminRequest{Command: "siblings"})
		answer.Siblings = siblings.Siblings
	}
	if err != nil {
		return "Could not list this repository's workspaces: " + chatText(err.Error()) + "\n"
	}
	var out strings.Builder
	for _, ws := range answer.Workspaces {
		if ws.Name != workspace {
			continue
		}
		for _, other := range answer.Siblings[ws.ID] {
			out.WriteString("  " + chatText(other.Name+" · "+other.Describe()) + "\n")
		}
	}
	if out.Len() == 0 {
		return "This repository has no other workspace. Add its clone on another machine with `jara add` there.\n"
	}
	return "Other workspaces of this repository:\n" + out.String() + "/bring NAME merges one's changes here, uncommitted.\n"
}
