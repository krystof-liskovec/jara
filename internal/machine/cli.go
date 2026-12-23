package machine

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

const workerUsage = `jara worker: this machine as a worker of a control plane

  jara join CODE [--name N] [--replace]   join with a code from jara-cp invite --worker
  jara worker run                         keep the link to the control plane, and run
                                          the release it updates to
  jara status                             what this machine joined

Run it with deploy/worker/compose.yaml, or deploy/systemd/jara-worker.service
on a host without Docker (deploy/README.md).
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
		return termout.Usage("jara join CODE [--name N] [--replace] [--no-service]")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c, err := join(ctx, Dir(), code, *name, *replace, func(s string) { termout.Stdout().Info("%s", s) })
	if err != nil {
		return err
	}
	out := termout.Stdout()
	out.Success("Joined the control plane as %s, a %s", c.Name, c.Role)
	if c.HandedOver {
		out.Success("The previous link handed this machine's sessions over")
	} else if c.HandoverTimedOut {
		termout.Stderr().Warn("The previous link was still handing this machine's sessions over; leaving anyway")
	}
	if old := c.Previous; old != nil && c.LeaveError == nil {
		out.Success("Left the control plane at %s, where this machine was %s", old.Addresses[0], old.Name)
		if len(c.Moved) > 0 {
			out.Success("Took along %s: the Jara daemon brings them to the new control plane", strings.Join(c.Moved, ", "))
		}
		if len(c.Rehomed) > 0 {
			out.Success("%s stay at home on this machine", strings.Join(c.Rehomed, ", "))
		}
		for name, why := range c.Skipped {
			termout.Stderr().Warn("%s stays on the previous control plane: %s", name, why)
		}
	} else if old != nil {
		errOut := termout.Stderr()
		errOut.Warn("The control plane at %s did not hear that %s left: %v", old.Addresses[0], old.Name, c.LeaveError)
		errOut.Hint("Run `jara-cp machines revoke " + old.Name + "` on its host.")
	}
	if err = checkLink(ctx, c.Config); err != nil {
		return termout.Wrap(err, "Joined, but the link to the control plane does not come up",
			"Check that this machine reaches "+strings.Join(c.Addresses, " or ")+", then try `jara status`")
	}
	out.Success("The link works")
	switch {
	case c.Role == "worker" && c.HandedOver && c.Previous.Role == "worker":
		out.Success("The running worker links as %s now", c.Name)
	case c.Role == "worker":
		out.Hint("Keep it running with `jara worker run`: the container's entrypoint, or deploy/systemd/jara-worker.service.")
	case *noService || InstallService == nil:
		out.Hint("Keep the link with `jara daemon run`, or install its service with `jara daemon install`.")
	default:
		if err = InstallService(); err != nil {
			errOut := termout.Stderr()
			errOut.Warn("The service that keeps the link did not install: %v", err)
			errOut.Hint("Install it later with `jara daemon install`.")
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
		termout.Stdout().Help(workerUsage)
		return nil
	}
	switch args[0] {
	case "run":
		c, err := Load(Dir())
		if err != nil {
			return err
		}
		if c.Role != "worker" {
			return termout.Fail("This machine joined as a "+c.Role+", not a worker", "Its Jara daemon keeps the link: `jara daemon status`")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		logger := log.New(os.Stderr, "", log.LstdFlags)
		if len(args) > 1 && args[1] == "--serve" { // under the supervisor
			err = serveWorker(ctx, Dir(), c, logger)
			if errors.Is(err, errRejoined) {
				os.Exit(exitRejoined)
			}
			return err
		}
		return Supervise(ctx, Dir(), logger)
	}
	return termout.Fail(fmt.Sprintf("Unknown command `jara worker %s`", args[0]), "See `jara worker help`")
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
		return termout.Usage("jara add [PATH] [--name N] [--labels a,b]")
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
	out := termout.Stdout()
	if added.Offline {
		out.Success("Added %s from %s while offline", added.Name, added.Path)
		out.Hint("It runs here and reaches the control plane at the next link. Open it with `jara open " + added.Name + "`")
		return nil
	}
	out.Success("Added %s from %s", added.Name, added.Path)
	if hint := added.siblingsHint(); hint != "" {
		out.Hint(hint)
	}
	out.Hint("Open it with `jara open " + added.Name + "`")
	return nil
}
