package machine

import (
	"context"
	"strings"
	"testing"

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
