package machine

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const workerUsage = `jara worker: this machine as a worker of a control plane

  jara join CODE [--name N] [--replace]   join with a code from jara cp invite
  jara worker run                         keep the link to the control plane
  jara worker status                      what this machine joined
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
		_, err := runLink(ctx, Dir(), c, c.Addresses[0], newSessions(Dir(), nil, logger), logger)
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
		return Run(ctx, Dir(), log.New(os.Stderr, "", log.LstdFlags))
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
