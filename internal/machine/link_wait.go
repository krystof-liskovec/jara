package machine

import (
	"context"
	"errors"
	"log"
	"time"
)

// How often a daemon that has no link looks for a join, and how long it
// waits after its link failed to start; tests shorten them.
var (
	joinPoll       = 2 * time.Second
	linkRetryDelay = 30 * time.Second
)

// RunIfJoined keeps the link up while this machine is joined as role, until
// ctx ends; a client's daemon calls it. The daemon may start before the
// machine joins (jara join installs it, and systemd's enable --now leaves a
// running one alone), or outlive a revocation, so it waits for a join
// instead of giving up.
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
			err = run(ctx, dir, logger)
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, ErrRevoked) {
				logger.Printf("control plane link: %v; waiting for a new join", err)
			} else if err != nil {
				logger.Printf("control plane link: %v", err)
				wait = linkRetryDelay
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
