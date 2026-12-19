// Package machine is the machine side of v2, for both roles: joining a
// control plane with an invite code, and keeping the link to it. A worker
// runs it as `jara worker run`; a client inside its `jara daemon`.
package machine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/sshkey"
	"krystof.liskovec/jara/internal/termout"
)

// Config is what a machine knows about its control plane.
type Config struct {
	MachineID string   `json:"machine_id"`
	Name      string   `json:"name"`
	Role      string   `json:"role"`
	Addresses []string `json:"addresses"`
	User      string   `json:"user"`
	HostKeys  []string `json:"host_keys"`
}

// Dir holds the machine's configuration, key and pinned host keys.
func Dir() string {
	if p := os.Getenv("JARA_MACHINE_HOME"); p != "" {
		return p
	}
	return filepath.Join(fsutil.DataRoot(), "machine")
}

func configPath(dir string) string     { return filepath.Join(dir, "config.json") }
func keyPath(dir string) string        { return filepath.Join(dir, "machine_ed25519") }
func knownHostsPath(dir string) string { return filepath.Join(dir, "known_hosts") }

// ErrNotJoined means this machine has not joined a control plane.
var ErrNotJoined error = termout.Fail("This machine has not joined a control plane",
	"Join one with `jara join CODE`, a code from `jara cp invite` on the control plane's host")

// Load reads the configuration.
func Load(dir string) (Config, error) {
	var c Config
	data, err := os.ReadFile(configPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return c, ErrNotJoined
	}
	if err != nil {
		return c, err
	}
	if err = json.Unmarshal(data, &c); err != nil || c.MachineID == "" || len(c.Addresses) == 0 {
		return c, termout.Fail("The machine configuration "+configPath(dir)+" is damaged",
			"Join again with `jara join CODE --replace`, or start over with `jara leave`")
	}
	return c, nil
}

func save(dir string, c Config) error {
	return fsutil.WriteJSON(configPath(dir), c)
}

// forget removes what joining wrote, keeping the key.
func forget(dir string) error {
	return errors.Join(ignoreMissing(os.Remove(configPath(dir))), ignoreMissing(os.Remove(knownHostsPath(dir))))
}

func ignoreMissing(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// ensureKey returns the machine's public key, creating the key pair.
func ensureKey(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	data, err := os.ReadFile(keyPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		key, err := sshkey.Generate()
		if err != nil {
			return "", err
		}
		if err = fsutil.WritePrivateFile(keyPath(dir), sshkey.PrivatePEM(key, "jara-machine")); err != nil {
			return "", err
		}
		return sshkey.Public(key), nil
	}
	if err != nil {
		return "", err
	}
	key, err := sshkey.ParsePrivatePEM(data)
	if err != nil {
		return "", fmt.Errorf("%s: %w", keyPath(dir), err)
	}
	return sshkey.Public(key), nil
}
