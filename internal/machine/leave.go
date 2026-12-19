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
		return fmt.Errorf("use jara leave [--yes] [--force]")
	}
	if !*yes && !term.IsTerminal(int(os.Stdin.Fd())) {
		return fmt.Errorf("jara leave deletes this machine's Jara data for good; confirm with --yes")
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
		return fmt.Errorf("conversations here have offline work the control plane does not have yet: run jara until it links and uploads it, or leave anyway with --force")
	}
	var present []string
	for _, folder := range o.folders {
		if _, err := os.Stat(folder); err == nil {
			present = append(present, folder)
		}
	}
	if !o.yes {
		if joined {
			fmt.Fprintf(out, "Leave the control plane at %s as %s, and delete:\n", c.Addresses[0], c.Name)
		} else {
			fmt.Fprintln(out, "This machine has not joined a control plane. Delete:")
		}
		for _, folder := range present {
			fmt.Fprintln(out, "  "+folder)
		}
		fmt.Fprint(out, "Its sessions move to workers first. This cannot be undone. [y/N] ")
		answer, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Fprintln(out, "Stayed.")
			return nil
		}
	}
	if UninstallService != nil && (!joined || c.Role == "client") {
		if err = UninstallService(); err != nil {
			fmt.Fprintf(out, "The service did not stop: %v\n", err)
		}
	}
	if joined {
		if err = revokeSelf(ctx, dir, c); err != nil {
			if !o.force {
				return fmt.Errorf("the control plane did not remove this machine (%v); try again once it can be reached, or leave anyway with --force and run jara cp machines revoke %s there", err, c.Name)
			}
			fmt.Fprintf(out, "The control plane did not remove this machine (%v): run jara cp machines revoke %s there.\n", err, c.Name)
		} else {
			fmt.Fprintf(out, "Left the control plane; it no longer lets %s in.\n", c.Name)
		}
	}
	for _, folder := range present {
		if err = removeFolder(folder); err != nil {
			return fmt.Errorf("delete %s: %w", folder, err)
		}
		fmt.Fprintln(out, "Deleted "+folder)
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
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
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
		if detail := strings.TrimSpace(stderr.String()); detail != "" && wire.ReasonOf(err) == "" {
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
	return failed(control.Call(ctx, wire.MethodMachineLeave, struct{}{}, nil))
}

// removeFolder deletes one of Jara's folders, never a home or the root.
func removeFolder(folder string) error {
	home, _ := os.UserHomeDir()
	if folder = filepath.Clean(folder); !filepath.IsAbs(folder) || folder == "/" || folder == home || folder == filepath.Dir(home) {
		return fmt.Errorf("refusing to delete %s", folder)
	}
	return os.RemoveAll(folder)
}
