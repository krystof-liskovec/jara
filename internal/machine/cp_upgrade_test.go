package machine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"krystof.liskovec/jara/internal/controlplane"
)

func TestTheControlPlaneUpgradesAndRollsBack(t *testing.T) {
	home := t.TempDir()
	log := &syncBuffer{}
	supervisor := exec.Command(jaraBinary, "cp", "run")
	supervisor.Env = append(os.Environ(), "JARA_CP_HOME="+home)
	supervisor.Stdout, supervisor.Stderr = log, log
	if err := supervisor.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = supervisor.Process.Signal(syscall.SIGTERM)
		_ = supervisor.Wait()
		if t.Failed() {
			t.Logf("control plane log:\n%s", log)
		}
	})
	version := func() string {
		a, err := controlplane.Admin(home, controlplane.AdminRequest{Command: "version"})
		if err != nil {
			return ""
		}
		return a.Value
	}
	waitFor(t, "the control plane answers", func() bool { return version() != "" })
	admin(t, home, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	upgrade := func(v, binary string) (string, error) {
		cmd := exec.Command(jaraBinary, "cp", "upgrade", v, binary)
		cmd.Env = append(os.Environ(), "JARA_CP_HOME="+home)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	keptItsData := func() {
		t.Helper()
		if ws := admin(t, home, controlplane.AdminRequest{Command: "workspaces"}).Workspaces; len(ws) != 1 || ws[0].Name != "demo" {
			t.Fatalf("workspaces after the upgrade: %+v", ws)
		}
	}

	if out, err := upgrade("9.9.9", releaseBinary(t, "9.9.9")); err != nil || version() != "9.9.9" {
		t.Fatalf("upgrade to 9.9.9: %v\n%s", err, out)
	}
	keptItsData()
	waitFor(t, "the new version publishes itself for the workers", func() bool {
		for _, r := range admin(t, home, controlplane.AdminRequest{Command: "releases"}).Releases {
			if r.Version == "9.9.9" {
				return true
			}
		}
		return false
	})

	script := func(v, check string) string {
		path := filepath.Join(t.TempDir(), "jara")
		text := "#!/bin/sh\ncase \"$1 $2\" in\n_version*) echo " + v + " ;;\n\"cp _check\") " + check + " ;;\n\"cp serve\") : > \"$JARA_CP_HOME/cp.db\"; exit 3 ;;\n*) exit 3 ;;\nesac\n"
		if err := os.WriteFile(path, []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// A version that wipes the store and dies: the supervisor goes back on
	// the store as it was.
	out, err := upgrade("9.9.10", script("9.9.10", `exec "`+jaraBinary+`" cp _check "$3"`))
	if err == nil || !strings.Contains(out, "went back to 9.9.9") || version() != "9.9.9" {
		t.Fatalf("a broken upgrade: %v, now %q\n%s", err, version(), out)
	}
	keptItsData()
	if backups, _ := filepath.Glob(filepath.Join(home, "backups", "*", "cp.db")); len(backups) != 2 {
		t.Fatalf("backups: %v", backups)
	}

	// A version that cannot use the store is not installed at all.
	out, err = upgrade("9.9.11", script("9.9.11", "echo the schema is too new; exit 1"))
	if err == nil || !strings.Contains(out, "cannot use this store") || version() != "9.9.9" {
		t.Fatalf("a failed check: %v\n%s", err, out)
	}
	if _, err = os.Stat(filepath.Join(home, "versions", "9.9.11")); err == nil {
		t.Fatal("a version that failed its check was installed")
	}
}
