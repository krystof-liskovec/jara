package wire

import (
	"fmt"
	"regexp"
	"strings"
)

// SessionConfig is what the CP defines centrally for a session: its MCP
// servers (the global ones, then the workspace's, which win on a name) and
// the Git identity its commits carry. It rides on session.start and is
// sent only to the machine running the session.
type SessionConfig struct {
	MCPServers map[string]MCPServer `json:"mcp_servers,omitempty"`
	GitName    string               `json:"git_name,omitempty"`
	GitEmail   string               `json:"git_email,omitempty"`
}

// MCPServer is one MCP server: a command for stdio, or a URL for
// streamable HTTP.
type MCPServer struct {
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// MCPServerLimit is how many servers one list may hold.
const MCPServerLimit = 64

var mcpNameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidateMCPServers checks a list of servers.
func ValidateMCPServers(servers map[string]MCPServer) error {
	if len(servers) > MCPServerLimit {
		return fmt.Errorf("at most %d MCP servers are allowed", MCPServerLimit)
	}
	for name, server := range servers {
		if err := ValidateMCPServer(name, server); err != nil {
			return err
		}
	}
	return nil
}

// ValidateMCPServer checks one named server.
func ValidateMCPServer(name string, server MCPServer) error {
	switch {
	case !mcpNameRE.MatchString(name):
		return fmt.Errorf("MCP server name %q may use only letters, digits, - and _", name)
	case name == "jara":
		return fmt.Errorf("the name jara belongs to Jara's delegation server")
	case (server.Command == "") == (server.URL == ""):
		return fmt.Errorf("MCP server %s needs either a command or a URL", name)
	case server.URL != "" && (len(server.Args) > 0 || len(server.Env) > 0):
		return fmt.Errorf("MCP server %s has a URL, so it takes headers instead of arguments or env", name)
	case server.Command != "" && len(server.Headers) > 0:
		return fmt.Errorf("MCP server %s runs a command, so it takes env instead of headers", name)
	case server.URL != "" && !strings.HasPrefix(server.URL, "http://") && !strings.HasPrefix(server.URL, "https://"):
		return fmt.Errorf("MCP server %s URL must start with http:// or https://", name)
	}
	values := append([]string{server.Command, server.URL}, server.Args...)
	for _, m := range []map[string]string{server.Env, server.Headers} {
		for key, value := range m {
			values = append(values, key, value)
		}
	}
	for _, value := range values {
		if strings.ContainsRune(value, 0) {
			return fmt.Errorf("MCP server %s settings cannot contain NUL bytes", name)
		}
	}
	return nil
}
