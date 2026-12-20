package jara

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// /mcp asks the agent which MCP servers this conversation has loaded. The
// control plane defines them (jara-cp mcp); a session loads them when it
// starts.

func isChatMCPCommand(line string) bool {
	return line == "/mcp" || strings.HasPrefix(line, "/mcp ")
}

const chatMCPStatusMethod = "mcpServerStatus/list"

func (u *chatUI) runChatMCPCommand(string) error {
	if text := "MCP servers are defined on the control plane: jara-cp mcp add|remove NAME [--workspace W]. Sessions load them when they start.\n\n"; !u.noteInfoReport("mcp", text) {
		u.printRole("system", text)
	}
	if !u.threadReady || u.chatOffline() {
		u.noteInfoReport("mcp", "No conversation is open to ask about its servers.\n")
		return nil
	}
	id, err := u.c.request(chatMCPStatusMethod, map[string]any{"threadId": u.thread, "detail": "toolsAndAuthOnly", "limit": 100})
	if err != nil {
		return err
	}
	if u.pending == nil {
		u.pending = map[string]chatPending{}
	}
	u.pending[id] = chatPending{method: chatMCPStatusMethod, deadline: time.Now().Add(time.Minute), threadID: u.thread}
	return nil
}

// acceptChatMCPStatus shows the servers the agent has loaded, its own
// configuration's included.
func (u *chatUI) acceptChatMCPStatus(m appMessage) {
	if m.Error != nil {
		if text := "Could not ask the agent about its MCP servers: " + chatText(m.Error.Message) + "\n"; !u.noteInfoReport("mcp", text) {
			u.printRole("system", text)
		}
		return
	}
	var result struct {
		Data []struct {
			Name          string                     `json:"name"`
			RuntimeStatus string                     `json:"runtimeStatus"`
			AuthStatus    string                     `json:"authStatus"`
			Tools         map[string]json.RawMessage `json:"tools"`
			ToolsError    string                     `json:"toolsError"`
		} `json:"data"`
		Started *bool `json:"started"`
	}
	_ = json.Unmarshal(m.Result, &result)
	var b strings.Builder
	b.WriteString("### Loaded in this conversation\n")
	switch {
	case result.Started != nil && !*result.Started:
		b.WriteString("Claude Code reports its servers once the first turn starts it.\n")
	case len(result.Data) == 0:
		b.WriteString("No MCP servers.\n")
	}
	for _, server := range result.Data {
		notes := []string{chatMCPStatusName(server.RuntimeStatus)}
		if len(server.Tools) > 0 {
			notes = append(notes, chatCount(len(server.Tools), "tool"))
		}
		if server.AuthStatus == "notLoggedIn" {
			notes = append(notes, "not logged in")
		}
		if server.ToolsError != "" {
			notes = append(notes, chatText(server.ToolsError))
		}
		b.WriteString("- `" + chatText(server.Name) + "` " + strings.Join(slices.DeleteFunc(notes, func(s string) bool { return s == "" }), " · ") + "\n")
	}
	if !u.noteInfoReport("mcp", b.String()) {
		u.printRole("system", b.String())
	}
}

func chatMCPStatusName(status string) string {
	switch status {
	case "notStarted":
		return "not started"
	case "authenticationRequired":
		return "needs sign-in"
	}
	return chatText(status)
}

func chatCount(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", count, noun)
}
