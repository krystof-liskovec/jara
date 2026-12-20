package machine

import (
	"context"
	"errors"
	"log"
	"time"
)

// How often a daemon looks at what this machine joined, and how long it
// waits after its link failed to start; tests shorten them.
var (
	joinPoll       = 2 * time.Second
	linkRetryDelay = 30 * time.Second
)

// RunIfJoined keeps the link up while this machine is joined as role, until
// ctx ends; a client's daemon calls it. The daemon may start before the
// machine joins (jara join installs it, and systemd's enable --now leaves a
// running one alone), outlive a revocation, or see the machine join another
// control plane with jara join --replace: it follows the configuration
// instead of keeping the link it started with.
func RunIfJoined(ctx context.Context, role string, logger *log.Logger) {
	runWhenJoined(ctx, Dir(), role, logger, Run)
}

func runWhenJoined(ctx context.Context, dir, role string, logger *log.Logger,
	run func(context.Context, string, *log.Logger) error) {
	var reported string
	for {
		wait := joinPoll
		c, err := Load(dir)
		switch {
		case err == nil && c.Role == role:
			reported = ""
			err = runWhileJoinedAs(ctx, dir, c, logger, run)
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, ErrRevoked) {
				logger.Printf("control plane link: %v; waiting for a new join", err)
			} else if err != nil {
				logger.Printf("control plane link: %v", err)
				wait = linkRetryDelay
			} else {
				wait = 0 // the configuration changed: follow it at once
			}
		case err != nil && !errors.Is(err, ErrNotJoined) && err.Error() != reported:
			// A damaged configuration is reported once, not every poll.
			reported = err.Error()
			logger.Printf("control plane link: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// runWhileJoinedAs runs the link for c and ends it once the configuration
// names another machine or none: the link would otherwise keep talking to
// the control plane this machine left. Ending it drains like a shutdown.
func runWhileJoinedAs(ctx context.Context, dir string, c Config, logger *log.Logger,
	run func(context.Context, string, *log.Logger) error) error {
	linkCtx, endLink := context.WithCancelCause(ctx)
	watched := make(chan struct{})
	defer func() {
		endLink(nil)
		<-watched
	}()
	poll := joinPoll
	go func() {
		defer close(watched)
		for {
			select {
			case <-linkCtx.Done():
				return
			case <-time.After(poll):
			}
			now, err := Load(dir)
			if errors.Is(err, ErrNotJoined) || err == nil && (now.MachineID != c.MachineID || now.Role != c.Role) {
				logger.Printf("this machine is no longer %s at %s; ending its link", c.Name, c.Addresses[0])
				// A link that ends for a new join stops the client's folder
				// sessions instead of handing them over (move.go).
				cause := error(context.Canceled)
				if err == nil {
					cause = errRejoined
				}
				endLink(cause)
				return
			}
		}
	}()
	return run(linkCtx, dir, logger)
}

// joinedAs reports whether the configuration still names machine id: a link
// for a machine that joined elsewhere since must not write over the new join.
func joinedAs(dir, id string) bool {
	c, err := Load(dir)
	return err == nil && c.MachineID == id
}

// errRejoined ends a worker whose machine joined another control plane, or
// the same one again, with jara join --replace: its supervisor starts it
// again on the new join.
var errRejoined = errors.New("this machine joined again")

// serveWorker is `jara worker run --serve`: the link of joined worker c,
// which hands its sessions over and ends when the machine joins elsewhere.
func serveWorker(ctx context.Context, dir string, c Config, logger *log.Logger) error {
	err := runWhileJoinedAs(ctx, dir, c, logger, Run)
	if ctx.Err() != nil || err != nil {
		return err
	}
	if _, loadErr := Load(dir); loadErr == nil && !joinedAs(dir, c.MachineID) {
		return errRejoined
	}
	return nil // it left: the supervisor stops
}
