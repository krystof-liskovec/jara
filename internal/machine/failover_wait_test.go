package machine

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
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
			startLongTurn(t, cpHome, "build-1")
			one.kill()
			killSessionDaemons(one.data)
			time.Sleep(offlineAfter + 2*time.Second) // the failover finds no worker
			if next == "build-1" {
				one.run()
			} else {
				startWorker(t, cpHome, next, "JARA_FAKE_ROLLOUTS=1")
			}
			waitFor(t, "the turn continues on "+next, continuedOn(t, cpHome, next))
			admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
		})
	}
}

// startLongTurn opens a workspace on worker and gives it a turn that goes on.
func startLongTurn(t *testing.T, cpHome, worker string) {
	t.Helper()
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: worker})
	go func() {
		_, _ = controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "[slow] a long job"})
	}()
	waitFor(t, "the turn runs on "+worker, func() bool {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Session == "busy"
	})
	time.Sleep(2 * time.Second) // the turn-start checkpoint
}

func continuedOn(t *testing.T, cpHome, worker string) func() bool {
	return func() bool {
		ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
		if ws.Machine != worker || ws.Lease.Epoch < 2 || ws.Lease.State != "running" {
			return false
		}
		_, events := transcript(t, cpHome)
		for _, e := range events {
			if e.Epoch == ws.Lease.Epoch && strings.Contains(string(e.Data), "codex: [Jara: the machine running this session went away") {
				return true
			}
		}
		return false
	}
}

// A worker that is back before it counts as offline tells that its session
// was cut off in a turn, which continues.
func TestATurnContinuesAfterAQuickReboot(t *testing.T) {
	defer func(d time.Duration) { offlineAfter = d }(offlineAfter)
	offlineAfter = time.Minute // no failover
	cpHome, _ := setup(t)
	one := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	startLongTurn(t, cpHome, "build-1")
	one.kill()
	killSessionDaemons(one.data)
	one.run()
	waitFor(t, "the turn continues", continuedOn(t, cpHome, "build-1"))
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
}

// A turn that waits for a worker still does after the control plane
// restarted.
func TestATurnWaitsThroughAControlPlaneRestart(t *testing.T) {
	cpHome, _ := setup(t)
	one := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	startLongTurn(t, cpHome, "build-1")
	one.kill()
	killSessionDaemons(one.data)
	_ = os.Remove(filepath.Join(one.dir, "leases.json")) // it never comes back
	time.Sleep(offlineAfter + 2*time.Second)             // the failover finds no worker
	stopCP()
	runCP(t, cpHome, "cp.test:2222")
	startWorker(t, cpHome, "build-2", "JARA_FAKE_ROLLOUTS=1")
	waitFor(t, "the turn continues on build-2", continuedOn(t, cpHome, "build-2"))
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
}

// A session its user stopped in a turn stays stopped, also when the worker
// restarts before it could tell.
func TestAStoppedTurnIsNotContinuedAfterARestart(t *testing.T) {
	defer func(d time.Duration) { offlineAfter = d }(offlineAfter)
	offlineAfter = time.Minute
	cpHome, _ := setup(t)
	one := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	startLongTurn(t, cpHome, "build-1")
	one.kill()
	t.Setenv("JARA_DATA", one.data)
	workspace := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].ID
	conn, err := net.Dial("unix", filepath.Join(one.data, "chat", workspace+".sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = bufio.NewReader(conn).ReadString('\n'); err != nil { // jara/ready
		t.Fatal(err)
	}
	if _, err = conn.Write([]byte(`{"method":"jara/stop"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the session stopped", func() bool { return one.daemons() == 0 })
	one.run()
	waitFor(t, "the lease is released", func() bool {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Lease.State == "released"
	})
	time.Sleep(3 * time.Second)
	if ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]; ws.Lease.State != "released" || ws.Lease.Epoch != 1 {
		t.Fatalf("a stopped session went on: %+v", ws.Lease)
	}
}

// A worker lost while the control plane is down has its turn continued too;
// one that comes back with its session keeps it.
func TestAWorkerLostDuringARestart(t *testing.T) {
	for _, lost := range []bool{true, false} {
		t.Run(map[bool]string{true: "lost", false: "back"}[lost], func(t *testing.T) {
			cpHome, _ := setup(t)
			one := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
			startWorker(t, cpHome, "build-2", "JARA_FAKE_ROLLOUTS=1")
			startLongTurn(t, cpHome, "build-1")
			stopCP()
			if lost {
				one.kill()
				killSessionDaemons(one.data)
			}
			runCP(t, cpHome, "cp.test:2222")
			if lost {
				waitFor(t, "the turn continues on build-2", continuedOn(t, cpHome, "build-2"))
			} else {
				time.Sleep(2*offlineAfter + time.Second)
				if ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]; ws.Machine != "build-1" || ws.Lease.Epoch != 1 || ws.Session != "busy" {
					t.Fatalf("a session that lived on moved: %s %+v", ws.Machine, ws.Lease)
				}
			}
			admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
		})
	}
}
