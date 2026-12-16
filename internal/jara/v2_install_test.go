package jara

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeInstallHost puts an ssh that runs the script here, and a docker that
// logs its arguments and plays a host without containers, first on PATH.
func fakeInstallHost(t *testing.T) (log string) {
	t.Helper()
	bin := t.TempDir()
	log = filepath.Join(t.TempDir(), "docker.log")
	write := func(name, script string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("ssh", "#!/bin/sh\nfor last; do :; done\nexec sh -c \"$last\"\n")
	write("docker", `#!/bin/sh
printf '%s\n' "$*" >> `+shQuote(log)+`
case "$1 $2" in
  "container inspect") [ -n "${FAKE_CONTAINER_EXISTS:-}" ] || exit 1 ;;
esac
case "$*" in
  *"jara cp invite"*) echo "jara2.FIRSTCODE" ;;
  *ssh-keygen*) echo "256 SHA256:hostkey jara-cp (ED25519)" ;;
  *"worker status"*) exit 0 ;;
esac
exit 0
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	// The stand-in ssh runs the install script here: in a home of its own.
	t.Setenv("HOME", t.TempDir())
	return log
}

func TestInstallersBuildAndStartTheImagesOverSSH(t *testing.T) {
	log := fakeInstallHost(t)
	key := filepath.Join(t.TempDir(), "id.pub")
	_ = os.WriteFile(key, []byte("ssh-ed25519 AAAAC3Nza owner@laptop\n"), 0600)
	if err := InstallControlPlane([]string{"admin@cp.lan", "--key", key, "--name", "laptop"}); err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if _, err := os.Stat(filepath.Join(home, ".local/share/jara-install/cp/deploy")); err != nil {
		t.Fatalf("the bundle was not unpacked: %v", err)
	}
	keys, _ := os.ReadFile(filepath.Join(home, ".config/jara-cp/authorized_keys"))
	if string(keys) != "ssh-ed25519 AAAAC3Nza owner@laptop\n" {
		t.Fatalf("owner key: %q", keys)
	}
	if err := InstallWorker([]string{"admin@gpu.lan", "--code", "jara2.WORKER'CODE", "--name", "gpu-1", "--codex-version", "0.177.4"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log)
	calls := string(data)
	for _, want := range []string{
		"build -q -f deploy/cp/Dockerfile -t jara-cp .",
		"-p 2222:22 -e JARA_CP_ADDRESS=cp.lan:2222",
		"invite --client --name laptop",
		"--build-arg CODEX_VERSION=0.177.4",
		"--stop-timeout 30",
		"seccomp=" + filepath.Join(home, ".config/jara-worker/codex-seccomp.json"),
		"-e JARA_JOIN_CODE=jara2.WORKER'CODE -e JARA_WORKER_NAME=gpu-1",
		"-v jara-worker-state:/var/lib/jara",
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("docker was not asked for %q:\n%s", want, calls)
		}
	}
	if err := InstallWorker([]string{"gpu.lan", "--code", "nope"}); err == nil {
		t.Fatal("a worker installed without a code")
	}
	if err := InstallWorker([]string{"gpu.lan"}); err == nil {
		t.Fatal("a new worker installed without a code")
	}

	// A new image for a worker that joined: no code, and the old container
	// is stopped (which drains it) before it is replaced.
	t.Setenv("FAKE_CONTAINER_EXISTS", "1")
	_ = os.Remove(log)
	if err := InstallWorker([]string{"admin@gpu.lan", "--replace"}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(log)
	calls = string(data)
	stop, remove := strings.Index(calls, "stop -t 30 jara-worker\n"), strings.Index(calls, "rm -f jara-worker\n")
	if stop < 0 || remove < stop || !strings.Contains(calls, "-e JARA_JOIN_CODE= ") {
		t.Fatalf("replacing the worker:\n%s", calls)
	}
}
