package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/protocol"
)

// /compare PROMPT (or /race) runs one prompt with Codex and with Claude Code
// side by side: two worktrees of this workspace, made by the control plane
// from its latest checkpoint and started where the launcher starts a
// worktree, each with a conversation on that agent's default model.
// /compare status follows them; /compare pick A or B carries the chosen
// worktree's changes, committed or not, into this workspace as uncommitted
// changes and deletes the other worktree.

const chatCompareUsage = "Use /compare PROMPT, /compare status, or /compare pick A|B.\n"

type chatCompareState struct {
	busy bool             // a create, status or pick is under way
	pick *chatComparePick // the pick whose changes are being applied
}

var chatCompareAgents = []string{protocol.AgentCodex, protocol.AgentClaude}

func (u *chatUI) runChatCompareCommand(args string) error {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		if _, open := loadChatCompareRun(u.workspaceLabel); open && u.workspaceLabel != "" {
			u.openActionMenu(chatCompareMenu)
			return nil
		}
		u.print(chatCompareUsage)
		return nil
	}
	b := chatCompareBackendFor()
	switch {
	case b == nil:
		u.printRole("system", "/compare needs a window opened through the control plane (the jara launcher), which makes the worktrees.\n")
		return nil
	case u.workspaceLabel == "":
		u.printRole("system", "/compare needs a workspace the control plane knows.\n")
		return nil
	case u.compare.busy:
		u.printRole("system", "/compare is still working on the last request.\n")
		return nil
	}
	parent := u.workspaceLabel
	switch strings.ToLower(fields[0]) {
	case "status":
		u.compareInBackground(func() string { return chatCompareStatus(b, parent) })
		return nil
	case "pick":
		return u.pickChatCompare(b, parent, fields[1:])
	case "forget":
		run, _ := loadChatCompareRun(parent)
		run.Parent = parent
		_ = saveChatCompareRun(run, false)
		u.printRole("system", "Forgot the comparison; its worktrees stay in the launcher.\n")
		return nil
	}
	if run, ok := loadChatCompareRun(parent); ok {
		u.printRole("system", fmt.Sprintf("A comparison of %s is open since %s: /compare status, /compare pick A|B, or /compare forget first.\n",
			parent, run.Started.Format("15:04")))
		return nil
	}
	u.printRole("system", "Making two worktrees of "+parent+" from its latest checkpoint and starting Codex and Claude Code on the prompt…\n")
	u.compareInBackground(func() string { return chatCompareCreate(b, parent, args) })
	return nil
}

// compareInBackground runs work off the loop and prints what it returns.
func (u *chatUI) compareInBackground(work func() string) {
	u.compare.busy = true
	u.inBackground(func() func() {
		text := work()
		return func() {
			u.compare.busy = false
			u.printRole("system", text)
		}
	})
}

// chatCompareCreate makes both worktrees, starts their conversations and
// records the run.
func chatCompareCreate(b chatCompareBackend, parent, prompt string) string {
	run := chatCompareRun{Parent: parent, Prompt: prompt, Started: time.Now()}
	for i, agent := range chatCompareAgents {
		side := chatCompareSide{Label: string(rune('A' + i)), Agent: agent}
		answer, err := b.Admin(controlplane.AdminRequest{Command: "workspace-branch", Target: parent})
		if err == nil && len(answer.Workspaces) == 0 {
			err = errors.New("the control plane made no worktree")
		}
		if err != nil {
			if i == 0 {
				return "Could not make a worktree of " + parent + ": " + err.Error() + "\n"
			}
			side.Error = err.Error()
		} else {
			side.Workspace = answer.Workspaces[0].Name
		}
		run.Sides = append(run.Sides, side)
	}
	var wait sync.WaitGroup
	for i := range run.Sides {
		if run.Sides[i].Error != "" {
			continue
		}
		wait.Add(1)
		go func(side *chatCompareSide) {
			defer wait.Done()
			if err := startChatCompareSide(b, side, prompt); err != nil {
				side.Error = err.Error()
			}
		}(&run.Sides[i])
	}
	wait.Wait()
	if err := saveChatCompareRun(run, true); err != nil {
		return "Could not record the comparison: " + err.Error() + "\n"
	}
	var out strings.Builder
	for _, side := range run.Sides {
		out.WriteString(chatCompareSideTitle(side))
		if side.Error != "" {
			out.WriteString(" — did not start: " + side.Error)
		} else {
			out.WriteString(" — working on the prompt")
		}
		out.WriteString("\n")
	}
	out.WriteString("Open either from the launcher (/menu) to watch it; /compare status shows their progress; /compare pick A|B keeps one.\n")
	return out.String()
}

func chatCompareSideTitle(side chatCompareSide) string {
	title := side.Label + " · " + protocol.AgentDisplayName(side.Agent)
	if side.Model != "" {
		title += " (" + strings.TrimPrefix(side.Model, protocol.ClaudeModelPrefix) + ")"
	}
	if side.Workspace != "" {
		title += " · " + side.Workspace
	}
	return title
}

// startChatCompareSide starts the worktree's session and a conversation on
// side's agent with prompt, then leaves it working.
func startChatCompareSide(b chatCompareBackend, side *chatCompareSide, prompt string) error {
	c, err := dialChatCompare(b, side.Workspace, true)
	if err != nil {
		return err
	}
	defer c.close()
	var base struct {
		Tree string `json:"tree"`
	}
	result, err := c.call(chatCompareBaseMethod, map[string]any{})
	if err == nil {
		err = json.Unmarshal(result, &base)
	}
	if err != nil {
		return err
	}
	side.Base = base.Tree
	var defaults protocol.DefaultModels
	if result, err = c.call("jara/defaultModel/get", map[string]any{"cwd": c.ready.CWD}); err == nil {
		err = json.Unmarshal(result, &defaults)
	}
	if err != nil {
		return err
	}
	side.Model = defaults.Codex
	if side.Agent == protocol.AgentClaude {
		side.Model = defaults.Claude
		if side.Model == "" {
			side.Model = protocol.ClaudeBaseModel
		}
	}
	if side.Model == "" {
		return errors.New("no default Codex model is known on that machine; set one with /default")
	}
	var thread struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if result, err = c.call("thread/start", map[string]any{"cwd": c.ready.CWD}); err == nil {
		err = json.Unmarshal(result, &thread)
	}
	if err == nil && thread.Thread.ID == "" {
		err = errors.New("the session started no conversation")
	}
	if err != nil {
		return err
	}
	side.Thread = thread.Thread.ID
	_, err = c.call("turn/start", map[string]any{"threadId": side.Thread, "model": side.Model,
		"input": []any{map[string]any{"type": "text", "text": prompt, "text_elements": []any{}}}})
	return err
}

// chatCompareStatus reads each worktree's state and what it changed.
func chatCompareStatus(b chatCompareBackend, parent string) string {
	run, ok := loadChatCompareRun(parent)
	if !ok {
		return "No comparison is open for " + parent + ". Use /compare PROMPT.\n"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Comparing since %s: %s\n", run.Started.Format("15:04"), chatCompareShortPrompt(run.Prompt))
	for _, side := range run.Sides {
		out.WriteString("  " + chatCompareSideTitle(side) + " — " + chatCompareSideStatus(b, side) + "\n")
	}
	out.WriteString("/compare pick A|B keeps one; open them from the launcher (/menu) to look closer.\n")
	return out.String()
}

func chatCompareSideStatus(b chatCompareBackend, side chatCompareSide) string {
	if side.Error != "" {
		return "did not start: " + side.Error
	}
	c, err := dialChatCompare(b, side.Workspace, false)
	if err != nil {
		return "not running (" + err.Error() + ")"
	}
	defer c.close()
	state := "done"
	if c.ready.ActiveTurn {
		state = "working"
	}
	stat, err := chatCompareStat(c, side)
	if err != nil {
		return state + " · changes unknown: " + err.Error()
	}
	if stat.Files == 0 {
		return state + " · no changes yet"
	}
	return fmt.Sprintf("%s · %d %s +%d −%d", state, stat.Files, chatPlural(stat.Files, "file", "files"), stat.Added, stat.Deleted)
}

func chatCompareStat(c *chatCompareConn, side chatCompareSide) (checkpoint.DiffStat, error) {
	var changes chatComparePatch
	result, err := c.call(chatComparePatchMethod, map[string]any{"base": side.Base, "statOnly": true})
	if err == nil {
		err = json.Unmarshal(result, &changes)
	}
	return changes.Stat, err
}

func chatCompareShortPrompt(prompt string) string {
	prompt = strings.Join(strings.Fields(prompt), " ")
	if len([]rune(prompt)) > 80 {
		prompt = string([]rune(prompt)[:79]) + "…"
	}
	return prompt
}
