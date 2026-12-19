package controlplane

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"

	"krystof.liskovec/jara/internal/buildinfo"
)

// A control plane whose binary changed (a new image) runs it instead of a
// release installed before, and keeps a copy of the store as it was.
func TestTheSupervisorAdoptsAReplacedBinary(t *testing.T) {
	home := t.TempDir()
	logger := log.New(io.Discard, "", 0)
	if err := adoptSelf(home, logger); err != nil {
		t.Fatal(err)
	}
	if got := readVersion(home, "self"); got != buildinfo.Version() {
		t.Fatalf("self is %q", got)
	}
	_ = writeVersion(home, "current", "1.0.0")
	if err := adoptSelf(home, logger); err != nil || readVersion(home, "current") != "1.0.0" {
		t.Fatalf("the same binary dropped the installed release: %v", err)
	}
	_ = writeVersion(home, "self", "0.9.0")
	_ = os.WriteFile(filepath.Join(home, "cp.db"), []byte("store"), 0600)
	if err := adoptSelf(home, logger); err != nil {
		t.Fatal(err)
	}
	if readVersion(home, "current") != "" || readVersion(home, "self") != buildinfo.Version() {
		t.Fatalf("a replaced binary still runs the release %q", readVersion(home, "current"))
	}
	backups, _ := filepath.Glob(filepath.Join(home, "backups", "*-0.9.0", "cp.db"))
	if len(backups) != 1 {
		t.Fatalf("store backups: %v", backups)
	}
}

func TestAutoUpdateCanBeTurnedOff(t *testing.T) {
	for value, want := range map[string]bool{"": true, "on": true, "off": false, "0": false, "False": false, "no": false} {
		t.Setenv(AutoUpdateEnv, value)
		if got := autoUpdate(); got != want {
			t.Errorf("%s=%q: auto-update %v", AutoUpdateEnv, value, got)
		}
	}
}
