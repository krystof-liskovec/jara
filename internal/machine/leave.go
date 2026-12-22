package machine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

// leaveOptions are jara leave's flags, and the folders it removes.
type leaveOptions struct {
	yes, force bool
	folders    []string
}

// leaveCommand is `jara leave [--yes] [--force]`: it removes this machine
// from its control plane and deletes Jara's data here.
func leaveCommand(dir string, args []string) error {
	flags := flag.NewFlagSet("leave", flag.ContinueOnError)
	yes := flags.Bool("yes", false, "do not ask first")
	force := flags.Bool("force", false, "leave even with offline work not uploaded, or when the control plane cannot be reached")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 {
		return termout.Usage("jara leave [--yes] [--force]")
	}
	if !*yes && !term.IsTerminal(int(os.Stdin.Fd())) {
		return termout.Fail("`jara leave` deletes this machine's Jara data for good", "Confirm with `jara leave --yes`")
	}
	return leave(context.Background(), dir, leaveOptions{yes: *yes, force: *force, folders: leaveFolders(dir)}, os.Stdin, os.Stdout)
}

// leaveFolders are where Jara keeps its data on this machine: the data
// folder, the machine folder when it lives elsewhere, and the settings an
// older Jara kept.
func leaveFolders(dir string) []string {
	folders := []string{fsutil.DataRoot()}
	if !within(dir, fsutil.DataRoot()) {
		folders = append(folders, dir)
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		home, _ := os.UserHomeDir()
		config = filepath.Join(home, ".config")
	}
	return append(folders, filepath.Join(config, "jara"))
}

func leave(ctx context.Context, dir string, o leaveOptions, in io.Reader, out io.Writer) error {
	c, err := Load(dir)
	joined := err == nil
	pending, _ := journal.NewReader(journal.Root()).Pending(1000)
	if len(pending) > 0 && !o.force {
		return termout.Fail("Conversations here have offline work the control plane does not have yet",
			"Run `jara` until it links and uploads it,",
			"or leave anyway, losing that work, with `jara leave --force`")
	}
	p := termout.New(out)
	var present []string
	for _, folder := range o.folders {
		if _, err := os.Stat(folder); err == nil {
			present = append(present, folder)
		}
	}
	if !joined && len(present) == 0 {
		if UninstallService != nil { // left over from an earlier join, if anything
			if err = UninstallService(); err != nil {
				p.Warn("The service did not stop: %v", err)
			}
		}
		p.Success("Nothing to delete: this machine has not joined a control plane and keeps no Jara data")
		return nil
	}
	if !o.yes {
		if joined {
			p.Info("This leaves the control plane at %s, where this machine is %s, and deletes:", c.Addresses[0], c.Name)
		} else {
			p.Info("This machine has not joined a control plane. This deletes:")
		}
		for _, folder := range present {
			p.Info("  %s", folder)
		}
		p.Hint("Its sessions move to workers first. This cannot be undone.")
		p.Ask("Leave and delete these? [y/N]")
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			p.Info("Stayed.")
			return nil
		}
	}
	if UninstallService != nil && (!joined || c.Role == "client") {
		if err = UninstallService(); err != nil {
			p.Warn("The service did not stop: %v", err)
		}
	}
	if joined {
		if err = revokeSelf(ctx, dir, c); err != nil {
			if !o.force {
				return termout.Wrap(err, "The control plane did not remove this machine",
					"Try again once it can be reached,",
					"or leave anyway with `jara leave --force` and run `jara-cp machines revoke "+c.Name+"` on its host")
			}
			p.Warn("The control plane did not remove this machine: %v", err)
			p.Hint("Run `jara-cp machines revoke " + c.Name + "` on its host.")
		} else {
			p.Success("Left the control plane; it no longer lets %s in", c.Name)
		}
	}
	for _, folder := range present {
		if err = removeFolder(folder); err != nil {
			return fmt.Errorf("delete %s: %w", folder, err)
		}
		p.Success("Deleted %s", folder)
	}
	return nil
}

// revokeSelf asks the control plane, through any of its addresses, to
// revoke this machine.
func revokeSelf(ctx context.Context, dir string, c Config) error {
	var failures []string
	for _, address := range c.Addresses {
		err := leaveThrough(ctx, dir, c, address)
		if err == nil {
			return nil
		}
		failures = append(failures, address+": "+err.Error())
	}
	return errors.New(strings.Join(failures, "; "))
}

// leaveThrough links once through address and sends machine.leave.
func leaveThrough(ctx context.Context, dir string, c Config, address string) error {
	return linkOnce(ctx, dir, c, address, 30*time.Second, func(_ *wire.Session, control *wire.Conn, _ wire.Welcome) error {
		return control.Call(ctx, wire.MethodMachineLeave, struct{}{}, nil)
	})
}

// linkOnce links to the control plane through address, as machine c whose
// key and known hosts are in dir, and runs do on the link, within timeout.
func linkOnce(ctx context.Context, dir string, c Config, address string, timeout time.Duration,
	do func(*wire.Session, *wire.Conn, wire.Welcome) error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", append(sshArgs(address, c.User, keyPath(dir), knownHostsPath(dir)), "jara _link")...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	failed := func(err error) error {
		if err == nil || wire.ReasonOf(err) != "" {
			return err
		}
		cancel()
		_ = cmd.Wait() // stderr is complete, and no longer written, after it
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return fmt.Errorf("ssh: %s", lastLine(detail))
		}
		return err
	}
	session, err := wire.Client(wire.Pipe(stdout, stdin))
	if err != nil {
		return failed(err)
	}
	defer session.Close()
	stream, err := session.Open(wire.ControlHeader{Type: wire.StreamControl})
	if err != nil {
		return failed(err)
	}
	control := wire.NewConn(stream, func(context.Context, string, json.RawMessage, bool) (any, error) { return nil, nil })
	defer control.Close()
	var welcome wire.Welcome
	if err = control.Call(ctx, wire.MethodHello, hello(c, dir), &welcome); err != nil {
		return failed(err)
	}
	return failed(do(session, control, welcome))
}

// removeFolder deletes one of Jara's folders, never a home or the root.
func removeFolder(folder string) error {
	home, _ := os.UserHomeDir()
	if folder = filepath.Clean(folder); !filepath.IsAbs(folder) || folder == "/" || folder == home || folder == filepath.Dir(home) {
		return fmt.Errorf("refusing to delete %s", folder)
	}
	return os.RemoveAll(folder)
}
