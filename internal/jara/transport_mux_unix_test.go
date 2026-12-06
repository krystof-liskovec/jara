//go:build unix

package jara

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShortCallsShareOneConnectionPerRemoteIdentity(t *testing.T) {
	t.Setenv("JARA_SSH_MULTIPLEX", "")
	t.Setenv("JARA_SSH_CONFIG", "")
	// t.TempDir is too long a path for sockets.
	runtimeDir, err := os.MkdirTemp("/tmp", "jara-run-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDir) })
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	controlPath := func(r Remote) string {
		args := sshMuxArgs(r)
		for _, arg := range args {
			if path, ok := strings.CutPrefix(arg, "ControlPath="); ok {
				return path
			}
		}
		t.Fatalf("no ControlPath in %v", args)
		return ""
	}
	work := controlPath(Remote{Host: "work", Port: 822})
	if filepath.Dir(work) != filepath.Join(runtimeDir, "jara-ssh") {
		t.Fatalf("control path %s is outside the runtime directory", work)
	}
	if work != controlPath(Remote{Host: "work", Port: 822}) {
		t.Fatal("the same remote must reuse its connection")
	}
	if work == controlPath(Remote{Host: "work", Port: 822, Identity: "/keys/other"}) {
		t.Fatal("a remote with another key must not share a connection")
	}
	if args := strings.Join(sshMuxArgs(Remote{Host: "work"}), " "); !strings.Contains(args, "ControlMaster=auto") || !strings.Contains(args, "ControlPersist="+sshMuxPersist) {
		t.Fatal(args)
	}

	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(t.TempDir(), strings.Repeat("long", 20)))
	if path := controlPath(Remote{Host: "work"}); filepath.Dir(path) != filepath.Join("/tmp", fmt.Sprintf("jara-ssh-%d", os.Getuid())) {
		t.Fatalf("a runtime directory too long for sockets was not skipped: %s", path)
	}

	t.Setenv("JARA_SSH_MULTIPLEX", "0")
	if args := sshMuxArgs(Remote{Host: "work"}); args != nil {
		t.Fatalf("JARA_SSH_MULTIPLEX=0 still shares: %v", args)
	}
}

func TestConnectionSharingNeedsAPrivateDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jara-ssh")
	if !privateDir(dir) {
		t.Fatal("a new directory is private")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if privateDir(dir) {
		t.Fatal("a directory others can enter is not private")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if privateDir(link) {
		t.Fatal("a link is not a private directory")
	}
}
