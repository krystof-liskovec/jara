package controlplane

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/sshkey"
	"krystof.liskovec/jara/internal/termout"
)

// The commands that let machines in and keep them: invitations, the
// machines that joined, and the owner's own keys.

func inviteCommand(home string, args []string) error {
	f := flag.NewFlagSet("jara-cp invite", flag.ContinueOnError)
	worker := f.Bool("worker", false, "invite a worker (a server)")
	client := f.Bool("client", false, "invite a client (a workstation)")
	sshOnly := f.Bool("ssh-only", false, "pair any SSH app's key (a phone's, say): it opens only the launcher")
	name := f.String("name", "", "the machine's name")
	labels := f.String("labels", "", "comma-separated labels")
	ttl := f.Duration("ttl", defaultInviteTTL, "how long the code works (at most 1h)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if countTrue(*worker, *client, *sshOnly) != 1 || f.NArg() != 0 {
		return termout.Usage("jara-cp invite --worker|--client [--name N] [--labels a,b] [--ttl 15m]",
			"Or, for any SSH app: `jara-cp invite --ssh-only [--name N] [--ttl 15m]`")
	}
	if *sshOnly {
		return pairSSHOnlyCommand(home, *name, *ttl)
	}
	role := "worker"
	if *client {
		role = "client"
	}
	a, err := Admin(home, AdminRequest{Command: "invite", Role: role, Name: *name, Labels: splitList(*labels), TTL: int64(*ttl / time.Second)})
	if err != nil {
		return err
	}
	out := termout.Stdout()
	out.Success("Invite code for a %s, valid once until %s:", role, time.Unix(a.Invite.ExpiresAt, 0).Format("15:04"))
	out.Info("")
	out.Info("%s", out.Paint(termout.Bold, a.Code))
	out.Info("")
	if role == "worker" {
		out.Hint("On the worker, run `jara join CODE` with it, or start its container with JARA_JOIN_CODE set to it.")
	} else {
		out.Hint("On the workstation, run `jara join CODE` with it.")
	}
	return nil
}

func countTrue(flags ...bool) (n int) {
	for _, on := range flags {
		if on {
			n++
		}
	}
	return n
}

// pairSSHOnlyCommand opens an SSH-only pairing and says how to use its code.
func pairSSHOnlyCommand(home, name string, ttl time.Duration) error {
	a, err := Admin(home, AdminRequest{Command: "invite", Role: pairingID, Name: name, TTL: int64(ttl / time.Second)})
	if err != nil {
		return err
	}
	out := termout.Stdout()
	out.Success("Pairing code for an SSH app, valid once until %s:", time.Unix(a.Invite.ExpiresAt, 0).Format("15:04"))
	out.Info("")
	out.Info("%s", out.Paint(termout.Bold, a.Code))
	out.Info("")
	target := a.Value
	if target == "" {
		target = "this control plane's SSH address"
	} else if host, port, ok := strings.Cut(target, ":"); ok {
		target = host + ", port " + port
	}
	out.Hint(fmt.Sprintf("In the SSH app (Termius on a phone, …), make a new key and connect with it to %s.", target),
		fmt.Sprintf("Type the code when asked: the key is saved as %s, a key that only opens the launcher.", a.Invite.Name),
		"Until then any key the control plane does not know gets the prompt; `jara-cp invites cancel ssh-only` closes it.")
	return nil
}

func invitesCommand(home string, args []string) error {
	if len(args) == 2 && args[0] == "cancel" {
		if _, err := Admin(home, AdminRequest{Command: "invite-cancel", Target: args[1]}); err != nil {
			return err
		}
		termout.Stdout().Success("Cancelled the invitation %s", args[1])
		return nil
	}
	if len(args) != 0 {
		return termout.Usage("jara-cp invites [cancel ID]")
	}
	a, err := Admin(home, AdminRequest{Command: "invites"})
	if err != nil {
		return err
	}
	out := termout.Stdout()
	if len(a.Invites) == 0 {
		out.Info("No live invitations.")
		return nil
	}
	table := out.Table("ID", "ROLE", "NAME", "EXPIRES")
	for _, i := range a.Invites {
		table.Row(i.ID, i.Role, i.Name, time.Unix(i.ExpiresAt, 0).Format("15:04"))
	}
	table.Flush()
	return nil
}

func machinesCommand(home string, args []string) error {
	switch {
	case len(args) == 2 && args[0] == "revoke":
		a, err := Admin(home, AdminRequest{Command: "revoke", Target: args[1]})
		if err != nil {
			return err
		}
		termout.Stdout().Success("Revoked %s; it must join again with a new code", args[1])
		warnLent(args[1], a.Lent)
		return nil
	case len(args) >= 3 && args[0] == "label":
		return labelCommand(home, args[1], args[2:])
	case len(args) != 0:
		return termout.Usage("jara-cp machines [revoke NAME | label NAME +a -b]")
	}
	a, err := Admin(home, AdminRequest{Command: "machines"})
	if err != nil {
		return err
	}
	out := termout.Stdout()
	if len(a.Machines) == 0 {
		out.Info("No machines yet.")
		out.Hint("Invite one with `jara-cp invite --worker` or `jara-cp invite --client`")
		return nil
	}
	table := out.Table("NAME", "ROLE", "STATE", "JARA", "LABELS", "LAST SEEN")
	for _, m := range a.Machines {
		state := out.Paint(termout.Dim, "offline")
		switch {
		case m.RevokedAt != 0:
			state = out.Paint(termout.Red, "revoked")
		case m.Linked:
			state = out.Paint(termout.Green, "online")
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
		table.Row(m.Name, m.Role, state, m.JaraVersion, strings.Join(m.Labels, ","), seen)
	}
	table.Flush()
	for _, m := range a.Machines {
		if m.AgentsFailure != "" {
			out.Info("")
			out.Warn("%s could not install the new agent versions, so it keeps the ones before", m.Name)
			out.Hint(m.AgentsFailure)
		}
	}
	for _, m := range a.Machines {
		if m.ImageOutdated() && m.RevokedAt == 0 {
			out.Info("")
			out.Warn("%s runs in an older worker image than Jara %s needs", m.Name, m.JaraVersion)
			out.Hint("Rebuild it from Jara "+m.JaraVersion+"'s source on its host (deploy/README.md):",
				"`docker compose -f deploy/compose/worker.yaml up -d --build`")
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
				return termout.Fail("Write labels as +label or -label", "For example `jara-cp machines label "+name+" +gpu -old`")
			}
			labels = slices.DeleteFunc(labels, func(l string) bool { return l == label })
			if change[0] == '+' {
				labels = append(labels, label)
			}
		}
		slices.Sort(labels)
		if _, err = Admin(home, AdminRequest{Command: "label", Target: m.ID, Labels: labels}); err != nil {
			return err
		}
		termout.Stdout().Success("%s has the labels %s", m.Name, or(strings.Join(labels, ","), "(none)"))
		return nil
	}
	return termout.Fail(fmt.Sprintf("No machine %q", name), "See them with `jara-cp machines`")
}

func clientKeysCommand(home string, args []string) error {
	if len(args) > 0 && args[0] == "add" {
		f := flag.NewFlagSet("jara-cp keys add", flag.ContinueOnError)
		name := f.String("name", "", "a name for the key")
		connectOnly := f.Bool("connect-only", false, "a key that may only open the launcher (jara connect)")
		// The key: a file, - for stdin, or the key's own text, quoted or
		// not (`keys add ssh-ed25519 AAAA… pixel --connect-only`).
		given := 1
		for given < len(args) && !strings.HasPrefix(args[given], "--") {
			given++
		}
		if given == 1 {
			return termout.Usage("jara-cp keys add FILE|KEY|- [--name N] [--connect-only]")
		}
		if err := f.Parse(args[given:]); err != nil {
			return err
		}
		data, defaultName, err := readKeyArg(strings.Join(args[1:given], " "))
		if err != nil {
			return err
		}
		kind := "owner"
		if *connectOnly {
			kind = "connect-only"
		}
		if *name == "" {
			*name = defaultName
		}
		if _, err = Admin(home, AdminRequest{Command: "key-add", Key: data, Name: *name, Role: kind}); err != nil {
			return err
		}
		termout.Stdout().Success("Added the %s key %s", kind, *name)
		return nil
	}
	if len(args) == 2 && args[0] == "remove" {
		if _, err := Admin(home, AdminRequest{Command: "key-remove", Target: args[1]}); err != nil {
			return err
		}
		termout.Stdout().Success("Removed the key %s", args[1])
		return nil
	}
	a, err := Admin(home, AdminRequest{Command: "keys"})
	if err != nil {
		return err
	}
	table := termout.Stdout().Table("FINGERPRINT", "KIND", "NAME")
	for _, k := range a.Keys {
		table.Row(k.Fingerprint, k.Kind, k.Name)
	}
	table.Flush()
	return nil
}

// readKeyArg reads the key `keys add` was given, and the name it suggests:
// the key's comment, or the file's name.
func readKeyArg(arg string) (key, name string, err error) {
	name = "key"
	if _, err = sshkey.Normalize(arg); err == nil {
		key = arg
	} else {
		var data []byte
		if arg == "-" {
			data, err = io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
		} else {
			data, err = os.ReadFile(arg)
			name = strings.TrimSuffix(filepath.Base(arg), ".pub")
		}
		if err != nil {
			return "", "", err
		}
		key = strings.TrimSpace(string(data))
	}
	if fields := strings.Fields(key); len(fields) > 2 && cpstore.NameRE.MatchString(fields[2]) {
		name = fields[2]
	}
	return key, name, nil
}
