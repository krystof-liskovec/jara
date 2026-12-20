package machine

import (
	"context"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
)

// jara join --replace while the client's daemon is linked: the control plane
// it left revokes the old machine, the daemon links as the new one, and the
// revocation reaching the old link leaves the new join alone. Joining the
// same control plane again works because every join has its own key.
func TestJoinReplaceLeavesThePreviousControlPlane(t *testing.T) {
	cpHome, _ := setup(t)
	pc := startMachine(t, cpHome, "client", "pc")
	waitFor(t, "the link", func() bool { return strings.Contains(pc.log.String(), "linked to the control plane") })

	joined, err := Join(context.Background(), pc.dir, inviteCode(t, cpHome, "client", "pc-new"), "", true)
	if err != nil {
		t.Fatal(err)
	}
	if joined.Previous == nil || joined.Previous.Name != "pc" || joined.LeaveError != nil {
		t.Fatalf("previous %+v, leave error %v", joined.Previous, joined.LeaveError)
	}
	state := map[string]bool{}
	for _, m := range admin(t, cpHome, controlplane.AdminRequest{Command: "machines"}).Machines {
		state[m.Name] = m.RevokedAt != 0
	}
	if revoked, ok := state["pc"]; !ok || !revoked {
		t.Fatalf("the old machine is not revoked: %v", state)
	}
	if revoked, ok := state["pc-new"]; !ok || revoked {
		t.Fatalf("the new machine is not joined: %v", state)
	}
	waitFor(t, "the daemon to link as pc-new", func() bool {
		return strings.Contains(pc.log.String(), "as pc-new (client")
	})
	if c, err := Load(pc.dir); err != nil || c.MachineID != joined.MachineID {
		t.Fatalf("the new join was lost: %+v, %v", c, err)
	}
}

// jara join --replace on the PC mid-session waits for its daemon to stop
// the session, with a final checkpoint of the owner's uncommitted work,
// before it leaves: the folder stays on the control plane, at home on the
// new machine.
func TestJoinReplaceHandsTheSessionsOverFirst(t *testing.T) {
	offlineAfter = time.Minute // only the hand-over can checkpoint it in time
	t.Cleanup(func() { offlineAfter = 3 * time.Second })
	p := startPCProject(t)

	joined, err := Join(context.Background(), p.pc.dir, inviteCode(t, p.cpHome, "client", "pc-new"), "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !joined.HandedOver || joined.HandoverTimedOut || joined.LeaveError != nil {
		t.Fatalf("handed over %v, timed out %v, leave error %v", joined.HandedOver, joined.HandoverTimedOut, joined.LeaveError)
	}
	p.checkpointed(t, 5*time.Second)
	if ws := p.status(t); ws.Lease == nil || ws.Lease.Active() {
		t.Fatalf("the session still runs: %+v", ws.Lease)
	}
}

// jara join --replace on a running worker (docker exec … jara join): its
// link hands its sessions over and ends, the supervisor starts it again on
// the new join, and only then does the control plane it left revoke it.
func TestJoinReplaceOnARunningWorker(t *testing.T) {
	cpHome, _ := setup(t)
	w := startWorker(t, cpHome, "build-1")
	waitFor(t, "the link", func() bool { return strings.Contains(w.log.String(), "as build-1 (worker") })

	joined, err := Join(context.Background(), w.dir, inviteCode(t, cpHome, "worker", "build-2"), "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !joined.HandedOver || joined.HandoverTimedOut || joined.LeaveError != nil {
		t.Fatalf("handed over %v, timed out %v, leave error %v", joined.HandedOver, joined.HandoverTimedOut, joined.LeaveError)
	}
	waitFor(t, "the worker to link as build-2", func() bool {
		return strings.Contains(w.log.String(), "as build-2 (worker")
	})
	if !strings.Contains(w.log.String(), "joined again as build-2") {
		t.Fatalf("the supervisor did not restart it on the new join:\n%s", w.log.String())
	}
	state := map[string]bool{}
	for _, m := range admin(t, cpHome, controlplane.AdminRequest{Command: "machines"}).Machines {
		state[m.Name] = m.RevokedAt != 0
	}
	if !state["build-1"] || state["build-2"] {
		t.Fatalf("machines: %v", state)
	}
	if w.cmd.ProcessState != nil {
		t.Fatal("the supervisor stopped")
	}
}
