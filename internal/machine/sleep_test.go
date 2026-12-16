package machine

import (
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
)

func TestAClientDrainsBeforeItSleeps(t *testing.T) {
	cpHome, dir := setup(t)
	host := &fakeHost{running: map[string]bool{}}
	sleep := make(chan func(bool), 1)
	ClientHost, WatchSleep = host, func(stop <-chan struct{}, before func(bool)) {
		sleep <- before
		<-stop
	}
	t.Cleanup(func() { ClientHost, WatchSleep = nil, nil })
	linkClient(t, cpHome, dir, "laptop")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "laptop"})
	status := func() controlplane.WorkspaceStatus {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
	}
	if ws := status(); ws.Machine != "laptop" || ws.Lease.State != "running" {
		t.Fatalf("not running on the laptop: %+v", ws)
	}

	before := <-sleep
	before(false) // returns once drained
	if ws := status(); ws.Lease.State != "released" || !strings.Contains(ws.Lease.Reason, "shut down") {
		t.Fatalf("after the drain: %+v", ws.Lease)
	}
	host.mu.Lock()
	calls := strings.Join(host.calls, ",")
	host.mu.Unlock()
	if !strings.Contains(calls, "stop ") {
		t.Fatalf("the session was not stopped: %s", calls)
	}
	waitFor(t, "the laptop takes work again after waking", func() bool {
		_, err := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "laptop"})
		return err == nil
	})
	if ws := status(); ws.Machine != "laptop" || ws.Lease.Epoch != 2 {
		t.Fatalf("after waking: %+v", ws)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
}
