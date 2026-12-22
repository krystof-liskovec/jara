package machine

import (
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
)

// The only worker goes away during a turn. The turn waits, and continues on
// the next worker there is: another one, or the same after a reboot.
func TestATurnWaitsForAWorkerToContinueOn(t *testing.T) {
	for _, next := range []string{"build-2", "build-1"} {
		t.Run(next, func(t *testing.T) {
			cpHome, _ := setup(t)
			one := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
			admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
			admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "build-1"})
			go func() {
				_, _ = controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "[slow] a long job"})
			}()
			waitFor(t, "the turn runs on build-1", func() bool {
				return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Session == "busy"
			})
			time.Sleep(2 * time.Second) // the turn-start checkpoint
			one.kill()
			killSessionDaemons(one.data)
			time.Sleep(offlineAfter + 2*time.Second) // the failover finds no worker
			if next == "build-1" {
				one.run()
			} else {
				startWorker(t, cpHome, next, "JARA_FAKE_ROLLOUTS=1")
			}
			waitFor(t, "the turn continues on "+next, func() bool {
				ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
				if ws.Machine != next || ws.Lease.Epoch < 2 || ws.Lease.State != "running" {
					return false
				}
				_, events := transcript(t, cpHome)
				for _, e := range events {
					if e.Epoch == ws.Lease.Epoch && strings.Contains(string(e.Data), "codex: [Jara: the machine running this session went away") {
						return true
					}
				}
				return false
			})
			admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
		})
	}
}
