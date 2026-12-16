package jara

import (
	"sort"

	"krystof.liskovec/jara/internal/wire"
)

// What `jara client import` takes from this machine's Jara 1 setup.

// Jara1Settings returns the MCP servers Jara 1 shared everywhere and the
// Git identity, and the names of servers it limited to some places.
func Jara1Settings() (wire.SessionConfig, []string, error) {
	c, err := readConfig()
	if err != nil {
		return wire.SessionConfig{}, nil, err
	}
	out := wire.SessionConfig{MCPServers: map[string]wire.MCPServer{}}
	var skipped []string
	for name, server := range c.MCPServers {
		if len(server.On) > 0 {
			skipped = append(skipped, name)
			continue
		}
		out.MCPServers[name] = server.mcpServer
	}
	sort.Strings(skipped)
	if identity, err := readGitIdentity(); err == nil {
		out.GitName, out.GitEmail = identity.Name, identity.Email
	}
	return out, skipped, nil
}

// Jara1Folders lists the folders Jara 1 attached to remotes.
func Jara1Folders() []string {
	c, err := readConfig()
	if err != nil {
		return nil
	}
	var out []string
	for root := range c.Bindings {
		out = append(out, root)
	}
	for root := range c.Associations {
		out = append(out, root)
	}
	return out
}
