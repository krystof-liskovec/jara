package controlplane

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestHomeOwner(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("needs a home owned by a user other than root")
	}
	home := t.TempDir()
	if _, _, ok := homeOwner(os.Geteuid(), home); ok {
		t.Error("a user other than root switched users")
	}
	uid, gid, ok := homeOwner(0, home)
	if !ok || uid != os.Geteuid() || gid != os.Getegid() {
		t.Errorf("root runs as %d:%d (%v), want the home's owner %d:%d", uid, gid, ok, os.Geteuid(), os.Getegid())
	}
	if _, _, ok := homeOwner(0, filepath.Join(home, "missing")); ok {
		t.Error("root switched users for a home that does not exist")
	}
}

func TestWithEnv(t *testing.T) {
	env := []string{"HOME=/root", "PATH=/bin", "HOMEDIR=x"}
	got := withEnv(env, "HOME", "/home/cp")
	want := []string{"PATH=/bin", "HOMEDIR=x", "HOME=/home/cp"}
	if !slices.Equal(got, want) {
		t.Errorf("withEnv = %v, want %v", got, want)
	}
	if env[0] != "HOME=/root" {
		t.Error("withEnv changed its input")
	}
}
