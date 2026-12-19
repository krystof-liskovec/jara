package machine

import (
	"os"
	"slices"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
)

// A machine follows the control plane to a new address, keeping the one it
// linked through until it has linked through a new one.
func TestAMachineFollowsTheControlPlanesNewAddress(t *testing.T) {
	cpHome, _ := setup(t)
	w := startWorker(t, cpHome, "build-1")
	waitFor(t, "the link", func() bool { return strings.Contains(w.log.String(), "linked to the control plane at cp.test:2222") })

	admin(t, cpHome, controlplane.AdminRequest{Command: "config-set", Key: "address", Value: "new.test:2222"})
	addresses := func() []string { return must(Load(w.dir)).Addresses }
	waitFor(t, "the new address", func() bool {
		return slices.Equal(addresses(), []string{"new.test:2222", "cp.test:2222"})
	})
	known := string(must(os.ReadFile(knownHostsPath(w.dir))))
	if !strings.Contains(known, "[new.test]:2222 ") || !strings.Contains(known, "[cp.test]:2222 ") {
		t.Fatalf("known hosts:\n%s", known)
	}

	// The next link goes to the new address, which then is the only one.
	w.kill()
	w.run()
	waitFor(t, "a link to the new address", func() bool {
		return strings.Contains(w.log.String(), "linked to the control plane at new.test:2222")
	})
	waitFor(t, "the old address dropped", func() bool { return slices.Equal(addresses(), []string{"new.test:2222"}) })
	if known = string(must(os.ReadFile(knownHostsPath(w.dir)))); strings.Contains(known, "cp.test") {
		t.Fatalf("the old address is still known:\n%s", known)
	}
}
