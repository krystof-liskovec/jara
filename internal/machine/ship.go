package machine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/wire"
)

// shipInterval is how often the journal is checked for events to send.
var shipInterval = 250 * time.Millisecond

const shipBatch = 500

// gapWait is how long events wait for others before them that the CP lost.
var gapWait = 2 * time.Minute

// ship sends the journal's unacknowledged events until ctx ends: what a
// session wrote while the link was down goes first, as one queue.
func ship(ctx context.Context, control *wire.Conn, logger *log.Logger, waiting func(workspace string) bool) {
	root := journal.Root()
	reader := journal.NewReader(root) // reads only what changed since
	gaps := map[string]time.Time{}
	ticker := time.NewTicker(shipInterval)
	defer ticker.Stop()
	for {
		for shipOnce(ctx, control, root, reader, gaps, logger, waiting) {
		}
		select {
		case <-ctx.Done():
			return
		case <-control.Done():
			return
		case <-ticker.C:
		}
	}
}

// shipOnce sends one round of batches and reports whether more may wait.
// gaps is since when each conversation waits for events the CP lacks and this
// machine does not have. A workspace waiting (added offline, not yet told) is left for later.
func shipOnce(ctx context.Context, control *wire.Conn, root string, reader *journal.Reader, gaps map[string]time.Time, logger *log.Logger, waiting func(string) bool) bool {
	batches, err := reader.Pending(shipBatch)
	if err != nil {
		logger.Printf("read the journal: %v", err)
	}
	more := false
	for _, b := range batches {
		if waiting(b.Workspace) {
			continue
		}
		var result wire.AppendResult
		callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = control.Call(callCtx, wire.MethodEventsAppend, wire.AppendParams{Workspace: b.Workspace, Epoch: b.Epoch,
			Conversation: b.Conversation, FirstSeq: b.Events[0].Seq, Events: b.Events}, &result)
		cancel()
		var e *wire.Error
		switch {
		case err == nil:
			delete(gaps, b.Conversation)
			if err = journal.Ack(root, b.Workspace, b.Conversation, result.AckedSeq); err != nil {
				logger.Printf("record an acknowledgement: %v", err)
				return false
			}
			more = more || len(b.Events) == shipBatch
		case wire.ReasonOf(err) == wire.ReasonGap && asError(err, &e) && e.Data.Expected > 0:
			// The CP has up to expected-1: continue from there. Events before
			// these may be in a fork, and never in the CP's line.
			var moved bool
			if forked := journal.Forked(root, b.Workspace, b.Conversation); forked > 0 && b.Events[0].Seq > forked {
				moved, err = true, journal.Continue(root, b.Workspace, b.Conversation, forked, e.Data.Expected)
			} else {
				moved, err = journal.Rewind(root, b.Workspace, b.Conversation, e.Data.Expected-1)
			}
			if first := b.Events[0].Seq; err == nil && !moved && first > e.Data.Expected {
				// Restored from a backup, the CP lacks events only another
				// machine has, or none any more. The first may still send them.
				if gaps[b.Conversation].IsZero() {
					gaps[b.Conversation] = time.Now()
				}
				if time.Since(gaps[b.Conversation]) >= gapWait {
					logger.Printf("conversation %s: events %d to %d are lost; continuing without them", b.Conversation, e.Data.Expected, first-1)
					delete(gaps, b.Conversation)
					moved, err = true, journal.Continue(root, b.Workspace, b.Conversation, first-1, e.Data.Expected)
				}
			}
			if err != nil {
				logger.Printf("resync %s: %v", b.Conversation, err)
				return false
			}
			more = more || moved // else the same gap would only repeat
		case wire.ReasonOf(err) == wire.ReasonStaleEpoch:
			// Written while the control plane's line moved on (this machine
			// was offline): kept there as a fork.
			var forked wire.ForkResult
			callCtx, cancel = context.WithTimeout(ctx, 30*time.Second)
			err = control.Call(callCtx, wire.MethodEventsFork, wire.AppendParams{Workspace: b.Workspace, Epoch: b.Epoch,
				Conversation: b.Conversation, FirstSeq: b.Events[0].Seq, Events: b.Events}, &forked)
			cancel()
			if err == nil {
				logger.Printf("conversation %s: events written at epoch %d, after the control plane's line moved on, are kept as %s",
					b.Conversation, b.Epoch, forked.Conversation)
				if err = leaveNotice(Dir(), forkedHere(forked.Conversation)); err != nil {
					logger.Printf("keep a notice: %v", err)
				}
				if err = journal.AckFork(root, b.Workspace, b.Conversation, forked.AckedSeq); err != nil {
					logger.Printf("record an acknowledgement: %v", err)
					return false
				}
				more = true
				continue
			}
			if ctx.Err() != nil || wire.ReasonOf(err) == "" {
				return false // try again later
			}
			logger.Printf("conversation %s: the control plane refused events of epoch %d (%v); setting them aside", b.Conversation, b.Epoch, err)
			if err = journal.SetAside(root, b.Workspace, b.Conversation); err != nil {
				logger.Printf("set aside %s: %v", b.Conversation, err)
			}
		default:
			if ctx.Err() == nil {
				logger.Printf("send events of %s: %v", b.Conversation, err)
			}
			return false
		}
	}
	return more
}

func asError(err error, target **wire.Error) bool { return errors.As(err, target) }

// forkedHere tells the user of the machine that worked offline where that
// work is: the conversation had moved on elsewhere meanwhile.
func forkedHere(fork string) string {
	return fmt.Sprintf("Meanwhile this conversation went on elsewhere, so what you did offline is kept as the separate conversation %s (jara-cp conversations show %s).",
		fork, fork)
}
