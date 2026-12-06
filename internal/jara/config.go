package jara

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
)

const Version = "0.1.0-dev"
const Protocol = 1

type Remote struct {
	Host     string `json:"host"`
	Port     int    `json:"port,omitempty"`
	User     string `json:"user,omitempty"`
	Identity string `json:"identity,omitempty"`
	Editor   string `json:"editor,omitempty"`
	Agent    string `json:"agent,omitempty"`
	// Standby makes the remote receive the primary's checkpoints; PeerHost
	// is the address other hosts reach it at, when it differs from yours.
	Standby  bool   `json:"standby,omitempty"`
	PeerHost string `json:"peer_host,omitempty"`
	// KnownHosts pins the host keys of a remote learned by joining a Jara
	// network (jara join), instead of the user's known_hosts.
	KnownHosts string `json:"known_hosts,omitempty"`
	// Command runs Jara on the host when it is not `jara` on the PATH of a
	// noninteractive SSH session: the launcher of a direct install
	// (jara setup → install, see host_install.go).
	Command string `json:"command,omitempty"`
}
type Binding struct {
	Remote    string `json:"remote"`
	Workspace string `json:"workspace"`
	// Runner and Epoch, when set, are the runner lease the device writes
	// under: the host refuses its writes once another machine took over.
	Runner string `json:"-"`
	Epoch  int64  `json:"-"`
}
type HostDeployment struct {
	Name           string `json:"name,omitempty"`
	Admin          Remote `json:"admin"`
	Directory      string `json:"directory"`
	ServiceKeyMode string `json:"service_key_mode,omitempty"`
}

func deploymentName(alias string, deployment HostDeployment) string {
	if deployment.Name != "" {
		return deployment.Name
	}
	return alias
}

func guidedDeploymentDirectory(name string) string { return ".jara-deploy-" + name }

func validGuidedDeploymentDirectory(name, directory string) bool {
	return directory == guidedDeploymentDirectory(name) || directory == "jara-deploy-"+name
}

type Config struct {
	Default         string                    `json:"default,omitempty"`
	Editor          string                    `json:"editor,omitempty"`
	Agent           string                    `json:"agent,omitempty"`
	WorkspaceAgents map[string]string         `json:"workspace_agents,omitempty"`
	Remotes         map[string]Remote         `json:"remotes"`
	Order           []string                  `json:"order,omitempty"` // remote ranking; see rankedRemotes
	Bindings        map[string]Binding        `json:"bindings"`
	Associations    map[string]Binding        `json:"associations"`
	HostDeployments map[string]HostDeployment `json:"host_deployments,omitempty"`
	EditorCommands  map[string][]string       `json:"editor_commands,omitempty"`
	// MCPServers is the MCP server list Jara shares with this device and
	// every remote; MCPSynced remembers what each remote last received.
	MCPServers map[string]sharedMCPServer `json:"mcp_servers,omitempty"`
	MCPSynced  map[string]string          `json:"mcp_synced,omitempty"`
	// DeviceCallable lets other devices start and join agent sessions on
	// this one through its remote hosts (jara device allow).
	DeviceCallable bool `json:"device_callable,omitempty"`
	// original is the file this configuration was read from, so saving
	// can merge in what other commands changed meanwhile.
	original []byte
}

var nameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
var sshUserRE = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

func validSSHUser(name string) bool { return sshUserRE.MatchString(name) && name != "root" }

func configPath() (string, error) {
	if p := os.Getenv("JARA_CONFIG"); p != "" {
		return p, nil
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "jara", "config.json"), nil
}
func readConfig() (Config, error) {
	c := Config{Remotes: map[string]Remote{}, Bindings: map[string]Binding{}, Associations: map[string]Binding{}, HostDeployments: map[string]HostDeployment{}}
	p, err := configPath()
	if err != nil {
		return c, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err = json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("read %s: %w", p, err)
	}
	c.original = b
	if c.Remotes == nil {
		c.Remotes = map[string]Remote{}
	}
	if c.Bindings == nil {
		c.Bindings = map[string]Binding{}
	}
	if c.Associations == nil {
		c.Associations = map[string]Binding{}
	}
	return c, nil
}
func saveConfig(c Config) error {
	p, err := configPath()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	unlock, err := fsutil.LockFile(p+".flock", 10*time.Second)
	if errors.Is(err, fsutil.ErrLockTimeout) {
		return fmt.Errorf("configuration is being updated by another command; retry")
	}
	if err != nil {
		return err
	}
	defer unlock()
	current, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if bytes.Equal(current, c.original) {
		return fsutil.WriteJSON(p, c)
	}
	// Another command saved since this one read the file: keep its changes.
	mine, err := json.Marshal(c)
	if err != nil {
		return err
	}
	merged, err := mergeConfigChanges(c.original, mine, current)
	if err != nil {
		return err
	}
	var out Config
	if err = json.Unmarshal(merged, &out); err != nil {
		return err
	}
	return fsutil.WriteJSON(p, out)
}

func validateRemote(r Remote) error {
	if r.Host == "" || r.Host[0] == '-' {
		return fmt.Errorf("host or SSH alias is required")
	}
	for _, s := range []string{r.Host, r.User} {
		for _, ch := range s {
			if ch <= 32 || ch == 127 {
				return fmt.Errorf("host and user must not contain whitespace or control characters")
			}
		}
	}
	if r.Port < 0 || r.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	return validRemoteCommand(r.Command)
}

// validRemoteCommand accepts an absolute path to Jara on the host, or none.
func validRemoteCommand(command string) error {
	if command == "" {
		return nil
	}
	if !strings.HasPrefix(command, "/") || strings.ContainsFunc(command, func(ch rune) bool { return ch < 32 || ch == 127 }) {
		return fmt.Errorf("the host's Jara command must be an absolute path")
	}
	return nil
}
