package machine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/wire"
)

// A machine whose Jara is too old for the control plane, as after a
// control plane upgrade that raised the link version, still links in
// limited mode: it uploads its offline work and is offered or given the
// release, and nothing else.
func TestAMachineTooOldForTheControlPlaneCatchesUp(t *testing.T) {
	release := releaseBinary(t, "9.9.9")
	cpHome, _ := setup(t)
	t.Cleanup(func() { controlplane.SetMinLinkVersion(wire.MinLinkVersion) })
	laptop, added := laptopWithFolder(t, cpHome)
	admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "project", On: "laptop", Prompt: "first"})
	waitFor(t, "the first turn is stored", func() bool {
		list := conversations(t, cpHome)
		return len(list) == 1 && len(events(t, cpHome, list[0].ID)) == 4
	})
	conversation := conversations(t, cpHome)[0].ID
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})

	setOnline(t, laptop, false)
	readyOn(t, laptop.dir, "project", "")
	localTurn(t, laptop, added.Workspace, conversation, "on the plane")
	if err := os.WriteFile(filepath.Join(added.Path, "offline.txt"), []byte("written offline\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Meanwhile the control plane moved to a newer link version.
	controlplane.SetMinLinkVersion(wire.LinkVersion + 1)
	worker := startWorker(t, cpHome, "build-1")
	setOnline(t, laptop, true)
	waitFor(t, "the offline turn reaches the control plane", func() bool { return len(events(t, cpHome, conversation)) == 8 })
	mirror := filepath.Join(cpHome, "mirrors", added.Workspace+".git")
	waitFor(t, "the offline file reaches a checkpoint", func() bool {
		latest := gitIn(t, mirror, "for-each-ref", "--sort=-committerdate", "--count=1", "--format=%(refname)", "refs/jara/")
		out, err := exec.Command("git", "-C", mirror, "show", latest+":offline.txt").CombinedOutput()
		return err == nil && strings.TrimSpace(string(out)) == "written offline"
	})
	if !strings.Contains(laptop.log.String(), "too old for the control plane") {
		t.Fatalf("the laptop was not told:\n%s", laptop.log)
	}

	// Nothing else: no windows on its session, no work on the old worker.
	if _, err := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "project", Prompt: "more"}); err == nil ||
		!strings.Contains(err.Error(), "too old") {
		t.Fatalf("a window on the limited laptop's session: %v", err)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	if _, err := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "build-1"}); err == nil ||
		!strings.Contains(err.Error(), "too old") {
		t.Fatalf("work placed on the limited worker: %v", err)
	}

	// The release reaches both: the worker is updated, the laptop offered it.
	admin(t, cpHome, controlplane.AdminRequest{Command: "release-publish", Target: "9.9.9", Value: release})
	waitFor(t, "the limited worker is updated", func() bool { return versions(t, cpHome)["build-1"] == "9.9.9" })
	if p, ok := AvailableUpdate(laptop.dir); !ok || p.Version != "9.9.9" {
		t.Fatalf("the laptop was not offered the release: %+v %v", p, ok)
	}
	_ = worker
}
