package jara

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// /land [--on BRANCH] [--no-test] [MESSAGE] gets this workspace's work onto
// the main branch (chat_land.go). Without MESSAGE the agent writes one for
// what is uncommitted, as for /commit; in the terminal it comes back to the
// input box to read first. Conflicts and failing tests go to the agent.

const chatSideLand = "jara/btw#land" // the side request's reply

func init() {
	chatExtraCommands["/land"] = (*chatUI).runChatLandCommand
	chatWorkflowReplies[chatLandMethod] = chatWorkflowReply{"Landing", (*chatUI).acceptChatLand}
	chatWorkflowReplies[chatSideLand] = chatWorkflowReply{"Writing the commit message", (*chatUI).acceptChatLandMessage}
}

// parseChatLand splits /land's flags from its message.
func parseChatLand(args string) (request chatLandRequest, err error) {
	rest := strings.TrimSpace(args)
	next := func() (word string) {
		word = rest
		if i := strings.IndexAny(rest, " \t\n"); i >= 0 {
			word = rest[:i]
		}
		rest = strings.TrimSpace(rest[len(word):])
		return word
	}
	for strings.HasPrefix(rest, "--") {
		switch flag := next(); flag {
		case "--no-test":
			request.NoTest = true
		case "--on":
			if request.Target = next(); request.Target == "" {
				return request, fmt.Errorf("--on needs a branch")
			}
		default:
			return request, fmt.Errorf("unknown option %s", flag)
		}
	}
	request.Message = rest
	return request, nil
}

// flags are the request's options as typed, each with a space after.
func (r chatLandRequest) flags() string {
	flags := ""
	if r.Target != "" {
		flags += "--on " + r.Target + " "
	}
	if r.NoTest {
		flags += "--no-test "
	}
	return flags
}

func (u *chatUI) runChatLandCommand(args string) error {
	if !u.chatWorkflowReady("/land") {
		return nil
	}
	if word, state, _ := strings.Cut(strings.Join(strings.Fields(args), " "), " "); word == "agents" && (state == "" || state == "on" || state == "off") {
		_, err := u.requestTracked(chatLandAgentsMethod, map[string]string{"set": state}, chatPending{})
		return err
	}
	request, err := parseChatLand(args)
	if err != nil {
		u.printRole("system", err.Error()+". Use /land [--on BRANCH] [--no-test] [MESSAGE].\n")
		return nil
	}
	u.printRole("system", "Landing: catching up with origin, then testing and pushing…\n")
	_, err = u.requestTracked(chatLandMethod, request, chatPending{action: request.flags(),
		deadline: time.Now().Add(chatLandAttempts * (chatTestTimeout + chatLandGitTime))})
	return err
}

func (u *chatUI) acceptChatLand(m appMessage, p chatPending) {
	defer u.refreshGitDiff()
	if m.Error != nil {
		u.printRole("system", "Could not land: "+chatText(m.Error.Message)+"\n")
		return
	}
	var result chatLandResult
	_ = json.Unmarshal(m.Result, &result)
	again := strings.TrimSpace("/land " + p.action)
	if result.Before != "" {
		u.printRole("system", "This workspace's commits did not fit onto "+result.Target+" one by one, so their changes are uncommitted now. "+
			"As they were: "+result.Before+".\n")
	}
	switch {
	case len(result.Conflicts) > 0:
		files := strings.Join(result.Conflicts, ", ")
		u.printRole("system", "Not landed: this workspace conflicts with "+result.Target+" in "+chatText(files)+". Asking the agent to resolve them; then "+again+" again.\n")
		u.sendChatFixPrompt(chatLandConflictPrompt(result))
	case result.Changes != nil:
		if !u.threadReady {
			u.printRole("system", "No conversation is open to write the commit message; use "+again+" MESSAGE.\n")
			return
		}
		u.landing = p.action
		u.printRole("system", "Asking the agent for a commit message…\n")
		if err := u.askChatSide(chatSideLand, chatCommitQuestion(*result.Changes)); err != nil {
			u.printRole("system", "Could not ask for a commit message: "+err.Error()+"\n")
		}
	case result.Nothing:
		u.printRole("system", "Nothing to land: "+result.Target+" has all of this workspace's work.\n")
	case result.Commit == "" && result.Test != nil:
		u.printRole("system", "Not landed: the tests do not pass on top of "+result.Target+". Once they do, "+again+" again.\n")
		test, _ := json.Marshal(result.Test)
		u.acceptChatTestResponse(appMessage{Result: test}, chatPending{method: chatTestMethod})
	case result.Commit != "":
		what := result.Commit + " " + result.Subject
		if result.Commits > 1 {
			what = fmt.Sprintf("%d commits, the last %s", result.Commits, what)
		}
		tested := "not tested: " + result.Untested
		if result.Test != nil {
			tested = "tested with `" + result.Test.Command + "`"
		}
		u.printRole("system", "Landed on "+result.Target+": "+chatText(what)+" ("+tested+").\n")
	}
}

func (u *chatUI) acceptChatLandMessage(m appMessage, _ chatPending) {
	answer, problem := chatSideAnswer(m)
	message := cleanChatSideAnswer(answer)
	command := "/land " + u.landing
	if problem != "" || message == "" {
		u.printRole("system", "The agent wrote no commit message"+chatProblem(problem)+"; use "+command+"MESSAGE.\n")
		return
	}
	if chatUIIsInteractive(u) {
		u.prefill = command + message
		u.printRole("system", "The commit message is in the input box: edit it if you like, Enter lands it.\n")
		return
	}
	u.printRole("system", "Commit message:\n"+message+"\n")
	if err := u.runChatLandCommand(u.landing + message); err != nil {
		u.printRole("system", "Could not land: "+err.Error()+"\n")
	}
}

func chatLandConflictPrompt(result chatLandResult) string {
	return fmt.Sprintf("I brought this workspace onto the latest %s and these files conflict:\n\n- %s\n\n"+
		"Between the conflict markers, this workspace's lines come first, then %s's. A binary file has no markers: it is still this workspace's version. "+
		"Resolve each so that both changes keep their purpose, looking at %s's recent commits for theirs, and remove the markers. "+
		"Check that it builds. Do not commit or push: I will do that.",
		result.Target, strings.Join(result.Conflicts, "\n- "), result.Target, "origin/"+result.Target)
}
