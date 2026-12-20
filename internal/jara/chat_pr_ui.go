package jara

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// /pr [TITLE] pushes the branch and opens a pull request (chat_pr.go),
// titled and described by the agent from the branch's commits in a side
// request unless TITLE is given. Lines after the title describe it. In the
// terminal what the agent wrote comes back to the input box as /pr TITLE
// and its description, unsent, to read and edit; Enter opens it.

const (
	chatPRInfoMethod = "jara/git/prInfo"
	chatPRMethod     = "jara/git/pr"
	chatSidePR       = "jara/btw#pr" // the side request's reply
)

func init() {
	chatExtraCommands["/pr"] = (*chatUI).runChatPRCommand
	chatWorkflowHandlers[chatPRInfoMethod] = chatWorkflowHandler{handle: func(env chatWorkflowEnv, _ json.RawMessage) (any, error) {
		return chatGitPRInfo(env.cwd)
	}}
	chatWorkflowHandlers[chatPRMethod] = chatWorkflowHandler{handle: func(env chatWorkflowEnv, params json.RawMessage) (any, error) {
		var request chatPRRequest
		_ = json.Unmarshal(params, &request)
		ctx, cancel := context.WithTimeout(context.Background(), chatGitTimeout)
		defer cancel()
		return createChatPR(ctx, env.cwd, request)
	}}
	chatWorkflowReplies[chatPRInfoMethod] = chatWorkflowReply{"Reading the branch", (*chatUI).acceptChatPRInfo}
	chatWorkflowReplies[chatSidePR] = chatWorkflowReply{"Writing the pull request", (*chatUI).acceptChatPRText}
	chatWorkflowReplies[chatPRMethod] = chatWorkflowReply{"Opening the pull request", (*chatUI).acceptChatPR}
}

func (u *chatUI) runChatPRCommand(title string) error {
	if !u.chatWorkflowReady("/pr") {
		return nil
	}
	_, err := u.requestTracked(chatPRInfoMethod, map[string]any{}, chatPending{action: title, deadline: time.Now().Add(chatGitTimeout)})
	return err
}

func chatPRQuestion(info chatPRInfo) string {
	return "Write a pull request title and description for merging branch " + info.Branch + " into " + info.Default +
		". Base them on the commits below and what you know from this conversation. " +
		"Reply with the title alone on the first line (under 72 characters), a blank line, then the description in Markdown: " +
		"a short summary of what changes and why, and how it was tested if you know. No preamble, no code fence around the reply.\n\n" +
		"Commits on the branch:\n" + info.Log
}

// splitChatPRAnswer reads the title line and the description.
func splitChatPRAnswer(answer string) (title, body string) {
	title, body, _ = strings.Cut(cleanChatSideAnswer(answer), "\n")
	title = strings.TrimSpace(strings.TrimLeft(title, "# "))
	title = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(title, "Title:"), "**Title:**"))
	return strings.Trim(title, `"*`), strings.TrimSpace(body)
}

func (u *chatUI) acceptChatPRInfo(m appMessage, p chatPending) {
	if m.Error != nil {
		u.printRole("system", "Could not open a pull request: "+chatText(m.Error.Message)+"\n")
		return
	}
	var info chatPRInfo
	_ = json.Unmarshal(m.Result, &info)
	u.continueChatPR(info, p.action)
}

func (u *chatUI) acceptChatPRText(m appMessage, _ chatPending) {
	answer, problem := chatSideAnswer(m)
	title, body := splitChatPRAnswer(answer)
	if problem != "" || title == "" {
		u.printRole("system", "The agent wrote no title"+chatProblem(problem)+"; use /pr TITLE.\n")
		return
	}
	if chatUIIsInteractive(u) {
		u.prefill = "/pr " + title + "\n\n" + body
		u.printRole("system", "The pull request is in the input box: edit the title or description if you like, Enter opens it.\n")
		return
	}
	u.printRole("system", "Pull request: "+title+"\n"+body+"\n")
	u.openChatPR(title, body)
}

func (u *chatUI) acceptChatPR(m appMessage, _ chatPending) {
	if m.Error != nil {
		u.printRole("system", "Could not open the pull request: "+chatText(m.Error.Message)+"\n")
		return
	}
	var result chatPRResult
	_ = json.Unmarshal(m.Result, &result)
	u.printRole("system", "Opened the pull request: "+result.URL+"\n")
}

// continueChatPR proposes the branch info describes, titled title or by
// the agent.
func (u *chatUI) continueChatPR(info chatPRInfo, title string) {
	if refusal := chatPRRefusal(info); refusal != "" {
		u.printRole("system", refusal+"\n")
		return
	}
	if info.Dirty {
		u.printRole("system", "Uncommitted changes stay out of the pull request; /commit adds them first.\n")
	}
	if title != "" {
		title, body, _ := strings.Cut(title, "\n")
		if body = strings.TrimSpace(body); body == "" {
			body = info.Log
		}
		u.openChatPR(strings.TrimSpace(title), body)
		return
	}
	if !u.threadReady {
		u.printRole("system", "No conversation is open to write the title; use /pr TITLE.\n")
		return
	}
	u.printRole("system", "Asking the agent for a title and description…\n")
	if err := u.askChatSide(chatSidePR, chatPRQuestion(info)); err != nil {
		u.printRole("system", "Could not ask for a title: "+err.Error()+"\n")
	}
}

func (u *chatUI) openChatPR(title, body string) {
	u.printRole("system", "Pushing the branch and opening the pull request…\n")
	if _, err := u.requestTracked(chatPRMethod, chatPRRequest{Title: title, Body: body}, chatPending{deadline: time.Now().Add(chatGitTimeout + time.Minute)}); err != nil {
		u.printRole("system", "Could not open the pull request: "+err.Error()+"\n")
	}
}
