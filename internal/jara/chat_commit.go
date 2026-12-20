package jara

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/agentrouter"
	"krystof.liskovec/jara/internal/checkpoint"
)

// /commit [MESSAGE] commits the workspace's changes; without MESSAGE the
// agent writes the message from the diff in a side request, as /btw asks,
// so it stays out of the conversation. In the terminal the message it
// wrote comes back to the input box as /commit MESSAGE, unsent, to read
// and edit; Enter commits it.

const (
	chatChangesMethod = "jara/git/changes"
	chatCommitMethod  = "jara/git/commit"
	chatSideCommit    = "jara/btw#commit" // the side request's reply
	chatDiffForAgent  = 24 << 10          // diff bytes the message is written from
)

func init() {
	chatExtraCommands["/commit"] = (*chatUI).runChatCommitCommand
	chatWorkflowHandlers[chatChangesMethod] = chatWorkflowHandler{handle: func(env chatWorkflowEnv, _ json.RawMessage) (any, error) {
		return chatGitChanges(env.cwd)
	}}
	chatWorkflowHandlers[chatCommitMethod] = chatWorkflowHandler{refuseBusy: true, handle: func(env chatWorkflowEnv, params json.RawMessage) (any, error) {
		var request struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(params, &request)
		return chatGitCommit(env.cwd, request.Message)
	}}
	chatWorkflowReplies[chatChangesMethod] = chatWorkflowReply{"Reading the changes", (*chatUI).acceptChatChanges}
	chatWorkflowReplies[chatSideCommit] = chatWorkflowReply{"Writing the commit message", (*chatUI).acceptChatCommitMessage}
	chatWorkflowReplies[chatCommitMethod] = chatWorkflowReply{"Committing", (*chatUI).acceptChatCommit}
}

func (u *chatUI) runChatCommitCommand(message string) error {
	if !u.chatWorkflowReady("/commit") {
		return nil
	}
	if message != "" {
		return u.commitChatChanges(message)
	}
	if !u.threadReady {
		u.printRole("system", "No conversation is open to write the message; use /commit MESSAGE.\n")
		return nil
	}
	_, err := u.requestTracked(chatChangesMethod, map[string]any{}, chatPending{deadline: time.Now().Add(chatGitTimeout)})
	return err
}

func (u *chatUI) commitChatChanges(message string) error {
	_, err := u.requestTracked(chatCommitMethod, map[string]string{"message": message}, chatPending{deadline: time.Now().Add(chatGitTimeout)})
	return err
}

// askChatSide asks the agent a side question for purpose; its answer
// comes back to acceptChatWorkflowResponse.
func (u *chatUI) askChatSide(purpose, question string) error {
	id, err := u.c.request("jara/btw", map[string]string{"threadId": u.thread, "question": question})
	if err != nil {
		return err
	}
	if u.pending == nil {
		u.pending = map[string]chatPending{}
	}
	u.pending[id] = chatPending{method: purpose, deadline: time.Now().Add(agentrouter.BtwTimeout + time.Minute), threadID: u.thread}
	return nil
}

func chatCommitQuestion(changes chatGitChangesResult) string {
	return "Write a Git commit message for the uncommitted changes below, which /commit is about to commit. " +
		"Use the conventional form: a summary line under 72 characters (with a type prefix such as feat, fix or docs when the repository's history uses them), " +
		"a blank line, then a short plain-language body saying what changed and why, if the summary is not enough. " +
		"Reply with the commit message only: no preamble, no quotes, no code fence.\n\n" +
		"Files changed:\n" + changes.Stat + "\n\nDiff:\n" + changes.Diff
}

// cleanChatSideAnswer takes the text out of a code fence the agent may
// have put around it.
func cleanChatSideAnswer(answer string) string {
	answer = strings.TrimSpace(answer)
	if strings.HasPrefix(answer, "```") {
		if _, rest, ok := strings.Cut(answer, "\n"); ok {
			answer = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "```"))
		}
	}
	return strings.TrimSpace(answer)
}

func chatSideAnswer(m appMessage) (string, string) {
	if m.Error != nil {
		return "", chatText(m.Error.Message)
	}
	var result struct {
		Answer string `json:"answer"`
	}
	_ = json.Unmarshal(m.Result, &result)
	return result.Answer, ""
}

func chatProblem(problem string) string {
	if problem == "" {
		return ""
	}
	return " (" + problem + ")"
}

func (u *chatUI) acceptChatChanges(m appMessage, _ chatPending) {
	var changes chatGitChangesResult
	if m.Error != nil {
		u.printRole("system", "Could not read the changes: "+chatText(m.Error.Message)+"\n")
		return
	}
	_ = json.Unmarshal(m.Result, &changes)
	if changes.Clean {
		u.printRole("system", "Nothing to commit: the working tree is clean.\n")
		return
	}
	u.printRole("system", "Asking the agent for a commit message…\n")
	if err := u.askChatSide(chatSideCommit, chatCommitQuestion(changes)); err != nil {
		u.printRole("system", "Could not ask for a commit message: "+err.Error()+"\n")
	}
}

func (u *chatUI) acceptChatCommitMessage(m appMessage, _ chatPending) {
	answer, problem := chatSideAnswer(m)
	message := cleanChatSideAnswer(answer)
	if problem != "" || message == "" {
		u.printRole("system", "The agent wrote no commit message"+chatProblem(problem)+"; use /commit MESSAGE.\n")
		return
	}
	if chatUIIsInteractive(u) {
		u.prefill = "/commit " + message
		u.printRole("system", "The commit message is in the input box: edit it if you like, Enter commits.\n")
		return
	}
	u.printRole("system", "Commit message:\n"+message+"\n")
	if err := u.commitChatChanges(message); err != nil {
		u.printRole("system", "Could not commit: "+err.Error()+"\n")
	}
}

func (u *chatUI) acceptChatCommit(m appMessage, _ chatPending) {
	if m.Error != nil {
		u.printRole("system", "Could not commit: "+chatText(m.Error.Message)+"\n")
		return
	}
	var result chatGitCommitResult
	_ = json.Unmarshal(m.Result, &result)
	where := ""
	if result.Branch != "" {
		where = " on " + result.Branch
	}
	u.printRole("system", "Committed "+result.Commit+where+": "+result.Subject+" ("+chatFileCount(result.Files)+") · /pr opens a pull request.\n")
}

// chatGitRun runs git in the checkout at cwd and returns its trimmed output.
func chatGitRun(ctx context.Context, cwd, input string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = strings.TrimSpace(stdout.String())
		}
		if message == "" {
			message = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], message)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// chatGitCheckout checks that cwd is a Git checkout of its own; a client's
// copied folder is not.
func chatGitCheckout(ctx context.Context, cwd string) error {
	if _, err := chatGitRun(ctx, cwd, "", "rev-parse", "--show-toplevel"); err != nil {
		return errors.New("this workspace is not a Git checkout")
	}
	return nil
}

// chatGitChanges is what /commit writes a message from.
type chatGitChangesResult struct {
	Clean  bool   `json:"clean"`
	Branch string `json:"branch,omitempty"`
	Stat   string `json:"stat,omitempty"`
	Diff   string `json:"diff,omitempty"`
}

func chatGitChanges(cwd string) (chatGitChangesResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), chatGitTimeout)
	defer cancel()
	var result chatGitChangesResult
	if err := chatGitCheckout(ctx, cwd); err != nil {
		return result, err
	}
	status, err := chatGitRun(ctx, cwd, "", "status", "--porcelain", "--untracked-files=all")
	if err != nil || status == "" {
		result.Clean = err == nil
		return result, err
	}
	result.Branch, _ = chatGitRun(ctx, cwd, "", "branch", "--show-current")
	// The working tree as `git add -A` would stage it, untracked files too,
	// without touching the index.
	now, err := checkpoint.Repo{Root: cwd, Private: chatUndoPrivateIndex}.Look()
	if err != nil {
		return result, err
	}
	base := now.Head
	if base == "" {
		base = chatGitEmptyTree
	}
	result.Stat, _ = chatGitRun(ctx, cwd, "", "diff", "--stat", base, now.Tree)
	diff, err := chatGitRun(ctx, cwd, "", append(chatGitDiffFlags[:len(chatGitDiffFlags):len(chatGitDiffFlags)], base, now.Tree)...)
	result.Diff = trimChatTail(diff, chatDiffForAgent, false)
	return result, err
}

type chatGitCommitResult struct {
	Commit  string `json:"commit"`
	Subject string `json:"subject"`
	Branch  string `json:"branch,omitempty"`
	Files   int    `json:"files"`
}

// chatGitCommit stages everything that is not ignored and commits it with
// the checkout's own Git identity.
func chatGitCommit(cwd, message string) (chatGitCommitResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), chatGitTimeout)
	defer cancel()
	var result chatGitCommitResult
	message = strings.TrimSpace(message)
	if message == "" {
		return result, errors.New("the commit message is empty")
	}
	if err := chatGitCheckout(ctx, cwd); err != nil {
		return result, err
	}
	status, err := chatGitRun(ctx, cwd, "", "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return result, err
	}
	if status == "" {
		return result, errors.New("nothing to commit: the working tree is clean")
	}
	if _, err = chatGitRun(ctx, cwd, "", "add", "--all", "--", ":/"); err != nil {
		return result, err
	}
	if _, err = chatGitRun(ctx, cwd, message+"\n", "commit", "--quiet", "--file=-"); err != nil {
		return result, err
	}
	line, _ := chatGitRun(ctx, cwd, "", "log", "-1", "--format=%h%x00%s")
	result.Commit, result.Subject, _ = strings.Cut(line, "\x00")
	result.Branch, _ = chatGitRun(ctx, cwd, "", "branch", "--show-current")
	if files, err := chatGitRun(ctx, cwd, "", "diff-tree", "--root", "--no-commit-id", "--name-only", "-r", "HEAD"); err == nil && files != "" {
		result.Files = strings.Count(files, "\n") + 1
	}
	return result, nil
}

// trimChatTail keeps text within limit bytes: its end (keepEnd), where a
// test's failure shows, or its start, saying what was left out.
func trimChatTail(text string, limit int, keepEnd bool) string {
	if len(text) <= limit {
		return text
	}
	if keepEnd {
		cut := text[len(text)-limit:]
		if i := strings.IndexByte(cut, '\n'); i >= 0 {
			cut = cut[i+1:]
		}
		return "[… " + strconv.Itoa(len(text)-len(cut)) + " earlier bytes left out]\n" + cut
	}
	cut := text[:limit]
	if i := strings.LastIndexByte(cut, '\n'); i >= 0 {
		cut = cut[:i+1]
	}
	return cut + "[… " + strconv.Itoa(len(text)-len(cut)) + " more bytes left out]\n"
}
