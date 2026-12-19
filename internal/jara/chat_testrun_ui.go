package jara

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// /test [COMMAND] runs the tests in the session (chat_testrun.go); when they
// fail, their output goes to the agent with a request to fix them.
// /test set COMMAND remembers the command for this workspace; /test set
// alone forgets it.

const (
	chatTestMethod    = "jara/test"
	chatTestSetMethod = "jara/test/set"
)

func init() {
	chatExtraCommands["/test"] = (*chatUI).runChatTestCommand
	chatWorkflowHandlers[chatTestMethod] = chatWorkflowHandler{refuseBusy: true, handle: func(env chatWorkflowEnv, params json.RawMessage) (any, error) {
		var request struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(params, &request)
		return runChatTests(env.testFile(), env.cwd, request.Command)
	}}
	chatWorkflowHandlers[chatTestSetMethod] = chatWorkflowHandler{handle: func(env chatWorkflowEnv, params json.RawMessage) (any, error) {
		var request struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(params, &request)
		return struct{}{}, setChatTestCommand(env.testFile(), request.Command)
	}}
	chatWorkflowReplies[chatTestMethod] = chatWorkflowReply{"The tests", (*chatUI).acceptChatTestResponse}
	chatWorkflowReplies[chatTestSetMethod] = chatWorkflowReply{"Setting the test command", (*chatUI).acceptChatTestResponse}
}

func (u *chatUI) runChatTestCommand(args string) error {
	if rest, ok := strings.CutPrefix(args, "set"); ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
		if !u.persistentSession {
			u.printRole("system", "/test works in a Jara session.\n")
			return nil
		}
		command := strings.TrimSpace(rest)
		_, err := u.requestTracked(chatTestSetMethod, map[string]string{"command": command}, chatPending{action: command})
		return err
	}
	if !u.chatWorkflowReady("/test") {
		return nil
	}
	u.printRole("system", "Running the tests…\n")
	_, err := u.requestTracked(chatTestMethod, map[string]string{"command": args}, chatPending{deadline: time.Now().Add(chatTestTimeout + time.Minute)})
	return err
}

func (u *chatUI) acceptChatTestResponse(m appMessage, p chatPending) {
	if p.method == chatTestSetMethod {
		switch {
		case m.Error != nil:
			u.printRole("system", "Could not set the test command: "+chatText(m.Error.Message)+"\n")
		case p.action == "":
			u.printRole("system", "Forgot the test command; /test finds one from the project's files again.\n")
		default:
			u.printRole("system", "/test runs `"+p.action+"` in this workspace from now on.\n")
		}
		return
	}
	if m.Error != nil {
		u.printRole("system", "Could not run the tests: "+chatText(m.Error.Message)+"\n")
		return
	}
	var result chatTestResult
	_ = json.Unmarshal(m.Result, &result)
	took := (time.Duration(result.DurationMS) * time.Millisecond).Round(time.Second)
	command := "`" + result.Command + "`"
	if result.Source != "given" && result.Source != "remembered" && result.Source != "" {
		command += " (from " + result.Source + ")"
	}
	switch {
	case result.Error != "":
		u.printRole("system", "Could not run "+command+": "+result.Error+"\n")
	case result.TimedOut:
		u.printRole("system", fmt.Sprintf("The tests did not finish within %d minutes: %s\n%s\n", int(chatTestTimeout.Minutes()), command, chatLastLines(result.Output, 15)))
	case result.ExitCode == 0:
		u.printRole("system", fmt.Sprintf("Tests passed: %s in %s.\n", command, took))
	default:
		u.printRole("system", fmt.Sprintf("Tests failed: %s exited with status %d after %s. Asking the agent to fix them.\n%s\n",
			command, result.ExitCode, took, chatLastLines(result.Output, 15)))
		u.sendChatFixPrompt(chatTestFixPrompt(result))
	}
}

func chatTestFixPrompt(result chatTestResult) string {
	return fmt.Sprintf("The tests fail. I ran `%s` in the workspace and it exited with status %d. This is the end of its output:\n\n```\n%s\n```\n\n"+
		"Find the cause and fix it; change the tests only if they are wrong. Then run `%s` again to confirm they pass.",
		result.Command, result.ExitCode, strings.TrimRight(result.Output, "\n"), result.Command)
}

// sendChatFixPrompt sends prompt, or queues it while a turn runs.
func (u *chatUI) sendChatFixPrompt(prompt string) {
	if !u.busy {
		if err := u.sendPrompt(prompt); err != nil {
			u.printRole("system", "Could not send the failure to the agent: "+err.Error()+"\n")
		}
		return
	}
	if err := u.queuePromptIn(u.thread, prompt, nil, false); err != nil {
		u.printRole("system", "Could not queue the failure for the agent: "+err.Error()+"\n")
	}
}

// chatLastLines is the last n lines of text.
func chatLastLines(text string, n int) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
