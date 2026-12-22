package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/usage"
	"krystof.liskovec/jara/internal/wire"
)

const cpUsage = `jara-cp: the control plane, on its host

Setup:
  jara-cp run                                   the control plane daemon, under its supervisor
  jara-cp upgrade VERSION BINARY                check a release on a copy of the store, then switch to it
  jara-cp update [codex|claude VERSION]         look for newer agent versions now, or take one;
                                                every machine switches to them
  jara-cp gc [WORKSPACE]                        thin old checkpoints and compact the Git mirrors now
  jara-cp config get|set KEY [VALUE]            address, ssh-user, git-name, git-email, codex-version, …

Machines:
  jara-cp invite --worker|--client [--name N] [--labels a,b] [--ttl 15m]
  jara-cp invite --ssh-only [--name N] [--ttl 15m]   a code any SSH app types to pair its key
  jara-cp invites [cancel ID]                   live invitations
  jara-cp machines [revoke NAME | label NAME +a -b]
  jara-cp keys [add FILE|KEY|- [--name N] [--connect-only] | remove FINGERPRINT]

Workspaces:
  jara-cp connect [WORKSPACE]                   the launcher, or a chat window (what SSH-only keys run)
  jara-cp workspaces [add NAME ORIGIN [--branch B] [--labels a,b] | branch NAME [NEW] | delete NAME [--yes]]
  jara-cp open WORKSPACE [--on MACHINE] [--prompt TEXT]   run it on a worker, or a serving client
  jara-cp stop WORKSPACE                        stop its session, release its lease
  jara-cp folders CLIENT [add PATH]             a serving client's Git checkouts; add one as a workspace
  jara-cp conversations [WORKSPACE | show ID [--json]]

Logins and settings:
  jara-cp auth [codex | claude | git HOST | remove NAME]   the logins it holds and lends
  jara-cp mcp [add|remove NAME …]               MCP servers sessions get
  jara-cp usage [--json]                        the usage limits of its logins

Releases:
  jara-cp release                               releases, and the workers' updates to them
  jara-cp release publish VERSION BINARY [--arch amd64|arm64]   workers update to it one at a time
  jara-cp release retry | force WORKER          resume a stopped rollout, or update a worker now

Access and audit:
  jara-cp shell MACHINE                         a login shell on a worker or serving client
  jara-cp forward MACHINE PORT [LOCAL_PORT]     its loopback port at 127.0.0.1 here
  jara-cp audit                                 the latest audit entries
`

// Internal runs the commands other processes give plain jara: those sshd
// runs for machine keys, and three that keep their `jara cp` form because
// they may reach a binary of another release, which must answer them: the
// daemon a supervisor starts (cp serve), the check an upgrade runs (cp
// _check), and an SSH-only key's forced command (cp connect), which the daemon
// writes for the image's binary. handled is false for any other command.
func Internal(args []string) (handled bool, err error) {
	switch args[0] {
	case "_link":
		return true, linkCommand(args[1:])
	case "_join":
		return true, joinCommand(args[1:])
	case "_authorized-keys":
		return true, keysCommand(args[1:])
	case "cp":
		switch {
		case len(args) > 1 && args[1] == "serve":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			err := Serve(ctx, Home(), log.New(os.Stderr, "", log.LstdFlags))
			if errors.Is(err, ErrUpgrade) {
				stop()
				os.Exit(exitUpgrade)
			}
			return true, err
		case len(args) > 1 && args[1] == "_check":
			return true, checkCommand(args[2:])
		case len(args) > 1 && args[1] == "connect":
			return true, connectCommand(Home(), args[2:])
		case len(args) > 1 && args[1] == "pair":
			return true, pairCommand(args[2:])
		}
		return true, termout.Fail("The control plane's commands are `jara-cp …`", "See `jara-cp help`")
	}
	return false, nil
}

// Main runs `jara-cp …`, the owner's commands on the control plane's host.
func Main(args []string) error {
	if len(args) > 1 && (slices.Contains(args[1:], "--help") || slices.Contains(args[1:], "-h")) {
		args = args[:0] // `jara-cp upgrade --help` must not upgrade
	}
	home := Home()
	if err := becomeHomeOwner(home); err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		termout.Stdout().Help(cpUsage)
		return nil
	}
	switch args[0] {
	case "run":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return Supervise(ctx, home, log.New(os.Stderr, "", log.LstdFlags))
	case "upgrade":
		return upgradeCommand(home, args[1:], os.Stdout)
	case "update":
		return agentsUpdateCommand(home, args[1:])
	case "gc":
		return gcCommand(home, args[1:])
	case "shell":
		return shellCommand(home, args[1:])
	case "forward":
		return forwardCommand(home, args[1:])
	case "_health": // a container health check: the daemon answers
		a, err := Admin(home, AdminRequest{Command: "version"})
		if err == nil {
			termout.Stdout().Success("The control plane %s answers", a.Value)
		}
		return err
	case "invite":
		return inviteCommand(home, args[1:])
	case "invites":
		return invitesCommand(home, args[1:])
	case "machines":
		return machinesCommand(home, args[1:])
	case "config":
		return configCommand(home, args[1:])
	case "keys":
		return clientKeysCommand(home, args[1:])
	case "auth":
		return authCommand(home, args[1:])
	case "mcp":
		return mcpCommand(home, args[1:])
	case "folders":
		return foldersCommand(home, args[1:])
	case "workspaces":
		return workspacesCommand(home, args[1:])
	case "open":
		return openCommand(home, args[1:])
	case "connect":
		return connectCommand(home, args[1:])
	case "conversations":
		return conversationsCommand(home, args[1:])
	case "release":
		return releaseCommand(home, args[1:])
	case "stop":
		if len(args) != 2 {
			return termout.Usage("jara-cp stop WORKSPACE")
		}
		if _, err := Admin(home, AdminRequest{Command: "stop", Target: args[1]}); err != nil {
			return err
		}
		termout.Stdout().Success("Stopped %s", args[1])
		return nil
	case "audit":
		a, err := Admin(home, AdminRequest{Command: "audit"})
		if err != nil {
			return err
		}
		table := termout.Stdout().Table("TIME", "ACTOR", "ACTION", "TARGET", "DETAIL")
		for _, e := range slices.Backward(a.Audit) {
			table.Row(time.Unix(e.At, 0).Format("2006-01-02 15:04:05"), e.Actor, e.Action, e.Target, e.Detail)
		}
		table.Flush()
		return nil
	case "usage":
		a, err := Admin(home, AdminRequest{Command: "usage"})
		if err != nil {
			return err
		}
		if len(args) > 1 && args[1] == "--json" {
			return json.NewEncoder(os.Stdout).Encode(a.Usage)
		}
		fmt.Print(usage.Format(*a.Usage, time.Now()))
		return nil
	case "sshd-config":
		return sshdConfig(os.Stdout, home)
	}
	return termout.Fail("Unknown command `jara-cp "+args[0]+"`", "See `jara-cp help`")
}

func configCommand(home string, args []string) error {
	switch {
	case len(args) == 2 && args[0] == "get":
		a, err := Admin(home, AdminRequest{Command: "config-get", Key: args[1]})
		if err == nil {
			fmt.Println(a.Value)
		}
		return err
	case len(args) == 3 && args[0] == "set":
		if _, err := Admin(home, AdminRequest{Command: "config-set", Key: args[1], Value: args[2]}); err != nil {
			return err
		}
		if args[2] == "" {
			termout.Stdout().Success("Cleared %s", args[1])
		} else {
			termout.Stdout().Success("Set %s to %s", args[1], args[2])
		}
		return nil
	}
	hints := []string{"Settings:"}
	keys := slices.Sorted(maps.Keys(settings))
	width := len(slices.MaxFunc(keys, func(a, b string) int { return len(a) - len(b) }))
	for _, key := range keys {
		hints = append(hints, fmt.Sprintf("  %-*s  %s", width, key, settings[key]))
	}
	return termout.Usage("jara-cp config get|set KEY [VALUE]", hints...)
}

func sshdConfig(w io.Writer, home string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	current, err := user.Current()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, `# Install as /etc/ssh/sshd_config.d/jara-cp.conf and reload sshd.
# Machine, invitation and SSH-only keys come from the control plane's store;
# keys in ~%[2]s/.ssh/authorized_keys keep working as before.
Match User %[2]s
    AuthorizedKeysCommand %[1]s _authorized-keys --home %[3]s %%t %%k
    AuthorizedKeysCommandUser %[2]s
    ClientAliveInterval 15
    ClientAliveCountMax 3
`, exe, current.Username, home)
	return err
}

// linkCommand is the forced command of a machine's key: it relays the SSH
// session to the daemon, which runs the link.
func linkCommand(args []string) error {
	f := flag.NewFlagSet("_link", flag.ContinueOnError)
	home := f.String("home", Home(), "")
	machine := f.String("machine", "", "")
	if err := f.Parse(args); err != nil || *machine == "" {
		return fmt.Errorf("jara _link runs only as a machine key's forced command")
	}
	conn, err := dial(*home, request{Op: "link", Machine: *machine})
	if err != nil {
		return err
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(conn, os.Stdin); done <- struct{}{} }()
	go func() { _, _ = io.Copy(os.Stdout, conn); done <- struct{}{} }()
	<-done
	conn.Close()
	return nil
}

// joinCommand is the forced command of an invitation's key: it relays the
// joining machine's request and the daemon's answer.
func joinCommand(args []string) error {
	f := flag.NewFlagSet("_join", flag.ContinueOnError)
	home := f.String("home", Home(), "")
	invite := f.String("invite", "", "")
	if err := f.Parse(args); err != nil || *invite == "" {
		return fmt.Errorf("jara _join runs only as an invitation key's forced command")
	}
	conn, err := dial(*home, request{Op: "join", Invite: *invite})
	if err != nil {
		return err
	}
	defer conn.Close()
	line, err := wire.ReadLine(io.LimitReader(os.Stdin, 64<<10))
	if err != nil {
		return fmt.Errorf("read the join request: %w", err)
	}
	if _, err = conn.Write(append(line, '\n')); err != nil {
		return err
	}
	_, err = io.Copy(os.Stdout, conn)
	return err
}

// keysCommand is sshd's AuthorizedKeysCommand. Without a running daemon it
// prints nothing, so only authorized_keys applies. Given the offered key as
// sshd's %t %k, it passes it on, so an open SSH-only pairing can let it in.
func keysCommand(args []string) error {
	f := flag.NewFlagSet("_authorized-keys", flag.ContinueOnError)
	home := f.String("home", Home(), "")
	if err := f.Parse(args); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	raw, _ := json.Marshal(exe)
	offered := ""
	if f.NArg() == 2 {
		offered = f.Arg(0) + " " + f.Arg(1)
	}
	conn, err := dial(*home, request{Op: "keys", Offered: offered})
	if err != nil {
		return nil
	}
	defer conn.Close()
	if _, err = conn.Write(append(raw, '\n')); err != nil {
		return nil
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, _ = io.Copy(os.Stdout, conn)
	return nil
}
