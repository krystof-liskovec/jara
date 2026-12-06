package jara

import (
	"path/filepath"
	"testing"
)

func TestHostUpgradeLockPathMatchesClientLock(t *testing.T) {
	home := t.TempDir()
	want := filepath.Join(home, ".jara-deploy-work.upgrade.lock")
	for _, root := range []string{guidedDeploymentDirectory("work"), "jara-deploy-work"} {
		if got := hostUpgradeLockPath(filepath.Join(home, root)); got != want {
			t.Fatalf("lock for %s = %s, want %s", root, got, want)
		}
	}
}
