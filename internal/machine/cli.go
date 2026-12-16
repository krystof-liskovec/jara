package machine

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/wire"
)

const workerUsage = `jara worker: this machine as a worker of a control plane

  jara join CODE [--name N] [--replace]   join with a code from jara cp invite
  jara worker run                         keep the link to the control plane, and run
                                          the release it updates to
  jara worker status                      what this machine joined
  jara worker install [USER@]HOST --code CODE [--name N] [--container NAME] [--replace]
                                          build and start a worker in Docker there, over SSH
  jara worker service install --code CODE [--name N] [--user U]
                                          run this host as a worker without Docker: a
                                          system user and unit (as root; see service help)
`

// JoinCommand runs `jara join CODE` for a v2 invite code.
func JoinCommand(args []string) error {
	f := flag.NewFlagSet("jara join", flag.ContinueOnError)
	name := f.String("name", "", "this machine's name (default: the host name)")
	replace := f.Bool("replace", false, "leave the control plane this machine joined before")
	var code string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		code, args = args[0], args[1:]
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if code == "" && f.NArg() == 1 {
		code = f.Arg(0)
	} else if code == "" || f.NArg() != 0 {
		return fmt.Errorf("use jara join CODE [--name N] [--replace]")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c, err := Join(ctx, Dir(), code, *name, *replace)
	if err != nil {
		return err
	}
	fmt.Printf("Joined the control plane as %s, a %s.\n", c.Name, c.Role)
	if err = checkLink(ctx, c); err != nil {
		return fmt.Errorf("joined, but the link does not come up: %w", err)
	}
	fmt.Println("The link works.")
	if c.Role == "worker" {
		fmt.Println("Keep it running with jara worker run (a service, or the container's entrypoint).")
	} else {
		fmt.Println("Your Jara daemon keeps the link (jara daemon install).")
	}
	return nil
}

// checkLink brings the link up once and closes it.
func checkLink(ctx context.Context, c Config) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	up := make(chan struct{})
	logger := log.New(&signalWriter{up: up}, "", 0)
	result := make(chan error, 1)
	go func() {
		_, err := runLink(ctx, Dir(), c, c.Addresses[0], newSessions(Dir(), nil, logger), &atomic.Pointer[wire.Session]{}, logger)
		result <- err
	}()
	select {
	case <-up:
		cancel()
		<-result
		return nil
	case err := <-result:
		if err == nil {
			err = fmt.Errorf("timed out")
		}
		return err
	}
}

// signalWriter closes up on the first log line, which runLink writes once
// the control plane welcomed it.
type signalWriter struct{ up chan struct{} }

func (w *signalWriter) Write(p []byte) (int, error) {
	select {
	case <-w.up:
	default:
		close(w.up)
	}
	return len(p), nil
}

// WorkerCommand runs `jara worker …`.
func WorkerCommand(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Print(workerUsage)
		return nil
	}
	switch args[0] {
	case "run":
		c, err := Load(Dir())
		if err != nil {
			return err
		}
		if c.Role != "worker" {
			return fmt.Errorf("this machine joined as a %s; its Jara daemon keeps the link", c.Role)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		logger := log.New(os.Stderr, "", log.LstdFlags)
		if len(args) > 1 && args[1] == "--serve" { // under the supervisor
			return Run(ctx, Dir(), logger)
		}
		return Supervise(ctx, Dir(), logger)
	case "service":
		return serviceCommand(args[1:])
	case "status":
		c, err := Load(Dir())
		if err != nil {
			return err
		}
		fmt.Printf("Machine %s (%s), id %s\nControl plane: %s@%s\nKey: %s (present: %v)\n",
			c.Name, c.Role, c.MachineID, c.User, strings.Join(c.Addresses, ", "), keyPath(Dir()), fileExists(keyPath(Dir())))
		return nil
	}
	return fmt.Errorf("unknown command jara worker %s; see jara worker help", args[0])
}

const clientUsage = `jara client: this workstation as a client of a control plane

  jara join CODE [--name N] [--replace]   join with a code from jara cp invite --client
  jara client add [PATH] [--name N] [--labels a,b]
                                          make a folder a workspace, as it is now
  jara client workspaces                  the control plane's workspaces
  jara client open [WORKSPACE] [--on WORKER|here]
                                          a chat window on a workspace; one not running
                                          starts in this client's folder for it, if
                                          any, or on a worker. --on moves it there.
  jara client status                      what this machine joined
  jara client shell WORKER                a login shell on a worker, through the control plane
  jara client forward WORKER PORT [LOCAL_PORT]
                                          a worker's loopback port at 127.0.0.1 here
  jara client serve [on|off]              also serve as a worker: picked workspaces run
                                          here, new ones start in its Git checkouts, and
                                          the owner reaches its shell and ports
  jara client update                      install the release the control plane
                                          offers, then restart the Jara daemon

The Jara daemon keeps the link (jara daemon install).
`

// ClientCommand runs `jara client …`.
func ClientCommand(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Print(clientUsage)
		return nil
	}
	dir := Dir()
	switch args[0] {
	case "status":
		return WorkerCommand([]string{"status"})
	case "run": // the link in the foreground, for machines without the Jara daemon
		c, err := Load(dir)
		if err != nil {
			return err
		}
		if c.Role != "client" {
			return fmt.Errorf("this machine joined as a %s; use jara worker run", c.Role)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return Run(ctx, dir, log.New(os.Stderr, "", log.LstdFlags))
	case "add":
		return addCommand(dir, args[1:])
	case "serve":
		return serveCommand(dir, args[1:])
	case "update":
		return UpdateClient(dir, os.Stdout)
	case "shell", "forward":
		return accessCommand(dir, args[0], args[1:])
	case "workspaces":
		list, err := Workspaces(dir)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Println("No workspaces yet.")
		}
		for _, w := range list {
			where := "-"
			if w.Machine != "" {
				where = w.Machine
			}
			fmt.Printf("%-24s %-16s %s\n", w.Name, where, w.Session)
		}
		return nil
	case "open":
		f := flag.NewFlagSet("jara client open", flag.ContinueOnError)
		on := f.String("on", "", "start or move it to this worker, or here")
		workspace := ""
		rest := args[1:]
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			workspace, rest = rest[0], rest[1:]
		}
		if err := f.Parse(rest); err != nil {
			return err
		}
		if f.NArg() > 0 {
			return fmt.Errorf("use jara client open [WORKSPACE] [--on WORKER|here]")
		}
		if workspace == "" {
			list, err := Workspaces(dir)
			if err != nil {
				return err
			}
			if workspace, err = controlplane.ChooseWorkspace(os.Stdin, os.Stderr, list); err != nil {
				return err
			}
		}
		if RunWindow == nil {
			return fmt.Errorf("this build of Jara has no chat interface")
		}
		tellNotices(dir, os.Stderr)
		conn, err := OpenWindow(dir, workspace, *on)
		if err != nil {
			return err
		}
		return RunWindow(conn, func() (net.Conn, error) { return Window(dir, workspace, false) }, "", false)
	}
	return fmt.Errorf("unknown command jara client %s; see jara client help", args[0])
}

func addCommand(dir string, args []string) error {
	f := flag.NewFlagSet("jara client add", flag.ContinueOnError)
	name := f.String("name", "", "the workspace's name (default: the folder's)")
	labels := f.String("labels", "", "labels a worker needs to run it, comma-separated")
	path := "."
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		path, args = args[0], args[1:]
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() > 0 {
		return fmt.Errorf("use jara client add [PATH] [--name N] [--labels a,b]")
	}
	o := AddOptions{Path: path, Name: *name}
	for _, label := range strings.Split(*labels, ",") {
		if label = strings.TrimSpace(label); label != "" {
			o.Labels = append(o.Labels, label)
		}
	}
	added, err := Add(dir, o)
	if err != nil {
		return err
	}
	if added.Offline {
		fmt.Printf("Added %s from %s while offline: it runs here (jara client open %s) and reaches the control plane at the next link.\n",
			added.Name, added.Path, added.Name)
		return nil
	}
	fmt.Printf("Added %s from %s. Open it on a worker with: jara client open %s\n", added.Name, added.Path, added.Name)
	return nil
}
