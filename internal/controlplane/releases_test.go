package controlplane

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"krystof.liskovec/jara/internal/wire"
)

func TestArtifactsAreCompressedOnceAndReadBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "jara-linux-amd64")
	data := append([]byte("\x7fELF"), bytes.Repeat([]byte("binary "), 50000)...)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	compressed, err := compressedArtifact(path)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(compressed)
	if info.Size() >= int64(len(data))/10 {
		t.Fatalf("compressed to %d of %d bytes", info.Size(), len(data))
	}
	f, _ := os.Open(compressed)
	defer f.Close()
	r, err := wire.ReleaseReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read back %d bytes (%v)", len(got), err)
	}
	again, err := compressedArtifact(path)
	if after, _ := os.Stat(again); err != nil || !os.SameFile(info, after) {
		t.Fatalf("compressed again (%v)", err)
	}
}

func TestInstalledVersionsAreLinkedIntoReleases(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "versions", "1.2.3", "jara")
	_ = os.MkdirAll(filepath.Dir(src), 0700)
	data := []byte("the binary")
	if err := os.WriteFile(src, data, 0700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	for _, link := range []bool{true, false} {
		dst := filepath.Join(dir, "releases", "1.2.3", "jara-linux-amd64")
		sha, size, err := copyArtifact(src, dst, link)
		if err != nil || sha != hex.EncodeToString(sum[:]) || size != int64(len(data)) {
			t.Fatalf("link %v: %s %d %v", link, sha, size, err)
		}
		a, _ := os.Stat(src)
		b, _ := os.Stat(dst)
		if os.SameFile(a, b) != link {
			t.Fatalf("link %v: same file %v", link, os.SameFile(a, b))
		}
		if link && a.Sys().(*syscall.Stat_t).Nlink != 2 {
			t.Fatalf("links: %d", a.Sys().(*syscall.Stat_t).Nlink)
		}
		if _, err = os.Stat(dst + ".tmp"); !os.IsNotExist(err) {
			t.Fatalf("left a temporary file: %v", err)
		}
	}
}
