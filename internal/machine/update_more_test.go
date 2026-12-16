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
)

// fakeNPM stands in for npm install --prefix P PACKAGE@VERSION: the package
// it makes has a command that reports VERSION and, as the agent, runs the
// fake agent, unless VERSION is $FAKE_NPM_BROKEN (it then dies) or
// $FAKE_NPM_MISSING (it does not install).
const fakeNPM = `#!/bin/sh
set -eu
prefix= spec=
while [ $# -gt 0 ]; do
  case "$1" in --prefix) prefix=$2; shift 2 ;; -*) shift ;; install) shift ;; *) spec=$1; shift ;; esac
done
pkg=${spec%@*} version=${spec##*@}
[ "$version" = "${FAKE_NPM_MISSING:-}" ] && { echo "npm error 404 No match found for version $version" >&2; exit 1; }
agent=${pkg##*/}
[ "$agent" = claude-code ] && agent=claude
dir="$prefix/node_modules/$pkg"
mkdir -p "$dir/bin"
printf '{"name":"%s","bin":{"%s":"bin/%s"}}\n' "$pkg" "$agent" "$agent" > "$dir/package.json"
broken=false
[ "$version" = "${FAKE_NPM_BROKEN:-}" ] && broken=true
cat > "$dir/bin/$agent" <<EOF
#!/bin/sh
if [ "\$1" = --version ]; then echo "$agent-cli $version"; exit 0; fi
$broken && exit 7
exec "$FAKE_AGENT_BINARY" "\$@"
EOF
chmod +x "$dir/bin/$agent"
`

func pinWorker(t *testing.T, cpHome, name string) *worker {
	t.Helper()
	npm := filepath.Join(t.TempDir(), "npm")
	if err := os.WriteFile(npm, []byte(fakeNPM), 0700); err != nil {
		t.Fatal(err)
	}
	return startWorker(t, cpHome, name, "JARA_NPM="+npm, "FAKE_AGENT_BINARY="+must(os.Executable()),
		"FAKE_NPM_BROKEN=0.181.0", "FAKE_NPM_MISSING=0.182.0")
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

// The control plane pins the agents' versions; a worker installs them in
// its machine folder and its sessions run them. A pinned version that does
// not run is rolled back on the worker, and the rollout stops.
func TestWorkersInstallTheAgentVersionsTheControlPlanePins(t *testing.T) {
	cpHome, _ := setup(t)
	w := pinWorker(t, cpHome, "build-1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "config-set", Key: "codex-version", Value: "0.180.0"})
	waitFor(t, "the worker runs the pinned Codex", func() bool {
		return machineNamed(t, cpHome, "build-1").Agents["codex"] == "0.180.0" && updateOf(t, cpHome, "build-1").State == cpstore.UpdateDone
	})
	if u := updateOf(t, cpHome, "build-1"); u.Version != "codex 0.180.0" {
		t.Fatalf("update record %+v", u)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	if a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "hello"}); a.Reply != "codex: hello" {
		t.Fatalf("a session on the pinned Codex answered %q", a.Reply)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
	launcher := filepath.Join(w.dir, "agents", "codex-0.180.0", "codex")
	if !strings.Contains(readText(t, filepath.Join(w.dir, "agents", "selected.json")), launcher) {
		t.Fatal("the pinned launcher is not selected")
	}

	// 0.181.0 installs and reports its version, but does not run.
	admin(t, cpHome, controlplane.AdminRequest{Command: "config-set", Key: "codex-version", Value: "0.181.0"})
	waitFor(t, "the broken pin fails", func() bool { return updateOf(t, cpHome, "build-1").State == cpstore.UpdateFailed })
	u := updateOf(t, cpHome, "build-1")
	if !strings.Contains(u.Reason, "codex is 0.180.0, not 0.181.0") || !strings.Contains(u.Reason, "failed their check") {
		t.Fatalf("the failed update: %+v", u)
	}
	if got := machineNamed(t, cpHome, "build-1").Agents["codex"]; got != "0.180.0" {
		t.Fatalf("after going back, codex is %s", got)
	}

	// A version npm does not have fails before anything changes.
	admin(t, cpHome, controlplane.AdminRequest{Command: "config-set", Key: "codex-version", Value: "0.182.0"})
	waitFor(t, "the missing pin fails", func() bool {
		u := updateOf(t, cpHome, "build-1")
		return u.Version == "codex 0.182.0" && u.State == cpstore.UpdateFailed
	})
	if u = updateOf(t, cpHome, "build-1"); !strings.Contains(u.Reason, "No match found for version 0.182.0") {
		t.Fatalf("the missing version: %+v", u)
	}
	if _, err := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "config-set", Key: "codex-version", Value: "latest"}); err == nil {
		t.Fatal("a pin must be an exact version")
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

// A client is told, once a day, when its own agent CLI is older than the
// control plane's pin; it is never changed for it.
func TestAClientIsToldAboutAgentsOlderThanThePins(t *testing.T) {
	dir := t.TempDir()
	codex := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(codex, []byte("#!/bin/sh\necho codex-cli 0.177.4\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARA_CODEX_BIN", codex)
	t.Setenv("JARA_CLAUDE_BIN", filepath.Join(t.TempDir(), "missing"))
	now := time.Now()
	saveAgentPins(dir, map[string]string{"codex": "0.180.0"})
	var out strings.Builder
	noteOldAgents(dir, &out, now)
	if !strings.Contains(out.String(), "Your codex is 0.177.4; your control plane's workers run 0.180.0 (npm install --global @openai/codex@0.180.0)") {
		t.Fatalf("note: %q", out.String())
	}
	out.Reset()
	if noteOldAgents(dir, &out, now.Add(time.Hour)); out.Len() != 0 {
		t.Fatalf("told twice in a day: %q", out.String())
	}
	saveAgentPins(dir, map[string]string{"codex": "0.177.0"})
	if noteOldAgents(dir, &out, now); out.Len() != 0 {
		t.Fatalf("a newer CLI than the pin: %q", out.String())
	}
	for _, c := range []struct {
		a, b  string
		older bool
	}{{"0.9.0", "0.10.0", true}, {"1.2.3", "1.2.3", false}, {"2.1.350", "2.1.349", false}, {"unknown", "1.0.0", false}, {"1.0.0-beta.1", "1.0.1", true}} {
		if got := olderVersion(c.a, c.b); got != c.older {
			t.Errorf("olderVersion(%s, %s) = %v", c.a, c.b, got)
		}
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
