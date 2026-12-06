package jara

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRemoteShellArgumentsAreLiteral(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip(err)
	}
	value := "space ' quote; $(printf injected) `printf injected`\nline"
	b, err := exec.Command("sh", "-c", shellArgs("printf", "%s", value)).Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != value {
		t.Fatalf("argument was evaluated: %q", b)
	}
}
func TestRequestRoundTrip(t *testing.T) {
	want := Request{ID: "w-one", Resume: true, Subdir: "a b"}
	var got Request
	if err := decode(token(want), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("request changed")
	}
}
func TestSSHNeverDisablesHostVerification(t *testing.T) {
	a := strings.Join(sshArgs(Remote{Host: "example"}, true), " ")
	if !strings.Contains(a, "StrictHostKeyChecking=ask") || !strings.Contains(a, "-tt") {
		t.Fatal(a)
	}
}

// The background version check runs while a conversation owns the terminal:
// its ssh must fail rather than ask to trust a host key.
func TestVersionCheckNeverPromptsOverTheTerminal(t *testing.T) {
	bin := t.TempDir()
	args := filepath.Join(bin, "args")
	writeTestFile(t, bin, "ssh", `#!/bin/sh
echo "$*" > "$ARGS"
echo "Host key verification failed." >&2
exit 255
`, time.Now())
	if err := os.Chmod(filepath.Join(bin, "ssh"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("ARGS", args)
	t.Setenv("JARA_SSH_MULTIPLEX", "0")
	versions := fetchRemoteVersions(Remote{Host: "new.example"})
	if !strings.Contains(versions.Error, "Host key verification failed") {
		t.Fatalf("failure not recorded: %+v", versions)
	}
	got, _ := os.ReadFile(args)
	if !strings.HasPrefix(string(got), "-o BatchMode=yes ") || !strings.Contains(string(got), " -T ") || strings.Contains(string(got), "-tt") {
		t.Fatalf("ssh may prompt: %s", got)
	}
}
