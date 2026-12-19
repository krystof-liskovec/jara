package machine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/deploy"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/testenv"
)

// fakeRegistry serves Codex and Claude Code packages whose executables run
// this test binary as the fake agent.
func fakeRegistry(t *testing.T) *testenv.NPM {
	t.Helper()
	npm := testenv.StartNPM(t, must(os.Executable()))
	t.Setenv("JARA_NPM_REGISTRY", npm.URL)
	return npm
}

func machineNamed(t *testing.T, cpHome, name string) controlplane.MachineStatus {
	t.Helper()
	for _, m := range admin(t, cpHome, controlplane.AdminRequest{Command: "machines"}).Machines {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("no machine %s", name)
	return controlplane.MachineStatus{}
}

func updateOf(t *testing.T, cpHome, name string) cpstore.MachineUpdate {
	return updates(t, cpHome)[machineIDs(t, cpHome)[name]]
}

// The control plane fetches the newest agent versions from npm and every
// worker switches to them; its sessions run them. A version that does not
// run is rolled back on the worker and the rollout stops; one npm lacks
// changes nothing; the owner's pin wins over the newest.
func TestWorkersRunTheAgentVersionsTheControlPlaneFetches(t *testing.T) {
	npm := fakeRegistry(t)
	cpHome, _ := setup(t)
	w := startWorker(t, cpHome, "build-1")
	npm.SetLatest("codex", "0.180.0")
	npm.SetLatest("claude", "2.1.300")
	a := admin(t, cpHome, controlplane.AdminRequest{Command: "agents-update"})
	if !strings.Contains(a.Value, "Codex (their own) → 0.180.0") || !strings.Contains(a.Value, "Claude Code (their own) → 2.1.300") {
		t.Fatalf("update: %q", a.Value)
	}
	waitFor(t, "the worker runs the new agents", func() bool {
		m := machineNamed(t, cpHome, "build-1")
		return m.Agents["codex"] == "0.180.0" && m.Agents["claude"] == "2.1.300" && updateOf(t, cpHome, "build-1").State == cpstore.UpdateDone
	})
	if u := updateOf(t, cpHome, "build-1"); u.Version != "claude 2.1.300, codex 0.180.0" {
		t.Fatalf("update record %+v", u)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "hello"}); a.Reply != "codex: hello" {
		t.Fatalf("a session on the fetched Codex answered %q", a.Reply)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
	launcher := filepath.Join(w.dir, "agents", "codex-0.180.0", "codex")
	if !strings.Contains(readText(t, filepath.Join(w.dir, "agents", "selected.json")), launcher) {
		t.Fatal("the fetched launcher is not selected")
	}
	if a = admin(t, cpHome, controlplane.AdminRequest{Command: "agents-update"}); !strings.Contains(a.Value, "Codex 0.180.0 is the newest") {
		t.Fatalf("nothing newer: %q", a.Value)
	}

	// 0.181.0 installs and reports its version, but does not run.
	npm.Break("0.181.0")
	npm.SetLatest("codex", "0.181.0")
	admin(t, cpHome, controlplane.AdminRequest{Command: "agents-update"})
	waitFor(t, "the broken version fails", func() bool { return updateOf(t, cpHome, "build-1").State == cpstore.UpdateFailed })
	u := updateOf(t, cpHome, "build-1")
	if !strings.Contains(u.Reason, "codex is 0.180.0, not 0.181.0") || !strings.Contains(u.Reason, "failed their check") {
		t.Fatalf("the failed update: %+v", u)
	}
	if got := machineNamed(t, cpHome, "build-1").Agents["codex"]; got != "0.180.0" {
		t.Fatalf("after going back, codex is %s", got)
	}

	// A version npm does not have changes nothing.
	npm.Remove("0.182.0")
	if _, err := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "agents-update", Key: "codex", Value: "0.182.0"}); err == nil ||
		!strings.Contains(err.Error(), "npm has no @openai/codex@0.182.0") {
		t.Fatalf("a missing version: %v", err)
	}
	if _, err := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "config-set", Key: "codex-version", Value: "latest"}); err == nil {
		t.Fatal("a pin must be an exact version")
	}

	// The owner's pin wins over the newest; it is fetched and rolled out.
	admin(t, cpHome, controlplane.AdminRequest{Command: "config-set", Key: "codex-version", Value: "0.179.0"})
	waitFor(t, "the worker runs the pinned version", func() bool {
		u := updateOf(t, cpHome, "build-1")
		return u.Version == "claude 2.1.300, codex 0.179.0" && u.State == cpstore.UpdateDone
	})
	if a = admin(t, cpHome, controlplane.AdminRequest{Command: "agents-update"}); !strings.Contains(a.Value, "Codex stays at 0.179.0: the owner pinned it") {
		t.Fatalf("with a pin: %q", a.Value)
	}
}

// Several workers update at once when the owner allows it, and a forced
// update moves a busy worker's turn to another worker instead of waiting.
func TestParallelAndForcedUpdates(t *testing.T) {
	release := releaseBinary(t, "9.9.9")
	cpHome, _ := setup(t)
	startWorker(t, cpHome, "build-1")
	startWorker(t, cpHome, "build-2")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "build-1"})
	started := time.Now()
	go func() {
		_, _ = controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "[slow] a long job"})
	}()
	waitFor(t, "the turn runs on build-1", func() bool {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Session == "busy"
	})

	admin(t, cpHome, controlplane.AdminRequest{Command: "config-set", Key: "update-parallel", Value: "2"})
	admin(t, cpHome, controlplane.AdminRequest{Command: "release-publish", Target: "9.9.9", Value: release})
	waitFor(t, "build-1 starts updating", func() bool { return updateOf(t, cpHome, "build-1").State != "" })
	if updateOf(t, cpHome, "build-2").State == cpstore.UpdateDone {
		t.Fatal("build-1 waited for build-2: the updates did not run at once")
	}
	waitFor(t, "build-2 updates", func() bool { return versions(t, cpHome)["build-2"] == "9.9.9" })
	if s := updateOf(t, cpHome, "build-1").State; s != cpstore.UpdateDraining {
		t.Fatalf("build-1 in the middle of its turn: %s", s)
	}

	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "release-force", Target: "build-1"}); !strings.Contains(a.Value, "move to other workers") {
		t.Fatalf("force: %q", a.Value)
	}
	waitFor(t, "build-1 updates without finishing its turn", func() bool { return versions(t, cpHome)["build-1"] == "9.9.9" })
	if time.Since(started) > 19*time.Second {
		t.Fatal("build-1 updated only after its turn")
	}
	waitFor(t, "the turn continues on build-2", func() bool {
		_, events := transcript(t, cpHome)
		for _, e := range events {
			if e.Epoch > 1 && strings.Contains(string(e.Data), "was updated while you were working") {
				return true
			}
		}
		return false
	})
	if ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]; ws.Machine != "build-2" {
		t.Fatalf("demo runs on %s", ws.Machine)
	}
}

// A client fetches the agents its control plane runs and its sessions run
// those, not the owner's own; an own agent newer than the control plane's
// is offered to everyone, and "no" holds it back for a day.
func TestAClientRunsTheControlPlanesAgentsAndOffersItsOwnNewerOne(t *testing.T) {
	npm := fakeRegistry(t)
	cpHome, _ := setup(t)
	client := startMachine(t, cpHome, "client", "laptop")
	npm.SetLatest("codex", "0.180.0")
	npm.SetLatest("claude", "2.1.300")
	admin(t, cpHome, controlplane.AdminRequest{Command: "agents-update"})
	waitFor(t, "the client hears of them", func() bool { return len(agentOffer(client.dir).Artifacts) == 2 })
	var out strings.Builder
	if err := syncClientAgents(client.dir, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Fetching Codex 0.180.0 from the control plane") {
		t.Fatalf("sync said %q", out.String())
	}
	selected := readSelectedAgents(client.dir)
	if got := agentVersion(selected["codex"]); got != "0.180.0" {
		t.Fatalf("the client's Codex is %s (%v)", got, selected)
	}
	out.Reset()
	if err := syncClientAgents(client.dir, &out); err != nil || out.Len() != 0 {
		t.Fatalf("a second sync: %v %q", err, out.String())
	}

	own := t.TempDir()
	for agent, report := range map[string]string{"codex": "codex-cli 0.190.0", "claude": "2.1.300 (Claude Code)"} {
		_ = os.WriteFile(filepath.Join(own, agent), []byte("#!/bin/sh\necho '"+report+"'\n"), 0700)
	}
	t.Setenv("PATH", own+string(os.PathListSeparator)+os.Getenv("PATH"))
	now := time.Now()
	out.Reset()
	if err := offerNewerAgents(client.dir, strings.NewReader("y\n"), &out, now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Your Codex is 0.190.0; Jara runs 0.180.0 everywhere") || strings.Contains(out.String(), "Your Claude Code") {
		t.Fatalf("offer: %q", out.String())
	}
	if v := agentOffer(client.dir).Versions["codex"]; v != "0.190.0" {
		t.Fatalf("after yes the control plane runs %s", v)
	}

	_ = os.WriteFile(filepath.Join(own, "codex"), []byte("#!/bin/sh\necho 'codex-cli 0.191.0'\n"), 0700)
	out.Reset()
	if err := offerNewerAgents(client.dir, strings.NewReader("n\n"), &out, now); err != nil || !strings.Contains(out.String(), "0.191.0") {
		t.Fatalf("offer of 0.191.0: %v %q", err, out.String())
	}
	out.Reset()
	if err := offerNewerAgents(client.dir, strings.NewReader(""), &out, now.Add(time.Hour)); err != nil || out.Len() != 0 {
		t.Fatalf("asked again within a day: %v %q", err, out.String())
	}
	if wait, why := updateWait(client.dir, now); wait {
		t.Fatalf("no update runs, but the window waits: %s", why)
	}
	if err := healthCommand(client.dir); err != nil {
		t.Fatalf("a linked machine is unhealthy: %v", err)
	}
	if rtt, err := LinkLatency(client.dir); err != nil || rtt <= 0 || rtt > 2*time.Second {
		t.Fatalf("the link's round trip: %v %v", rtt, err)
	}
	client.kill()
	if err := healthCommand(client.dir); err == nil {
		t.Fatal("a machine without its daemon is healthy")
	}
	if _, err := LinkLatency(client.dir); err == nil {
		t.Fatal("a machine without its daemon measured its link")
	}
}

// A worker reports the image it runs in and the one its Jara belongs with,
// so the control plane shows when a release needs a new image.
func TestAWorkerInAnOlderImageShowsAsOutdated(t *testing.T) {
	cpHome, _ := setup(t)
	stamps := t.TempDir()
	old, current := filepath.Join(stamps, "old"), filepath.Join(stamps, "current")
	_ = os.WriteFile(old, []byte("000000000000\n"), 0600)
	_ = os.WriteFile(current, []byte(deploy.WorkerImageRevision()+"\n"), 0600)
	startWorker(t, cpHome, "build-1", "JARA_WORKER_IMAGE_FILE="+old)
	startWorker(t, cpHome, "build-2", "JARA_WORKER_IMAGE_FILE="+current)
	waitFor(t, "both link", func() bool { return linked(t, cpHome, "build-1") && linked(t, cpHome, "build-2") })
	if m := machineNamed(t, cpHome, "build-1"); !m.ImageOutdated() || m.Capabilities["worker_image"] != "000000000000" {
		t.Fatalf("build-1 in an old image: %+v", m.Capabilities)
	}
	if m := machineNamed(t, cpHome, "build-2"); m.ImageOutdated() {
		t.Fatalf("build-2 in the current image: %+v", m.Capabilities)
	}
}
