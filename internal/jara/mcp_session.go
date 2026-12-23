package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/protocol"
)

// Besides delegation, Jara's MCP server has tools that act on the session's
// workspace. It asks the session to do the work, over the session's socket.
// A delegated task does not get them: its work goes back to the agent that
// asked for it.
var sessionTools = []struct {
	tool func() map[string]any
	call func(arguments json.RawMessage) (string, error)
}{
	{landTool, callLand},
	{workspaceStatusTool, callWorkspaceStatus},
	{bringTool, callBring},
	{laterTool, callLater},
}

// agentTools are the tools Jara gives the agent this server runs for.
func agentTools() []map[string]any {
	tools := delegationTools()
	if os.Getenv("JARA_TASK_ID") == "" {
		for _, t := range sessionTools {
			tools = append(tools, t.tool())
		}
	}
	return tools
}

func callAgentTool(name string, arguments json.RawMessage) (string, error) {
	for _, t := range sessionTools {
		if t.tool()["name"] != name {
			continue
		}
		if os.Getenv("JARA_TASK_ID") != "" {
			return "", fmt.Errorf("a delegated task cannot use %s; finish the work here, and the agent that delegated it goes on from there", name)
		}
		return t.call(arguments)
	}
	return callDelegationTool(name, arguments)
}

// chatAgentSetting says whether the user lets agents use a tool in a
// workspace, in a file next to the session's.
type chatAgentSetting struct {
	AgentsOff bool `json:"agentsOff"`
}

// agentsMay reads the setting; one that cannot be read means no.
func agentsMay(path string) bool {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	var setting chatAgentSetting
	return err == nil && json.Unmarshal(data, &setting) == nil && !setting.AgentsOff
}

func setAgentsMay(path string, on bool) error {
	return fsutil.WriteJSON(path, chatAgentSetting{AgentsOff: !on})
}

// askSession attaches to the session that started the agent as a window
// does, for one request.
func askSession(method string, params any, timeout time.Duration, result any) error {
	socket := os.Getenv(sessionSocketEnv)
	if socket == "" {
		return errors.New("this works only in a Jara session")
	}
	conn, err := net.DialTimeout("unix", socket, 5*time.Second)
	if err != nil {
		return fmt.Errorf("reach the session: %w", err)
	}
	defer func() {
		_, _ = conn.Write([]byte(`{"method":"jara/detach"}` + "\n")) // the session goes on
		conn.Close()
	}()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	const id = `"agent-tool"`
	request, err := json.Marshal(map[string]any{"id": json.RawMessage(id), "method": method, "params": params})
	if err != nil {
		return err
	}
	if _, err = conn.Write(append(request, '\n')); err != nil {
		return err
	}
	lines := protocol.NewLineScanner(conn)
	for lines.Scan() { // the session's events come too
		var m appMessage
		if json.Unmarshal(lines.Bytes(), &m) != nil || m.Method != "" || string(m.ID) != id {
			continue
		}
		if m.Error != nil {
			return errors.New(m.Error.Message)
		}
		return json.Unmarshal(m.Result, result)
	}
	return errors.New("the session gave no answer; look at git log and git status for how far it got")
}
