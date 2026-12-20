package agentrouter

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/protocol"
)

// /review asks the agent that is not running the conversation for a second
// opinion on the workspace's changes. Like /btw it runs beside the
// conversation and never enters it: Codex reviews in an ephemeral read-only
// thread, Claude Code in an unsaved session that may only read files.
//
// What it reviews: the uncommitted changes (tracked and untracked files
// against HEAD), which is what an agent's work usually is; when there are
// none, the commits the branch has that its upstream does not.
const (
	ReviewTimeout      = 10 * time.Minute
	reviewDiffLimit    = 96 << 10 // bytes of diff in the prompt; the reviewer reads the rest itself
	reviewFocusLimit   = 2000
	reviewNothingText  = "There is nothing to review: no uncommitted changes, and no commits ahead of an upstream branch."
	reviewInstructions = "You are a senior engineer giving a second opinion on changes another AI coding agent made. " +
		"Read the files you need for context, but do not change anything and do not run commands that change state."
)

type reviewRequest struct {
	ThreadID string `json:"threadId"`
	Agent    string `json:"agent"` // codex or claude; "" picks the agent not running the conversation
	Focus    string `json:"focus"`
	CWD      string `json:"cwd"` // the workspace, for conversations the router does not track
}

// ReviewResult answers jara/review.
type ReviewResult struct {
	Review  string `json:"review"`
	Agent   string `json:"agent"` // the reviewer
	Scope   string `json:"scope"` // what was reviewed, in words
	Files   int    `json:"files"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Trimmed bool   `json:"trimmed,omitempty"` // the diff was cut to fit the prompt
}

// reviewChanges is what a review looks at.
type reviewChanges struct {
	diff, scope string
	stat        checkpoint.DiffStat
	trimmed     bool
}

func (r *agentRouter) askReview(id json.RawMessage, params json.RawMessage) error {
	var request reviewRequest
	_ = json.Unmarshal(params, &request)
	current := protocol.AgentCodex
	cwd := request.CWD
	if thread := r.threads[request.ThreadID]; thread != nil {
		current = thread.Current().Agent
		if thread.CWD != "" {
			cwd = thread.CWD
		}
	}
	reviewer, err := reviewerFor(request.Agent, current)
	switch {
	case err != nil:
		r.fail(id, err.Error())
		return nil
	case cwd == "":
		r.fail(id, "a review needs the workspace's folder")
		return nil
	case reviewer == protocol.AgentClaude && !protocol.ClaudeAvailable():
		r.fail(id, "Claude Code is not installed on this machine, so it cannot review; try /review codex")
		return nil
	case reviewer == protocol.AgentClaude && !claudeSignedIn():
		r.fail(id, "Claude Code has no login, so it cannot review; try /review codex")
		return nil
	case reviewer == protocol.AgentCodex && !r.codexSignedIn():
		r.fail(id, "Codex has no login, so it cannot review; try /review claude")
		return nil
	case reviewer == protocol.AgentCodex && r.codexIn == nil:
		r.fail(id, "Codex is not running on this machine, so it cannot review; try /review claude")
		return nil
	}
	focus := strings.TrimSpace(request.Focus)
	if len(focus) > reviewFocusLimit {
		focus = focus[:reviewFocusLimit]
	}
	go func() {
		changes, err := collectReviewChanges(cwd)
		if err != nil {
			r.sendError(id, err.Error())
			return
		}
		result := ReviewResult{Agent: reviewer, Scope: changes.scope, Files: changes.stat.Files,
			Added: changes.stat.Added, Deleted: changes.stat.Deleted, Trimmed: changes.trimmed}
		prompt := reviewPrompt(changes, focus)
		if reviewer == protocol.AgentClaude {
			result.Review, err = runClaudeReview(cwd, r.claudeArgs, prompt)
			if err != nil {
				r.sendError(id, err.Error())
				return
			}
			r.reply(id, result)
			return
		}
		r.events <- routerEvent{source: "apply", apply: func() { r.startCodexReview(id, cwd, prompt, result) }}
	}()
	return nil
}

func reviewerFor(requested, current string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(requested)) {
	case "":
		if current == protocol.AgentClaude {
			return protocol.AgentCodex, nil
		}
		return protocol.AgentClaude, nil
	case protocol.AgentCodex:
		return protocol.AgentCodex, nil
	case protocol.AgentClaude, "claude-code":
		return protocol.AgentClaude, nil
	}
	return "", fmt.Errorf("a review is by codex or claude, not %q", requested)
}

// startCodexReview runs the review in an ephemeral read-only Codex thread;
// captureBtw keeps its messages out of the conversation.
func (r *agentRouter) startCodexReview(id json.RawMessage, cwd, prompt string, result ReviewResult) {
	startParams, _ := json.Marshal(map[string]any{
		"cwd": cwd, "ephemeral": true, "sandbox": "read-only", "approvalPolicy": "never", "developerInstructions": reviewInstructions,
	})
	r.btwForking++
	_ = r.callCodex(codexCall{method: "thread/start", callback: func(started, failure json.RawMessage) {
		r.btwForking--
		var thread struct {
			Thread struct {
				ID string `json:"id"`
			} `json:"thread"`
		}
		if failure != nil || json.Unmarshal(started, &thread) != nil || thread.Thread.ID == "" {
			r.fail(id, "Codex could not start the review: "+rpcErrorText(failure))
			return
		}
		threadID := thread.Thread.ID
		fork := &btwFork{uiID: id, review: &result}
		if r.btw == nil {
			r.btw = map[string]*btwFork{}
		}
		r.btw[threadID] = fork
		fork.timer = time.AfterFunc(ReviewTimeout, func() { r.events <- routerEvent{source: "btw", btwThread: threadID} })
		turnParams, _ := json.Marshal(map[string]any{"threadId": threadID, "input": []any{map[string]any{"type": "text", "text": prompt}}})
		_ = r.callCodex(codexCall{method: "turn/start", callback: func(_, failure json.RawMessage) {
			if failure != nil {
				r.finishBtw(threadID, "", "Codex could not start the review: "+rpcErrorText(failure))
			}
		}}, turnParams)
	}}, startParams)
}

func runClaudeReview(cwd string, claudeArgs []string, prompt string) (string, error) {
	args := []string{"-p", "--output-format", "json", "--no-session-persistence", "--tools", "Read,Grep,Glob",
		"--append-system-prompt", reviewInstructions}
	args = append(args, claudeArgs...)
	review, err := runClaudeOneShot(cwd, args, prompt, ReviewTimeout)
	if err != nil {
		return "", fmt.Errorf("Claude Code could not review: %w", err)
	}
	return review, nil
}

func collectReviewChanges(cwd string) (reviewChanges, error) {
	if _, err := os.Stat(cwd); err != nil {
		return reviewChanges{}, fmt.Errorf("the workspace folder is not readable: %w", err)
	}
	tree, head, err := checkpoint.WorkingTree(cwd)
	if err != nil {
		return reviewChanges{}, fmt.Errorf("a review needs a Git checkout: %w", err)
	}
	from, to, scope := head, tree, "uncommitted changes"
	if tree == head {
		upstream, upstreamErr := checkpoint.Git(cwd, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
		base, baseErr := checkpoint.Git(cwd, "merge-base", "@{upstream}", "HEAD")
		headCommit, _ := checkpoint.Git(cwd, "rev-parse", "HEAD")
		if upstreamErr != nil || baseErr != nil || base == headCommit {
			return reviewChanges{}, fmt.Errorf("%s", reviewNothingText)
		}
		from, to, scope = base, "HEAD", "commits not yet on "+upstream
	}
	diff, err := checkpoint.TreeDiff(cwd, from, to, false)
	if err != nil {
		return reviewChanges{}, err
	}
	stat, _ := checkpoint.TreeDiffStat(cwd, from, to)
	changes := reviewChanges{scope: scope, stat: stat}
	changes.diff, changes.trimmed = trimReviewDiff(diff, reviewDiffLimit)
	return changes, nil
}

// trimReviewDiff keeps whole files' diffs up to limit bytes and names the
// files left out, so the reviewer can read them itself.
func trimReviewDiff(diff string, limit int) (string, bool) {
	if len(diff) <= limit {
		return diff, false
	}
	cut := strings.LastIndex(diff[:limit], "\ndiff --git ")
	if cut <= 0 {
		cut = limit // one file larger than the limit: keep its start
	}
	var left []string
	for _, line := range strings.Split(diff[cut:], "\n") {
		if name, ok := strings.CutPrefix(line, "diff --git a/"); ok {
			if space := strings.Index(name, " b/"); space > 0 {
				name = name[:space]
			}
			left = append(left, name)
		}
	}
	note := fmt.Sprintf("\n[The diff was trimmed: %d more bytes left out", len(diff)-cut)
	if len(left) > 0 {
		if len(left) > 40 {
			left = append(left[:40], "…")
		}
		note += ", in " + strings.Join(left, ", ") + ". Read those files yourself if they matter"
	}
	return diff[:cut] + note + ".]\n", true
}

func reviewPrompt(changes reviewChanges, focus string) string {
	var b strings.Builder
	b.WriteString("Review the " + changes.scope + " in this workspace as a second opinion.\n")
	if focus != "" {
		b.WriteString("The user asks you to focus on: " + focus + "\n")
	}
	b.WriteString(`
Report findings, most important first:
1. Correctness bugs: wrong logic, broken edge cases, crashes, regressions, code that does not do what it claims.
2. Risks: security, data loss, concurrency, error handling, performance, missing or misleading tests.

For each finding write one short bullet: ` + "`path:line`" + ` — what is wrong, why it matters, and the fix.
Skip style nits and praise. Do not repeat the diff. If nothing needs fixing, say so in one line.
You may read files in the workspace for context; do not change anything.
`)
	if changes.trimmed {
		b.WriteString("The diff below was trimmed to fit; read the files it names for the rest.\n")
	}
	b.WriteString("\n<diff>\n" + changes.diff + "</diff>\n")
	return b.String()
}
