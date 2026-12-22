package jara

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/protocol"
)

// /compare pick A|B keeps one worktree's work. Its changes since it was
// made, committed or not, come here as uncommitted changes: the worktrees
// share this workspace's history but not its checkout, and agents mostly
// leave their work uncommitted, so a patch carries it where a branch merge
// would not. The other worktree is stopped and deleted; the chosen one
// stays until it is deleted from the launcher.

type chatComparePick struct {
	run         chatCompareRun
	chosen, out chatCompareSide
	changes     chatComparePatch
}

func init() {
	chatToolReplies[chatCompareApplyMethod] = chatToolReply{accept: (*chatUI).acceptChatCompareApply, expire: func(u *chatUI, _ chatPending) {
		u.compare.busy, u.compare.pick = false, nil
		u.printRole("system", "Applying the chosen changes got no reply in time; check this workspace's changes before trying again.\n")
	}}
}

func (u *chatUI) pickChatCompare(b chatCompareBackend, parent string, args []string) error {
	if len(args) == 0 {
		u.print(chatCompareUsage)
		return nil
	}
	label := strings.ToUpper(args[0])
	run, ok := loadChatCompareRun(parent)
	if !ok {
		u.printRole("system", "No comparison is open for "+parent+". Use /compare PROMPT.\n")
		return nil
	}
	chosen, out, ok := run.side(label)
	switch {
	case !ok:
		u.printRole("system", "Pick A or B.\n")
		return nil
	case chosen.Error != "":
		u.printRole("system", label+" did not start, so it has nothing to keep.\n")
		return nil
	case len(args) < 2 || strings.ToLower(args[1]) != "yes":
		text := fmt.Sprintf("This brings %s's changes into this workspace as uncommitted changes", chatCompareSideTitle(chosen))
		if out.Workspace != "" {
			text += fmt.Sprintf(", then stops and deletes %s (%s) with its conversation and checkpoints", out.Label, out.Workspace)
		}
		u.printRole("system", text+". Run /compare pick "+label+" yes to go ahead.\n")
		return nil
	case u.busy:
		u.printRole("system", "A turn is running in this workspace; pick when it ends, so its edits and the chosen ones do not collide.\n")
		return nil
	}
	u.compare.busy = true
	u.inBackground(func() func() {
		changes, err := chatCompareFetch(b, chosen)
		return func() {
			if err == nil && strings.TrimSpace(changes.Patch) == "" {
				err = fmt.Errorf("%s changed nothing since it was made", label)
			}
			if err == nil {
				err = u.requestChatCompareApply(chatComparePick{run: run, chosen: chosen, out: out, changes: changes})
			}
			if err != nil {
				u.compare.busy = false
				u.printRole("system", "Could not pick "+label+": "+err.Error()+"\n")
			}
		}
	})
	return nil
}

// chatCompareFetch reads the chosen worktree's changes as a patch.
func chatCompareFetch(b chatCompareBackend, side chatCompareSide) (chatComparePatch, error) {
	var changes chatComparePatch
	c, err := dialChatCompare(b, side.Workspace, true)
	if err != nil {
		return changes, err
	}
	defer c.close()
	if c.ready.ActiveTurn {
		return changes, fmt.Errorf("%s is still working; wait for it, or stop its turn from its window", side.Label)
	}
	result, err := c.call(chatComparePatchMethod, map[string]any{"base": side.Base})
	if err == nil {
		err = json.Unmarshal(result, &changes)
	}
	return changes, err
}

func (u *chatUI) requestChatCompareApply(pick chatComparePick) error {
	id, err := u.c.request(chatCompareApplyMethod, map[string]string{"patch": pick.changes.Patch})
	if err != nil {
		return err
	}
	if u.pending == nil {
		u.pending = map[string]chatPending{}
	}
	u.pending[id] = chatPending{method: chatCompareApplyMethod, deadline: time.Now().Add(2 * time.Minute)}
	u.compare.pick = &pick
	return nil
}

func (u *chatUI) acceptChatCompareApply(m appMessage, _ chatPending) {
	pick := u.compare.pick
	u.compare.pick = nil
	if pick == nil {
		u.compare.busy = false
		return
	}
	if m.Error != nil {
		u.compare.busy = false
		u.printRole("system", "Could not apply "+pick.chosen.Label+"'s changes: "+chatText(m.Error.Message)+"\nNothing was deleted.\n")
		return
	}
	var applied chatComparePatch
	_ = json.Unmarshal(m.Result, &applied)
	if count := len(applied.Conflicts); count > 0 {
		// Both worktrees stay until the conflicts are resolved here.
		u.compare.busy = false
		u.printRole("system", fmt.Sprintf("Brought %s's changes here, uncommitted, but %d %s with changes made here since: %s. "+
			"Resolve the conflict markers in %s; the other changes applied.\nNothing was deleted: /compare forget closes the comparison, and its worktrees stay in the launcher.\n",
			chatCompareSideTitle(pick.chosen), count, chatPlural(count, "file conflicts", "files conflict"),
			chatText(strings.Join(applied.Conflicts, ", ")), chatPlural(count, "it", "them")))
		u.refreshGitDiff()
		return
	}
	stat := pick.changes.Stat
	u.printRole("system", fmt.Sprintf("Brought %s's changes here, uncommitted: %d %s +%d −%d (%s). Review them with /diff.\n",
		chatCompareSideTitle(pick.chosen), stat.Files, chatPlural(stat.Files, "file", "files"), stat.Added, stat.Deleted, applied.How))
	u.refreshGitDiff()
	b := chatCompareBackendFor()
	if b == nil || pick.out.Workspace == "" {
		u.compare.busy = false
		_ = saveChatCompareRun(pick.run, false)
		return
	}
	u.compareInBackground(func() string { return chatCompareDiscard(b, *pick) })
}

// chatCompareDiscard stops and deletes the worktree not chosen and closes
// the run.
func chatCompareDiscard(b chatCompareBackend, pick chatComparePick) string {
	out := pick.out
	_, _ = b.Admin(controlplane.AdminRequest{Command: "stop", Target: out.Workspace}) // it may not be running
	if _, err := b.Admin(controlplane.AdminRequest{Command: "workspace-delete", Target: out.Workspace}); err != nil {
		return "Could not delete " + out.Workspace + ": " + err.Error() + "; delete it from the launcher.\n"
	}
	_ = saveChatCompareRun(pick.run, false)
	return fmt.Sprintf("Deleted %s (%s, %s's worktree). %s stays in the launcher until you delete it.\n",
		out.Workspace, out.Label, protocol.AgentDisplayName(out.Agent), pick.chosen.Workspace)
}
