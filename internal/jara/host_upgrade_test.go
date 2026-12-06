package jara

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// upgradeHost is a stand-in Docker host for guided upgrades: ssh runs each
// command on this machine with home as $HOME, and docker keeps its
// containers as files under state.
type upgradeHost struct {
	home, root, state string
}

const (
	upgradeOldID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	upgradeNewID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func newUpgradeHost(t *testing.T) upgradeHost {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("stand-in ssh needs a POSIX shell")
	}
	h := upgradeHost{home: t.TempDir(), state: t.TempDir()}
	h.root = filepath.Join(h.home, ".jara-deploy-work")
	manifest, err := nativeManifestBytes(newNativeDeployment("work", "127.0.0.1", 2222))
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"deploy/.env":              "CODEX_VERSION=0.50.0\nCLAUDE_CODE_VERSION=\nJARA_TIMEZONE=UTC\n",
		"deploy/.jara-native.json": string(manifest),
		"deploy/authorized_keys":   "ssh-ed25519 AAAA device\n",
		"deploy/Dockerfile":        "old\n",
	} {
		h.write(t, filepath.Join(h.root, name), data)
	}
	h.write(t, filepath.Join(h.state, "c", "jara-agent-work"), "old\n")
	if err = os.Mkdir(filepath.Join(h.state, "stopped"), 0700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	h.write(t, filepath.Join(bin, "ssh"), "#!/bin/sh\nfor a; do last=$a; done\nHOME="+quote(h.home)+" exec sh -c \"$last\"\n")
	h.write(t, filepath.Join(bin, "docker"), h.dockerScript())
	for _, name := range []string{"ssh", "docker"} {
		if err = os.Chmod(filepath.Join(bin, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return h
}

func (h upgradeHost) write(t *testing.T, name, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func (h upgradeHost) read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// dockerScript answers what a guided upgrade asks Docker. The old container
// runs Jara 1.0.0, the new one 2.0.0; marker files in state make the new one
// unhealthy or edit the settings while the image builds.
func (h upgradeHost) dockerScript() string {
	s := quote(h.state)
	return `#!/bin/sh
S=` + s + `
echo "$*" >> "$S/log"
resolve() {
  case "$1" in
  ` + upgradeOldID + `) K=old ;;
  ` + upgradeNewID + `) K=new ;;
  *) if [ -f "$S/c/$1" ]; then K=$(cat "$S/c/$1"); else echo "No such container: $1" >&2; exit 1; fi ;;
  esac
}
case "$1" in
inspect)
  resolve "$4"
  case "$3" in
  '{{.Id}}') if [ "$K" = old ]; then echo ` + upgradeOldID + `; else echo ` + upgradeNewID + `; fi ;;
  '{{.State.Running}}') if [ -e "$S/stopped/$K" ]; then echo false; else echo true; fi ;;
  '{{json .HostConfig.SecurityOpt}}') echo '[]' ;;
  *io.jara.project*) echo jara-work ;;
  '{{.Image}}') echo sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc ;;
  *State.Health*) if [ "$K" = new ] && [ -e "$S/unhealthy" ]; then echo unhealthy; else echo healthy; fi ;;
  *) echo "unexpected inspect $*" >&2; exit 1 ;;
  esac ;;
container) resolve "$3" ;;
exec)
  resolve "$6"; shift 6
  case "$*" in
  "codex --version") echo "codex-cli 0.50.0" ;;
  "/opt/jara/bin/jara version") if [ "$K" = old ]; then echo 1.0.0; else echo 2.0.0; fi ;;
  "/opt/jara/bin/jara _maintenance"*) echo '{"Busy":false}' ;;
  "/opt/jara/bin/jara _rpc"*) echo '{"Protocol":` + fmt.Sprint(Protocol) + `,"OK":true}' ;;
  *) echo "unexpected exec $*" >&2; exit 1 ;;
  esac ;;
build) if [ -e "$S/edit-during-build" ]; then echo "# edited" >> ` + quote(filepath.Join(h.root, "deploy/.env")) + `; fi ;;
run)
  case "$*" in
  *--detach*) prev=; for a; do [ "$prev" = --name ] && n=$a; prev=$a; done; echo new > "$S/c/$n"; rm -f "$S/stopped/new" ;;
  *"version --build") echo "2.0.0 source ` + thisBuild().Source + `" ;;
  *"--entrypoint /opt/jara/bin/jara"*) echo 2.0.0 ;;
  esac ;;
stop) resolve "$2"; touch "$S/stopped/$K" ;;
start) resolve "$2"; rm -f "$S/stopped/$K" ;;
rename) mv "$S/c/$2" "$S/c/$3" ;;
rm) n=$2; [ "$n" = -f ] && n=$3; rm "$S/c/$n" ;;
tag|image) ;;
*) echo "unexpected docker $*" >&2; exit 1 ;;
esac
`
}

// containers lists each container name with the version it runs.
func (h upgradeHost) containers(t *testing.T) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(h.state, "c"))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, entry := range entries {
		found[entry.Name()] = strings.TrimSpace(h.read(t, filepath.Join(h.state, "c", entry.Name())))
	}
	return found
}

// leftovers lists what the upgrade left in the host's home besides the
// deployment itself: staging trees, backups and locks.
func (h upgradeHost) leftovers(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(h.home)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if entry.Name() != ".jara-deploy-work" {
			names = append(names, entry.Name())
		}
	}
	return names
}

func upgradeBundle(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	compressed := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(compressed)
	for name, data := range map[string]string{"deploy/Dockerfile": "new\n", "deploy/seccomp/codex.json": "{}\n"} {
		if err := archive.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func runGuidedUpgrade(t *testing.T) (string, error) {
	t.Helper()
	var log bytes.Buffer
	deployment := HostDeployment{Name: "work", Admin: Remote{Host: "docker-host"}, Directory: ".jara-deploy-work"}
	options := deploymentUpgradeOptions{keepCodexVersion: true, keepClaudeVersion: true, assumeYes: true}
	err := upgradeGuidedHost("work", deployment, upgradeBundle(t), "2.0.0", options, verboseUpgrade{out: &log})
	return log.String(), err
}

func TestGuidedUpgradeReplacesTheContainerAndCleansUp(t *testing.T) {
	h := newUpgradeHost(t)
	log, err := runGuidedUpgrade(t)
	if err != nil {
		t.Fatalf("upgrade: %v\n%s", err, log)
	}
	if got := h.containers(t); len(got) != 1 || got["jara-agent-work"] != "new" {
		t.Fatalf("containers after upgrade = %v", got)
	}
	if got := h.read(t, filepath.Join(h.root, "deploy/Dockerfile")); got != "new\n" {
		t.Fatalf("deployed source = %q", got)
	}
	// The host's own settings carry over into the new source tree.
	if got := h.read(t, filepath.Join(h.root, "deploy/authorized_keys")); got != "ssh-ed25519 AAAA device\n" {
		t.Fatalf("authorized keys = %q", got)
	}
	if got := h.read(t, filepath.Join(h.root, "deploy/.env")); !strings.Contains(got, "CODEX_VERSION=0.50.0") {
		t.Fatalf("settings = %q", got)
	}
	if left := h.leftovers(t); len(left) != 0 {
		t.Fatalf("upgrade left %v behind", left)
	}
	calls := h.read(t, filepath.Join(h.state, "log"))
	if !strings.Contains(log, "Upgraded Jara 1.0.0 → 2.0.0") || !strings.Contains(calls, "image rm jara-upgrade-jara-work:previous-") {
		t.Fatalf("log:\n%s\ndocker calls:\n%s", log, calls)
	}
}

func TestGuidedUpgradeRollsBackAnUnhealthyContainer(t *testing.T) {
	h := newUpgradeHost(t)
	h.write(t, filepath.Join(h.state, "unhealthy"), "")
	log, err := runGuidedUpgrade(t)
	if err == nil || !strings.Contains(err.Error(), "previous container and source restored") || !strings.Contains(err.Error(), "unhealthy") {
		t.Fatalf("upgrade error = %v\n%s", err, log)
	}
	if got := h.containers(t); len(got) != 1 || got["jara-agent-work"] != "old" {
		t.Fatalf("containers after rollback = %v", got)
	}
	if _, err = os.Stat(filepath.Join(h.state, "stopped", "old")); !os.IsNotExist(err) {
		t.Fatal("the previous container was not started again")
	}
	if got := h.read(t, filepath.Join(h.root, "deploy/Dockerfile")); got != "old\n" {
		t.Fatalf("source after rollback = %q", got)
	}
	if left := h.leftovers(t); len(left) != 0 {
		t.Fatalf("rollback left %v behind", left)
	}
}

func TestGuidedUpgradeKeepsTheContainerWhenSettingsChangeDuringTheBuild(t *testing.T) {
	h := newUpgradeHost(t)
	h.write(t, filepath.Join(h.state, "edit-during-build"), "")
	log, err := runGuidedUpgrade(t)
	if err == nil || !strings.Contains(err.Error(), "settings changed during build") {
		t.Fatalf("upgrade error = %v\n%s", err, log)
	}
	calls := h.read(t, filepath.Join(h.state, "log"))
	if strings.Contains(calls, "\nstop ") || strings.Contains(calls, "\nrename ") {
		t.Fatalf("the live container was touched:\n%s", calls)
	}
	if got := h.read(t, filepath.Join(h.root, "deploy/Dockerfile")); got != "old\n" {
		t.Fatalf("source = %q", got)
	}
	if left := h.leftovers(t); len(left) != 0 {
		t.Fatalf("upgrade left %v behind", left)
	}
}
