package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/protocol"
)

// The land tool lets the session's agent land its work as /land does. The
// tool server asks the session, which has the environment Git and the tests
// need, and which holds agents to less than the user: tests always run, only
// the default branch, and not where the user turned it off.

const (
	chatLandAgentMethod  = "jara/git/land/agent"
	chatLandAgentsMethod = "jara/git/land/agents" // the user's setting
)

type chatLandSetting struct {
	AgentsOff bool `json:"agentsOff"`
}

func (env chatWorkflowEnv) landFile() string {
	return strings.TrimSuffix(env.paths.state, ".json") + ".land.json"
}

// agentsMayLand reads the setting; one that cannot be read means no.
func (env chatWorkflowEnv) agentsMayLand() bool {
	data, err := os.ReadFile(env.landFile())
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	var setting chatLandSetting
	return err == nil && json.Unmarshal(data, &setting) == nil && !setting.AgentsOff
}

func init() {
	// The agent asks in its own turn, so the session is busy.
	chatWorkflowHandlers[chatLandAgentMethod] = chatWorkflowHandler{handle: func(env chatWorkflowEnv, params json.RawMessage) (any, error) {
		var request struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, errors.New("invalid land request")
		}
		if !env.agentsMayLand() {
			return nil, errors.New("the user turned landing by agents off in this workspace; leave the work here and tell them it is ready for /land")
		}
		return landChat(env, chatLandRequest{Message: request.Message})
	}}
	chatWorkflowHandlers[chatLandAgentsMethod] = chatWorkflowHandler{handle: func(env chatWorkflowEnv, params json.RawMessage) (any, error) {
		var request struct {
			Set string `json:"set"`
		}
		_ = json.Unmarshal(params, &request)
		if request.Set != "" {
			if err := fsutil.WriteJSON(env.landFile(), chatLandSetting{AgentsOff: request.Set == "off"}); err != nil {
				return nil, err
			}
		}
		return map[string]bool{"on": env.agentsMayLand()}, nil
	}}
	chatWorkflowReplies[chatLandAgentsMethod] = chatWorkflowReply{"The landing setting", func(u *chatUI, m appMessage, _ chatPending) {
		var result struct {
			On bool `json:"on"`
		}
		switch {
		case m.Error != nil:
			u.printRole("system", "Could not change who may land: "+chatText(m.Error.Message)+"\n")
		case json.Unmarshal(m.Result, &result) == nil && result.On:
			u.printRole("system", "Agents may land this workspace's work on the main branch, after its tests pass. /land agents off stops that.\n")
		default:
			u.printRole("system", "Agents may not land in this workspace; only your /land does. /land agents on allows it.\n")
		}
	}}
}

// agentTools are the tools Jara gives the agent this server runs for. A
// delegated task cannot land: its work goes back to the agent that asked.
func agentTools() []map[string]any {
	tools := delegationTools()
	if os.Getenv("JARA_TASK_ID") != "" {
		return tools
	}
	return append(tools, map[string]any{"name": "land", "title": "Land on the main branch",
		"description": "Get this workspace's finished work onto the main branch: catches up with origin, runs the tests, commits all uncommitted changes and pushes. " +
			"Use it only when the user asked for the work to be landed, merged, shipped or pushed, or told you to do so when done. It replaces git fetch, merge, rebase, commit and push. " +
			"If it reports a conflict or failing tests, nothing was pushed: fix that and call it again. Others' work may change files here, so read a file again before editing it.",
		"inputSchema": schema(map[string]any{"message": map[string]any{"type": "string",
			"description": "Commit message for the uncommitted changes, in the repository's style: a summary line, then why if needed. Commits you made already keep theirs."}}, "message")})
}

func callAgentTool(name string, raw json.RawMessage) (string, error) {
	if name != "land" {
		return callDelegationTool(name, raw)
	}
	if os.Getenv("JARA_TASK_ID") != "" {
		return "", errors.New("a delegated task cannot land; finish the work here, and the agent that delegated it merges it")
	}
	var args struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(args.Message) == "" {
		return "", errors.New("give a commit message")
	}
	socket := os.Getenv(sessionSocketEnv)
	if socket == "" {
		return "", errors.New("land works only in a Jara session")
	}
	result, err := askSessionToLand(socket, args.Message)
	if err != nil {
		return "", err
	}
	return describeLanding(result)
}

// askSessionToLand attaches to the session as a window does, for the one
// request.
func askSessionToLand(socket, message string) (chatLandResult, error) {
	var result chatLandResult
	conn, err := net.DialTimeout("unix", socket, 5*time.Second)
	if err != nil {
		return result, fmt.Errorf("reach the session: %w", err)
	}
	defer func() {
		_, _ = conn.Write([]byte(`{"method":"jara/detach"}` + "\n")) // the session goes on
		conn.Close()
	}()
	_ = conn.SetDeadline(time.Now().Add(chatLandAttempts * (chatTestTimeout + chatLandGitTime)))
	id := json.RawMessage(`"land"`)
	request, err := json.Marshal(map[string]any{"id": id, "method": chatLandAgentMethod, "params": map[string]string{"message": message}})
	if err != nil {
		return result, err
	}
	if _, err = conn.Write(append(request, '\n')); err != nil {
		return result, err
	}
	lines := protocol.NewLineScanner(conn)
	for lines.Scan() { // the session's events come too
		var m appMessage
		if json.Unmarshal(lines.Bytes(), &m) != nil || m.Method != "" || string(m.ID) != string(id) {
			continue
		}
		if m.Error != nil {
			return result, errors.New(m.Error.Message)
		}
		return result, json.Unmarshal(m.Result, &result)
	}
	return result, errors.New("the session ended before it had landed; look at git log and git status")
}

// describeLanding tells the agent how it went; what it has to fix first is
// an error.
func describeLanding(result chatLandResult) (string, error) {
	kept := ""
	if result.Before != "" {
		kept = "\nThe checkout's own commits did not fit there one by one: their changes are uncommitted now, and the commits are kept at " + result.Before + "."
	}
	switch {
	case len(result.Conflicts) > 0:
		return "", fmt.Errorf("Not landed, nothing pushed. The checkout is on the latest %s now and these files conflict:\n- %s%s\n"+
			"Between the markers, your lines come first, then %s's; a binary file has no markers and is your version. "+
			"Resolve them so that both changes keep their purpose, then call land again",
			result.Target, strings.Join(result.Conflicts, "\n- "), kept, result.Target)
	case result.Nothing:
		return "Nothing to land: " + result.Target + " has all of this work.", nil
	case result.Commit != "":
		tested := "No tests ran: " + result.Untested + "."
		if result.Test != nil {
			tested = "Tests passed: " + result.Test.Command + "."
		}
		return fmt.Sprintf("Landed %d commit(s) on %s, the last %s %s. %s%s", result.Commits, result.Target, result.Commit, result.Subject, tested, kept), nil
	case result.Test != nil:
		how := fmt.Sprintf("exited with status %d", result.Test.ExitCode)
		if result.Test.TimedOut {
			how = "did not finish in time"
		} else if result.Test.Error != "" {
			how = "could not run: " + result.Test.Error
		}
		return "", fmt.Errorf("Not landed, nothing committed or pushed. On top of the latest %s, `%s` %s:\n\n%s%s\n\nFix the cause, then call land again",
			result.Target, result.Test.Command, how, result.Test.Output, kept)
	}
	return "", errors.New("not landed: the uncommitted changes need a commit message")
}
