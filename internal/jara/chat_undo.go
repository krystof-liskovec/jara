package jara

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// /undo [N] [--conversation] restores the workspace's files to how they
// were before the last turn, or before turn N as /rewind numbers the
// prompts; --conversation also rewinds the conversation to there. /redo
// puts the files back as they were before the /undo. The session keeps the
// checkpoints (chat_undo_store.go).

const chatUndoMethod = "jara/undo"

func init() {
	chatExtraCommands["/undo"] = func(u *chatUI, args string) error { return u.runChatUndoCommand(args, false) }
	chatExtraCommands["/redo"] = func(u *chatUI, args string) error { return u.runChatUndoCommand(args, true) }
	chatWorkflowHandlers[chatUndoMethod] = chatWorkflowHandler{refuseBusy: true, handle: func(env chatWorkflowEnv, params json.RawMessage) (any, error) {
		var request chatUndoRequest
		_ = json.Unmarshal(params, &request)
		return chatUndoFor(env.paths, env.cwd, env.workspace).restore(request)
	}}
	chatWorkflowReplies[chatUndoMethod] = chatWorkflowReply{"Restoring the files", (*chatUI).acceptChatUndoResponse}
}

// chatUndoAction is what a pending /undo remembers for its reply.
type chatUndoAction struct {
	Turn         int  `json:"turn"` // 1-based; 0 when the window knows no prompts
	Redo         bool `json:"redo,omitempty"`
	Conversation bool `json:"conversation,omitempty"`
}

func (u *chatUI) runChatUndoCommand(args string, redo bool) error {
	action := chatUndoAction{Redo: redo}
	request := chatUndoRequest{ThreadID: u.thread, Redo: redo}
	for _, field := range strings.Fields(args) {
		switch {
		case redo && field == "force":
			request.Force = true
		case !redo && (field == "--conversation" || field == "-c"):
			action.Conversation = true
		case !redo && action.Turn == 0:
			n, err := strconv.Atoi(field)
			if err != nil || n < 1 || n > len(u.promptLog) {
				u.printRole("system", chatUndoUsage(len(u.promptLog)))
				return nil
			}
			action.Turn = n
		default:
			u.printRole("system", map[bool]string{true: "Use /redo, or /redo force.\n", false: chatUndoUsage(len(u.promptLog))}[redo])
			return nil
		}
	}
	if !u.chatWorkflowReady(map[bool]string{true: "/redo", false: "/undo"}[redo]) {
		return nil
	}
	if !redo {
		if action.Turn == 0 {
			action.Turn = len(u.promptLog)
		}
		if action.Turn > 0 {
			request.TurnID = u.promptLog[action.Turn-1].turnID
		}
		if action.Conversation && action.Turn == 0 {
			u.printRole("system", "There is no prompt to rewind the conversation to.\n")
			return nil
		}
	}
	encoded, _ := json.Marshal(action)
	_, err := u.requestTracked(chatUndoMethod, request, chatPending{action: string(encoded), deadline: time.Now().Add(chatGitTimeout)})
	return err
}

func chatUndoUsage(prompts int) string {
	if prompts == 0 {
		return "Use /undo to restore the files to before the last turn.\n"
	}
	return fmt.Sprintf("Use /undo, or /undo N for a prompt from 1 to %d (as /rewind numbers them); add --conversation to rewind the conversation too.\n", prompts)
}

func (u *chatUI) acceptChatUndoResponse(m appMessage, p chatPending) {
	var action chatUndoAction
	_ = json.Unmarshal([]byte(p.action), &action)
	if m.Error != nil {
		verb := map[bool]string{true: "redo", false: "undo"}[action.Redo]
		u.printRole("system", "Could not "+verb+": "+chatText(m.Error.Message)+"\n")
		return
	}
	var result chatUndoResult
	_ = json.Unmarshal(m.Result, &result)
	u.printRole("system", chatUndoSummary(action, result))
	if action.Conversation && action.Turn > 0 {
		if err := u.rewindTo(action.Turn - 1); err != nil {
			u.printRole("system", "Could not rewind the conversation: "+err.Error()+"\n")
		}
	}
}

// chatUndoSummary says what changed, e.g. "Restored 3 files to before turn
// 4 · /redo puts them back".
func chatUndoSummary(action chatUndoAction, result chatUndoResult) string {
	count := len(result.Restored) + len(result.Removed)
	where := "before the last turn"
	if action.Turn > 0 {
		where = fmt.Sprintf("before turn %d", action.Turn)
	}
	var b strings.Builder
	switch {
	case action.Redo && count == 0:
		b.WriteString("The files already were as before /undo.")
	case action.Redo:
		fmt.Fprintf(&b, "Put back %s as before /undo.", chatFileCount(count))
	case count == 0:
		fmt.Fprintf(&b, "The files already were as %s; nothing to restore.", where)
	default:
		fmt.Fprintf(&b, "Restored %s to %s · /redo puts them back.", chatFileCount(count), where)
	}
	if count > 0 {
		b.WriteString(chatUndoDetail(result))
	}
	if result.HeadMoved {
		b.WriteString("\nCommits made since stay: only the files changed, not the branch.")
	}
	if !action.Redo && !action.Conversation && count > 0 {
		b.WriteString("\nThe conversation is unchanged; /rewind takes it back too.")
	}
	return b.String() + "\n"
}

func chatFileCount(n int) string {
	if n == 1 {
		return "1 file"
	}
	return strconv.Itoa(n) + " files"
}

// chatUndoDetail lists the first files, removed ones marked.
func chatUndoDetail(result chatUndoResult) string {
	const shown = 8
	names := append([]string(nil), result.Restored...)
	for _, path := range result.Removed {
		names = append(names, path+" (removed)")
	}
	more := ""
	if len(names) > shown {
		more = fmt.Sprintf(", and %d more", len(names)-shown)
		names = names[:shown]
	}
	return "\n" + strings.Join(names, ", ") + more
}
