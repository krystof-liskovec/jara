package machine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/cpstore"
)

// releaseBinary builds Jara as release version.
func releaseBinary(t *testing.T, version string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "jara")
	build := exec.Command("go", "build", "-o", binary, "-ldflags",
		"-X krystof.liskovec/jara/internal/buildinfo.release="+version, "krystof.liskovec/jara/cmd/jara")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build release %s: %v\n%s", version, err, out)
	}
	return binary
}

func versions(t *testing.T, cpHome string) map[string]string {
	out := map[string]string{}
	for _, m := range admin(t, cpHome, controlplane.AdminRequest{Command: "machines"}).Machines {
		if m.Linked {
			out[m.Name] = m.JaraVersion
		}
	}
	return out
}

func updates(t *testing.T, cpHome string) map[string]cpstore.MachineUpdate {
	out := map[string]cpstore.MachineUpdate{}
	for _, u := range admin(t, cpHome, controlplane.AdminRequest{Command: "releases"}).Updates {
		out[u.Machine] = u
	}
	return out
}

func TestARollingUpdateWaitsForTurnsAndStopsOnAFailure(t *testing.T) {
	release := releaseBinary(t, "9.9.9")
	cpHome, _ := setup(t)
	one := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	two := startWorker(t, cpHome, "build-2", "JARA_FAKE_ROLLOUTS=1")
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("build-1: %s", one.log)
			t.Logf("build-2: %s", two.log)
		}
	})
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "build-1"})
	reply := make(chan string, 1)
	go func() {
		a, _ := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "[slow] a long job"})
		reply <- a.Reply
	}()
	waitFor(t, "the turn runs on build-1", func() bool {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Session == "busy"
	})

	admin(t, cpHome, controlplane.AdminRequest{Command: "release-publish", Target: "9.9.9", Value: release})
	waitFor(t, "the idle worker updates first", func() bool { return versions(t, cpHome)["build-2"] == "9.9.9" })
	if v := versions(t, cpHome)["build-1"]; v == "9.9.9" {
		t.Fatal("build-1 updated in the middle of its turn")
	}
	if got := <-reply; !strings.Contains(got, "codex: [slow] a long job") {
		t.Fatalf("the turn on build-1 answered %q", got)
	}
	ids := machineIDs(t, cpHome)
	waitFor(t, "build-1 updates after its turn", func() bool {
		u := updates(t, cpHome)
		return u[ids["build-1"]].State == cpstore.UpdateDone && u[ids["build-2"]].State == cpstore.UpdateDone
	})
	if v := versions(t, cpHome); v["build-1"] != "9.9.9" || v["build-2"] != "9.9.9" {
		t.Fatalf("versions after the rollout: %v", v)
	}
	_, events := transcript(t, cpHome)
	for _, e := range events {
		if e.Epoch != 1 {
			t.Fatalf("the turn moved off build-1: event %d at epoch %d", e.Seq, e.Epoch)
		}
	}

	// A release whose binary dies at start is rolled back on the first
	// worker, and the rollout stops there.
	broken := filepath.Join(t.TempDir(), "jara")
	script := "#!/bin/sh\nif [ \"$1\" = _version ]; then echo 9.9.10; exit 0; fi\nexit 3\n"
	if err := os.WriteFile(broken, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "release-publish", Target: "9.9.10", Value: broken})
	var failed string
	waitFor(t, "the broken update fails", func() bool {
		for id, u := range updates(t, cpHome) {
			if u.Version == "9.9.10" && u.State == cpstore.UpdateFailed {
				failed = id
				return true
			}
		}
		return false
	})
	waitFor(t, "the failed worker is back on 9.9.9", func() bool {
		v := versions(t, cpHome)
		return v["build-1"] == "9.9.9" && v["build-2"] == "9.9.9"
	})
	for id, u := range updates(t, cpHome) {
		if id != failed && u.Version == "9.9.10" {
			t.Fatalf("the rollout went on after a failure: %+v", u)
		}
	}
	// The worker that went back said why.
	if u := updates(t, cpHome)[failed]; !strings.Contains(u.Reason, "came back on 9.9.9: version 9.9.10 stopped before it linked") {
		t.Fatalf("the failure's reason: %q", u.Reason)
	}
}

func machineIDs(t *testing.T, cpHome string) map[string]string {
	out := map[string]string{}
	for _, m := range admin(t, cpHome, controlplane.AdminRequest{Command: "machines"}).Machines {
		out[m.Name] = m.ID
	}
	return out
}

func TestAClientInstallsTheReleaseItIsOffered(t *testing.T) {
	release := releaseBinary(t, "9.9.9")
	cpHome, _ := setup(t)
	laptop := startMachine(t, cpHome, "client", "laptop")
	if _, ok := AvailableUpdate(laptop.dir); ok {
		t.Fatal("an update is offered before any release")
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "release-publish", Target: "9.9.9", Value: release})
	waitFor(t, "the linked client hears of the release", func() bool {
		p, ok := AvailableUpdate(laptop.dir)
		return ok && p.Version == "9.9.9"
	})
	if v := versions(t, cpHome)["laptop"]; v == "9.9.9" {
		t.Fatal("the control plane updated a client")
	}

	// A client that links later learns of it from the welcome.
	_ = os.Remove(releasePath(laptop.dir))
	laptop.kill()
	laptop.run()
	waitFor(t, "the relinked client hears of the release", func() bool {
		_, ok := AvailableUpdate(laptop.dir)
		return ok
	})

	installed := filepath.Join(t.TempDir(), "jara")
	data, err := os.ReadFile(jaraBinary)
	if err == nil {
		err = os.WriteFile(installed, data, 0755)
	}
	if err != nil {
		t.Fatal(err)
	}
	version, err := installUpdate(laptop.dir, installed)
	if err != nil || version != "9.9.9" {
		t.Fatalf("install: %q, %v", version, err)
	}
	out, err := exec.Command(installed, "_version").Output()
	if err != nil || strings.TrimSpace(string(out)) != "9.9.9" {
		t.Fatalf("the installed binary reports %q, %v", out, err)
	}
}
