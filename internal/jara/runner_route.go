package jara

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"time"

	"krystof.liskovec/jara/internal/agentrouter"
)

var errRunnerUnchanged = errors.New("runner unchanged")

// hubRunnerRoute prepares a session request on the remote host. It returns a
// connection to the online device running the workspace, or nil when the
// host runs the agent itself: after replacing an offline device and
// installing conversations devices checkpointed since the host last ran.
func hubRunnerRoute(q *Request) (net.Conn, error) {
	paths, err := runnerPathSet(q.ID)
	if err != nil {
		return nil, err
	}
	lease, exists, err := loadRunnerLease(paths, q.ID)
	if err != nil || !exists {
		return nil, err
	}
	if lease.Owner != "" && lease.online() {
		if conn, dialErr := dialRunner(paths, lease); dialErr == nil {
			return conn, nil
		}
		return nil, fmt.Errorf("%s runs this conversation and is reconnecting; try again shortly", lease.Owner)
	}
	if q.Reconnect && lease.Owner == "" && lease.HandBackAt != 0 && len(lease.Wants) > 0 &&
		time.Since(time.Unix(lease.HandBackAt, 0)) < runnerHandBackGrace {
		// The host just handed the conversation back to a waiting device:
		// a window following it retries until that device runs it, rather
		// than starting the host's session again in between.
		return nil, fmt.Errorf("the conversation is moving to %s", waitingDevice(lease))
	}
	if q.Attach {
		// Attaching in place never replaces a device: only its owner, or an
		// explicit open, moves the conversation.
		if lease.Owner != "" {
			return nil, fmt.Errorf("%s runs this conversation but is offline; open it with jara to continue it", lease.Owner)
		}
		return nil, nil
	}
	imported := false
	lease, err = updateRunnerLease(paths, q.ID, func(lease *runnerLease) error {
		if lease.Owner != "" {
			if lease.online() {
				return fmt.Errorf("%s came back online; try again", lease.Owner)
			}
			lease.replaceDevice()
		}
		before := lease.HubSeq
		// Running the host's stale copy would lose the device's last turns
		// once a device claims it back: keep the lease where it is instead.
		if importErr := importHubCheckpoint(q.ID, paths, lease); importErr != nil {
			return fmt.Errorf("could not restore the conversation checkpoint; try again: %w", importErr)
		}
		imported = lease.HubSeq != before
		lease.LastRunner = runnerHub
		return nil
	})
	if err != nil {
		return nil, err
	}
	if imported && q.Conversation == "" && !q.New {
		q.Conversation, q.Resume, q.ResumeLatest = lease.Conversation, false, false
	}
	return nil, nil
}

// waitingDevice names the device the host hands back to first.
func waitingDevice(lease runnerLease) string {
	best, rank := "", 0
	for device := range lease.Wants {
		if candidate := lease.preferenceRank(device); best == "" || candidate < rank || candidate == rank && device < best {
			best, rank = device, candidate
		}
	}
	return best
}

// continueOnHub runs when a device goes to sleep or offline while it holds
// the workspace. A device that was idle keeps it until someone connects
// elsewhere; one with a running turn or scheduled work is replaced at once
// and the host continues that work from the last checkpoint.
func continueOnHub(id, reason string, applies func(runnerLease) bool) error {
	paths, err := runnerPathSet(id)
	if err != nil {
		return err
	}
	var device, conversation string
	var busy bool
	moved, err := updateRunnerLease(paths, id, func(lease *runnerLease) error {
		if lease.Owner == "" || !applies(*lease) || !(lease.Busy || lease.Pending) {
			return errRunnerUnchanged
		}
		device, conversation, busy = lease.Owner, lease.Conversation, lease.Busy
		lease.replaceDevice()
		// The lease stays with the device until the host holds its last
		// checkpoint; the caller retries.
		if importErr := importHubCheckpoint(id, paths, lease); importErr != nil {
			return fmt.Errorf("restore the conversation checkpoint: %w", importErr)
		}
		lease.LastRunner = runnerHub
		return nil
	})
	if errors.Is(err, errRunnerUnchanged) {
		return nil
	}
	if err != nil || conversation == "" {
		return err
	}
	q := Request{UserInterface: "jara", ID: id, Conversation: conversation, Headless: true}
	if busy {
		q.Continue = fmt.Sprintf("[Jara: %s %s while you were working on the latest request. "+
			"The working tree holds the changes up to its last checkpoint. Check where the work stands, then continue the unfinished task.]", device, reason)
	}
	// The lease already moved here, so nothing else would start the work:
	// retry a session that fails to start (a device's push may hold the
	// workspace for a moment) until it runs or a device takes the
	// conversation back.
	for attempt := 1; ; attempt++ {
		conn, _, startErr := startHubSession(q)
		if startErr == nil {
			return conn.Close()
		}
		fmt.Fprintf(os.Stderr, "Continuing on the remote host failed (attempt %d): %v\n", attempt, startErr)
		time.Sleep(min(time.Duration(attempt)*hubStartRetry, 15*hubStartRetry))
		if current, _, loadErr := loadRunnerLease(paths, id); loadErr == nil && (current.Owner != "" || current.Epoch != moved.Epoch) {
			return nil
		}
	}
}

// startHubSession starts or reaches the host's session; hubStartRetry
// spaces the attempts of continueOnHub.
var (
	startHubSession = ensureChatDaemon
	hubStartRetry   = 2 * time.Second
)

// hubRunnerDaemon prepares the host's session of a workspace that devices
// also run: it keeps a transcript of every conversation so devices can
// continue them, hands the workspace back to a waiting device when idle, and
// starts work continued from a device without a window.
func hubRunnerDaemon(q Request, server *exec.Cmd, schedules *chatScheduleManager) (chatDaemonRunnerHooks, error) {
	if !runnerLeaseExists(q.ID) {
		return chatDaemonRunnerHooks{}, nil
	}
	paths, err := runnerPathSet(q.ID)
	if err != nil {
		return chatDaemonRunnerHooks{}, err
	}
	// A device may have claimed the workspace after this session was asked
	// for but before its PID file existed, when the claim saw no session to
	// stop. The PID file exists now, so a later claim waits for this session:
	// check the lease once under its lock and start only if no device holds it.
	unlock, err := lockRunner(paths)
	if err != nil {
		return chatDaemonRunnerHooks{}, err
	}
	lease, _, err := loadRunnerLease(paths, q.ID)
	unlock()
	if err != nil {
		return chatDaemonRunnerHooks{}, err
	}
	if lease.Owner != "" {
		return chatDaemonRunnerHooks{}, fmt.Errorf("%s runs this conversation now; the remote host does not start it", lease.Owner)
	}
	server.Env = append(os.Environ(), agentrouter.PortableThreadsEnv+"=1")
	hooks := chatDaemonRunnerHooks{handBack: func() bool {
		if lease, _, err := loadRunnerLease(paths, q.ID); err != nil || len(lease.Wants) == 0 {
			return false
		}
		// The first hand-back of a round starts the preferred device's grace.
		lease, err := updateRunnerLease(paths, q.ID, func(lease *runnerLease) error {
			if lease.HandBackAt == 0 {
				lease.HandBackAt = time.Now().Unix()
			}
			return nil
		})
		return err == nil && len(lease.Wants) > 0
	}}
	if q.Headless && q.Conversation != "" {
		hooks.bootstrap = q.Conversation
		if q.Continue != "" {
			if _, err = schedules.add(q.Conversation, q.Continue, time.Now().Add(time.Second)); err != nil {
				return hooks, err
			}
		}
	}
	return hooks, nil
}
