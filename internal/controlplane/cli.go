package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"krystof.liskovec/jara/internal/usage"
	"krystof.liskovec/jara/internal/wire"
)

const cpUsage = `jara cp: the control plane, on its host

Setup:
  jara cp run                                   the control plane daemon, under its supervisor
  jara cp upgrade VERSION BINARY                check a release on a copy of the store, then switch to it
  jara cp update [codex|claude VERSION]         look for newer agent versions now, or take one;
                                                every machine switches to them
  jara cp gc [WORKSPACE]                        thin old checkpoints and compact the Git mirrors now
  jara cp config get|set KEY [VALUE]            address, ssh-user, git-name, git-email, codex-version, …

Machines:
  jara cp invite --worker|--client [--name N] [--labels a,b] [--ttl 15m]
  jara cp invites [cancel ID]                   live invitations
  jara cp machines [revoke NAME | label NAME +a -b]
  jara cp keys [add FILE [--name N] [--connect-only] | remove FINGERPRINT]

Workspaces:
  jara cp connect [WORKSPACE]                   the launcher, or a chat window (what phone keys run)
  jara cp workspaces [add NAME ORIGIN [--branch B] [--labels a,b] | branch NAME [NEW] | delete NAME [--yes]]
  jara cp open WORKSPACE [--on MACHINE] [--prompt TEXT]   run it on a worker, or a serving client
  jara cp stop WORKSPACE                        stop its session, release its lease
  jara cp folders CLIENT [add PATH]             a serving client's Git checkouts; add one as a workspace
  jara cp conversations [WORKSPACE | show ID [--json]]

Logins and settings:
  jara cp auth [codex | claude | git HOST | remove NAME]   the logins it holds and lends
  jara cp mcp [add|remove NAME …]               MCP servers sessions get
  jara cp usage [--json]                        the usage limits of its logins

Releases:
  jara cp release                               releases, and the workers' updates to them
  jara cp release publish VERSION BINARY [--arch amd64|arm64]   workers update to it one at a time
  jara cp release retry | force WORKER          resume a stopped rollout, or update a worker now

Access and audit:
  jara cp shell MACHINE                         a login shell on a worker or serving client
  jara cp forward MACHINE PORT [LOCAL_PORT]     its loopback port at 127.0.0.1 here
  jara cp audit                                 the latest audit entries
`

// Main runs `jara cp …` and the commands sshd runs for machines.
func Main(args []string) error {
	home := Home()
	switch args[0] {
	case "_link":
		return linkCommand(args[1:])
	case "_join":
		return joinCommand(args[1:])
	case "_authorized-keys":
		return keysCommand(args[1:])
	}
	args = args[1:]
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Print(cpUsage)
		return nil
	}
	switch args[0] {
	case "serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		err := Serve(ctx, home, log.New(os.Stderr, "", log.LstdFlags))
		if errors.Is(err, ErrUpgrade) {
			stop()
			os.Exit(exitUpgrade)
		}
		return err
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
	case "_check":
		return checkCommand(args[1:])
	case "_health": // a container health check: the daemon answers
		a, err := Admin(home, AdminRequest{Command: "version"})
		if err == nil {
			fmt.Println("control plane", a.Value, "answers")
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
			return fmt.Errorf("use jara cp stop WORKSPACE")
		}
		if _, err := Admin(home, AdminRequest{Command: "stop", Target: args[1]}); err != nil {
			return err
		}
		fmt.Printf("Stopped %s.\n", args[1])
		return nil
	case "audit":
		a, err := Admin(home, AdminRequest{Command: "audit"})
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		for _, e := range slices.Backward(a.Audit) {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", time.Unix(e.At, 0).Format("2006-01-02 15:04:05"), e.Actor, e.Action, e.Target, e.Detail)
		}
		return w.Flush()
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
	return fmt.Errorf("unknown command jara cp %s; see jara cp help", args[0])
}

func inviteCommand(home string, args []string) error {
	f := flag.NewFlagSet("jara cp invite", flag.ContinueOnError)
	worker := f.Bool("worker", false, "invite a worker (a server)")
	client := f.Bool("client", false, "invite a client (a workstation)")
	name := f.String("name", "", "the machine's name")
	labels := f.String("labels", "", "comma-separated labels")
	ttl := f.Duration("ttl", defaultInviteTTL, "how long the code works (at most 1h)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *worker == *client || f.NArg() != 0 {
		return fmt.Errorf("use jara cp invite --worker or --client")
	}
	role := "worker"
	if *client {
		role = "client"
	}
	a, err := Admin(home, AdminRequest{Command: "invite", Role: role, Name: *name, Labels: splitList(*labels), TTL: int64(*ttl / time.Second)})
	if err != nil {
		return err
	}
	fmt.Printf("Invite code for a %s, valid until %s (once):\n\n%s\n\n", role, time.Unix(a.Invite.ExpiresAt, 0).Format("15:04"), a.Code)
	if role == "worker" {
		fmt.Println("On the worker: jara join CODE, or start its container with JARA_JOIN_CODE=CODE.")
	} else {
		fmt.Println("On the workstation: jara join CODE")
	}
	return nil
}

func invitesCommand(home string, args []string) error {
	if len(args) == 2 && args[0] == "cancel" {
		_, err := Admin(home, AdminRequest{Command: "invite-cancel", Target: args[1]})
		return err
	}
	if len(args) != 0 {
		return fmt.Errorf("use jara cp invites, or jara cp invites cancel ID")
	}
	a, err := Admin(home, AdminRequest{Command: "invites"})
	if err != nil {
		return err
	}
	if len(a.Invites) == 0 {
		fmt.Println("No live invitations.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tROLE\tNAME\tEXPIRES")
	for _, i := range a.Invites {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", i.ID, i.Role, i.Name, time.Unix(i.ExpiresAt, 0).Format("15:04"))
	}
	return w.Flush()
}

func machinesCommand(home string, args []string) error {
	switch {
	case len(args) == 2 && args[0] == "revoke":
		a, err := Admin(home, AdminRequest{Command: "revoke", Target: args[1]})
		if err != nil {
			return err
		}
		fmt.Printf("Revoked %s; it must join again with a new code.\n", args[1])
		warnLent(args[1], a.Lent)
		return nil
	case len(args) >= 3 && args[0] == "label":
		return labelCommand(home, args[1], args[2:])
	case len(args) != 0:
		return fmt.Errorf("use jara cp machines [revoke NAME | label NAME +a -b]")
	}
	a, err := Admin(home, AdminRequest{Command: "machines"})
	if err != nil {
		return err
	}
	if len(a.Machines) == 0 {
		fmt.Println("No machines yet: jara cp invite --worker or --client.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tROLE\tSTATE\tJARA\tLABELS\tLAST SEEN")
	for _, m := range a.Machines {
		state := "offline"
		switch {
		case m.RevokedAt != 0:
			state = "revoked"
		case m.Linked:
			state = "online"
		}
		if m.ImageOutdated() {
			state += ", image outdated"
		}
		if m.Serves {
			state += ", serves"
		}
		seen := "never"
		if m.LastSeen != 0 {
			seen = time.Unix(m.LastSeen, 0).Format("2006-01-02 15:04:05")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", m.Name, m.Role, state, m.JaraVersion, strings.Join(m.Labels, ","), seen)
	}
	if err = w.Flush(); err != nil {
		return err
	}
	for _, m := range a.Machines {
		if m.AgentsFailure != "" {
			fmt.Printf("\n%s could not install the new agent versions, so it keeps the ones before: %s\n", m.Name, m.AgentsFailure)
		}
	}
	for _, m := range a.Machines {
		if m.ImageOutdated() && m.RevokedAt == 0 {
			fmt.Printf("\n%s runs in an older worker image than Jara %s needs. Rebuild it from Jara %s's source on its host:\n"+
				"  docker compose -f deploy/compose/worker.yaml up -d --build   (deploy/README.md)\n", m.Name, m.JaraVersion, m.JaraVersion)
			break
		}
	}
	return nil
}

func labelCommand(home, name string, changes []string) error {
	a, err := Admin(home, AdminRequest{Command: "machines"})
	if err != nil {
		return err
	}
	for _, m := range a.Machines {
		if m.Name != name && m.ID != name {
			continue
		}
		labels := slices.Clone(m.Labels)
		for _, change := range changes {
			label := strings.TrimLeft(change, "+-")
			if label == "" || label == change {
				return fmt.Errorf("write labels as +label or -label")
			}
			labels = slices.DeleteFunc(labels, func(l string) bool { return l == label })
			if change[0] == '+' {
				labels = append(labels, label)
			}
		}
		slices.Sort(labels)
		_, err = Admin(home, AdminRequest{Command: "label", Target: m.ID, Labels: labels})
		return err
	}
	return fmt.Errorf("no machine %q", name)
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
		_, err := Admin(home, AdminRequest{Command: "config-set", Key: args[1], Value: args[2]})
		return err
	}
	var b strings.Builder
	for _, key := range slices.Sorted(func(yield func(string) bool) {
		for k := range settings {
			if !yield(k) {
				return
			}
		}
	}) {
		fmt.Fprintf(&b, "\n  %-9s %s", key, settings[key])
	}
	return fmt.Errorf("use jara cp config get|set KEY [VALUE]; settings:%s", b.String())
}

func clientKeysCommand(home string, args []string) error {
	if len(args) > 0 && args[0] == "add" {
		f := flag.NewFlagSet("jara cp keys add", flag.ContinueOnError)
		name := f.String("name", "", "a name for the key")
		connectOnly := f.Bool("connect-only", false, "a phone key that may only run jara connect")
		if len(args) < 2 {
			return fmt.Errorf("use jara cp keys add FILE [--name N] [--connect-only]")
		}
		if err := f.Parse(args[2:]); err != nil {
			return err
		}
		data, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		kind := "owner"
		if *connectOnly {
			kind = "connect-only"
		}
		if *name == "" {
			*name = strings.TrimSuffix(filepath.Base(args[1]), ".pub")
		}
		_, err = Admin(home, AdminRequest{Command: "key-add", Key: string(data), Name: *name, Role: kind})
		return err
	}
	if len(args) == 2 && args[0] == "remove" {
		_, err := Admin(home, AdminRequest{Command: "key-remove", Target: args[1]})
		return err
	}
	a, err := Admin(home, AdminRequest{Command: "keys"})
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "FINGERPRINT\tKIND\tNAME")
	for _, k := range a.Keys {
		fmt.Fprintf(w, "%s\t%s\t%s\n", k.Fingerprint, k.Kind, k.Name)
	}
	return w.Flush()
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
# Machine, invitation and phone keys come from the control plane's store;
# keys in ~%[2]s/.ssh/authorized_keys keep working as before.
Match User %[2]s
    AuthorizedKeysCommand %[1]s _authorized-keys --home %[3]s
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
// prints nothing, so only authorized_keys applies.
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
	conn, err := dial(*home, request{Op: "keys"})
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
