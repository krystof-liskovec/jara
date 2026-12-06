package jara

import (
	"flag"
	"fmt"
	"os"
)

// remoteInstallCommand is `jara remote install NAME`: install Jara directly
// on a machine as a new remote, or update a remote installed that way to
// this CLI's version (its connection is reused unless flags change it).
func remoteInstallCommand(c *Config, args []string) error {
	const usage = "use jara remote install NAME [--host HOST] [--port PORT] [--user USER] [--identity KEY] [-y]"
	if len(args) == 0 || !nameRE.MatchString(args[0]) {
		return fmt.Errorf("%s", usage)
	}
	name := args[0]
	if _, managed := c.HostDeployments[name]; managed {
		return fmt.Errorf("%q runs in Docker; update it with jara deployment upgrade %s", name, name)
	}
	r, known := c.Remotes[name]
	if known && r.Command == "" {
		return fmt.Errorf("%q is not a direct install; choose another name, or jara remote remove %s first", name, name)
	}
	f := flag.NewFlagSet("remote install", flag.ContinueOnError)
	f.StringVar(&r.Host, "host", r.Host, "SSH host or alias")
	f.IntVar(&r.Port, "port", r.Port, "SSH port (default: SSH configuration)")
	f.StringVar(&r.User, "user", r.User, "SSH user")
	f.StringVar(&r.Identity, "identity", r.Identity, "private key path")
	yes := f.Bool("y", false, "install without asking")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("%s", usage)
	}
	if err := validateRemote(r); err != nil {
		return err
	}
	if !*yes {
		action := "Install Jara directly on " + r.Host
		if known {
			action = "Update Jara on " + r.Host + " to this CLI's version"
		}
		ok, err := confirm(action + "? Agents run there as the SSH user, without a container.")
		if err != nil || !ok {
			return err
		}
	}
	r, err := installDirectHost(r, os.Stdout)
	if err != nil {
		return err
	}
	c.Remotes[name] = r
	if !known {
		c.appendRemote(name)
	}
	if c.Default == "" {
		c.Default = name
	}
	if err = saveConfig(*c); err != nil {
		return err
	}
	fmt.Printf("Saved %q. Checking the host...\n", name)
	return doctor(name, r)
}

// hostUpgradeCommand tells how to bring remote name's Jara up to date.
func hostUpgradeCommand(r Remote, name string) string {
	if r.Command != "" {
		return "jara remote install " + name
	}
	return "jara deployment upgrade --remote " + name
}
