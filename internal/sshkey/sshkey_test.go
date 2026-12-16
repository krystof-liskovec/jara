package sshkey

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeriveIsStableAndLabelled(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	first, second := Derive("a", secret), Derive("a", append([]byte(nil), secret...))
	if Public(first) != Public(second) {
		t.Fatal("derivation is not deterministic")
	}
	if Public(Derive("a", secret)) == Public(Derive("b", secret)) {
		t.Fatal("labels do not separate keys")
	}
}

func TestPrivatePEMRoundTripsAndMatchesOpenSSH(t *testing.T) {
	key, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParsePrivatePEM(PrivatePEM(key, "test"))
	if err != nil || !parsed.Equal(key) {
		t.Fatalf("round trip: %v", err)
	}
	fingerprint, err := Fingerprint(Public(key) + " comment")
	if err != nil || !strings.HasPrefix(fingerprint, "SHA256:") {
		t.Fatalf("fingerprint %q: %v", fingerprint, err)
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed")
	}
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, PrivatePEM(key, "test"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ssh-keygen", "-y", "-f", path).Output()
	if err != nil || strings.TrimSpace(string(out)) != Public(key)+" test" && strings.TrimSpace(string(out)) != Public(key) {
		t.Fatalf("ssh-keygen read %q: %v", out, err)
	}
	if err := os.WriteFile(path+".pub", []byte(Public(key)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err = exec.Command("ssh-keygen", "-lf", path+".pub").Output()
	if err != nil || !strings.Contains(string(out), fingerprint) {
		t.Fatalf("ssh-keygen fingerprint %q, ours %q: %v", out, fingerprint, err)
	}
}

func TestNormalizeRejectsGarbage(t *testing.T) {
	for _, bad := range []string{"", "ssh-ed25519", "ssh-ed25519 !!!", "command=\"x\" ssh-ed25519 AAAA"} {
		if _, err := Normalize(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
