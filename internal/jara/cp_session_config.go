package jara

import (
	"encoding/json"
	"errors"
	"os"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/wire"
)

// A session the control plane starts gets the CP's central settings (its
// MCP servers and Git identity) in a file beside its daemon's own files.
// The daemon names the file in cpSessionEnv, so the agent server it starts
// reads the servers from it, and exports the Git identity to everything it
// runs. The file stays for the next session started offline.
const cpSessionEnv = "JARA_CP_SESSION"

// writeSessionConfig saves what the CP sent for workspace's next session;
// nil (a CP that sends none) removes an older one.
func writeSessionConfig(workspace string, c *wire.SessionConfig) error {
	paths, err := chatDaemonPathSet(workspace)
	if err != nil {
		return err
	}
	if c == nil {
		if err = os.Remove(paths.cp); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return fsutil.WritePrivateFile(paths.cp, data)
}

func readSessionConfig(path string) (wire.SessionConfig, error) {
	var c wire.SessionConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(data, &c)
}

// applySessionConfig makes this daemon, and what it starts, use the CP's
// settings for its workspace when it has them.
func applySessionConfig(paths chatDaemonPaths) error {
	c, err := readSessionConfig(paths.cp)
	if errors.Is(err, os.ErrNotExist) {
		return os.Unsetenv(cpSessionEnv)
	}
	if err != nil {
		return err
	}
	if err = os.Setenv(cpSessionEnv, paths.cp); err != nil {
		return err
	}
	for name, value := range map[string]string{
		"GIT_AUTHOR_NAME": c.GitName, "GIT_COMMITTER_NAME": c.GitName,
		"GIT_AUTHOR_EMAIL": c.GitEmail, "GIT_COMMITTER_EMAIL": c.GitEmail,
	} {
		if value != "" {
			if err = os.Setenv(name, value); err != nil {
				return err
			}
		}
	}
	return nil
}

// sessionMCPServers adds the CP's servers for this session to the host's
// own; the CP's win on a name.
func sessionMCPServers(servers mcpServers) (mcpServers, error) {
	path := os.Getenv(cpSessionEnv)
	if path == "" {
		return servers, nil
	}
	c, err := readSessionConfig(path)
	if errors.Is(err, os.ErrNotExist) {
		return servers, nil
	}
	if err != nil {
		return nil, err
	}
	merged := mcpServers{}
	for name, server := range servers {
		merged[name] = server
	}
	for name, server := range c.MCPServers {
		merged[name] = server
	}
	return merged, validateMCPServers(merged)
}
