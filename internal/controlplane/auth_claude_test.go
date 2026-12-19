package controlplane

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"krystof.liskovec/jara/internal/wire"
)

// Without a claude on PATH, the sign-in runs the package the control plane
// keeps for its own platform.
func TestTheSignInUnpacksTheKeptClaudeCode(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	home := t.TempDir()
	dir := filepath.Join(home, "agents", "claude", "2.1.353")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "linux-"+runtime.GOARCH+".tgz"))
	if err != nil {
		t.Fatal(err)
	}
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	body := []byte("#!/bin/sh\necho claude\n")
	_ = tw.WriteHeader(&tar.Header{Name: "package/README.md", Mode: 0644, Size: 2, Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte("hi"))
	_ = tw.WriteHeader(&tar.Header{Name: "package/claude", Mode: 0755, Size: int64(len(body)), Typeflag: tar.TypeReg})
	_, _ = tw.Write(body)
	_ = tw.Close()
	_ = zw.Close()
	_ = f.Close()
	manifest, _ := json.Marshal([]wire.AgentArtifact{{Agent: "claude", Version: "2.1.353", Arch: runtime.GOARCH, Entry: "package/claude"}})
	if err = os.WriteFile(filepath.Join(dir, "manifest.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}

	bin, cleanup, err := claudeForSignIn(home)
	if err != nil || bin == "" {
		t.Fatalf("%q %v", bin, err)
	}
	got, err := os.ReadFile(bin)
	if err != nil || string(got) != string(body) {
		t.Fatalf("unpacked %q %v", got, err)
	}
	cleanup()
	if _, err = os.Stat(bin); !os.IsNotExist(err) {
		t.Fatalf("left %s behind", bin)
	}
	if bin, _, err = claudeForSignIn(t.TempDir()); bin != "" || err != nil {
		t.Fatalf("found one where none is kept: %q %v", bin, err)
	}
}
