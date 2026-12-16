package machine

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

const workerUsage = `jara worker: this machine as a worker of a control plane

  jara join CODE [--name N] [--replace]   join with a code from jara cp invite --worker
  jara worker run                         keep the link to the control plane, and run
                                          the release it updates to
  jara status                             what this machine joined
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
	noService := f.Bool("no-service", false, "a client: do not install the user service that keeps its link")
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
		return fmt.Errorf("use jara join CODE [--name N] [--replace] [--no-service]")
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
	switch {
	case c.Role == "worker":
		fmt.Println("Keep it running with jara worker run (a service, or the container's entrypoint).")
	case *noService || InstallService == nil:
		fmt.Println("Keep the link with jara daemon run, or install its service with jara daemon install.")
	default:
		if err = InstallService(); err != nil {
			fmt.Fprintf(os.Stderr, "The service that keeps the link did not install (%v); run jara daemon install later.\n", err)
		}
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
	}
	return fmt.Errorf("unknown command jara worker %s; see jara worker help", args[0])
}

func addCommand(dir string, args []string) error {
	f := flag.NewFlagSet("jara add", flag.ContinueOnError)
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
		return fmt.Errorf("use jara add [PATH] [--name N] [--labels a,b]")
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
		fmt.Printf("Added %s from %s while offline: it runs here (jara open %s) and reaches the control plane at the next link.\n",
			added.Name, added.Path, added.Name)
		return nil
	}
	fmt.Printf("Added %s from %s. Open it with: jara open %s\n", added.Name, added.Path, added.Name)
	return nil
}
