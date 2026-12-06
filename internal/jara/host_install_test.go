package jara

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirectHostProbeReadsTheLoginPathAroundShellNoise(t *testing.T) {
	output := "system=Linux\nmachine=x86_64\nhome=/home/me\n" +
		"Welcome to zsh!\n\n@@JARA-PATH@@/home/me/.local/bin:/usr/bin@@\nbye\n\n@@JARA-FALLBACK@@/usr/bin@@\n"
	p, err := parseDirectHostProbe(output)
	if err != nil || p.Path != "/home/me/.local/bin:/usr/bin" || p.Home != "/home/me" || p.System != "Linux" || p.Machine != "x86_64" {
		t.Fatalf("probe = %+v, %v", p, err)
	}
	// fish repeats the format once per PATH element.
	fish := "home=/home/me\n\n@@JARA-PATH@@/a@@\n\n@@JARA-PATH@@/b@@\n\n@@JARA-FALLBACK@@/usr/bin@@\n"
	if p, err = parseDirectHostProbe(fish); err != nil || p.Path != "/a:/b" {
		t.Fatalf("fish probe = %+v, %v", p, err)
	}
	// A shell that printed nothing usable falls back to the SSH session's PATH.
	plain := "home=/home/me\nmissing=gzip\n\n@@JARA-FALLBACK@@/usr/bin:/bin@@\n"
	if p, err = parseDirectHostProbe(plain); err != nil || p.Path != "/usr/bin:/bin" || len(p.Missing) != 1 || p.Missing[0] != "gzip" {
		t.Fatalf("plain probe = %+v, %v", p, err)
	}
	if _, err = parseDirectHostProbe("home=relative\n\n@@JARA-FALLBACK@@/usr/bin@@\n"); err == nil {
		t.Fatal("a relative home was accepted")
	}
}

func TestHostPlatformNamesGoTargets(t *testing.T) {
	for _, c := range []struct{ system, machine, goos, goarch, goarm string }{
		{"Linux", "x86_64", "linux", "amd64", ""},
		{"Linux", "aarch64", "linux", "arm64", ""},
		{"Linux", "armv7l", "linux", "arm", "7"},
		{"Darwin", "arm64", "darwin", "arm64", ""},
	} {
		goos, goarch, goarm, err := hostPlatform(c.system, c.machine)
		if err != nil || goos != c.goos || goarch != c.goarch || goarm != c.goarm {
			t.Fatalf("%s %s = %s %s %s, %v", c.system, c.machine, goos, goarch, goarm, err)
		}
	}
	if _, _, _, err := hostPlatform("FreeBSD", "amd64"); err == nil {
		t.Fatal("FreeBSD was accepted")
	}
	if _, _, _, err := hostPlatform("Linux", "mips"); err == nil {
		t.Fatal("mips was accepted")
	}
}

func TestDirectHostLauncherRunsJaraWithTheLoginPath(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, directHostDir)
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	fake := "#!/bin/sh\nprintf '%s|%s|%s' \"$PATH\" \"$JARA_SELF\" \"$*\"\n"
	if err := os.WriteFile(filepath.Join(dir, "bin", "jara"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	path := "/opt/it's here:/usr/bin:/bin"
	if err := os.WriteFile(filepath.Join(dir, "jara"), []byte(directHostLauncher(home, path)), 0700); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(filepath.Join(dir, "jara"), "_rpc", "a b").Output()
	if err != nil {
		t.Fatal(err)
	}
	if want := path + "|" + filepath.Join(dir, "jara") + "|_rpc a b"; string(out) != want {
		t.Fatalf("launcher ran %q, want %q", out, want)
	}
}

func TestRemoteJaraRunsTheInstalledLauncher(t *testing.T) {
	if got := remoteJara(Remote{Host: "h"}, "_rpc", "x"); got != "'jara' '_rpc' 'x'" {
		t.Fatalf("default command = %s", got)
	}
	r := Remote{Host: "h", Command: "/home/me/.local/share/jara-host/jara"}
	if got := remoteJara(r, "_rpc", "x"); got != "'/home/me/.local/share/jara-host/jara' '_rpc' 'x'" {
		t.Fatalf("installed command = %s", got)
	}
	if validateRemote(r) != nil || validateRemote(Remote{Host: "h", Command: "jara"}) == nil || validateRemote(Remote{Host: "h", Command: "/a\nb"}) == nil {
		t.Fatal("the remote command is not validated")
	}
}

func TestHostJaraUsesTheLauncherOfADirectInstall(t *testing.T) {
	t.Setenv("JARA_SELF", "")
	if hostJara("jara") != "jara" || directInstall() {
		t.Fatal("the container is mistaken for a direct install")
	}
	if check, required := missingToolCheck("mise"); !required || !strings.HasPrefix(check, "MISSING mise") {
		t.Fatalf("mise in the container = %q %v", check, required)
	}
	t.Setenv("JARA_SELF", "/home/me/.local/share/jara-host/jara")
	if hostJara("jara") != "/home/me/.local/share/jara-host/jara" || !directInstall() {
		t.Fatal("the launcher is not used")
	}
	if check, required := missingToolCheck("mise"); required || !strings.HasPrefix(check, "INFO mise") {
		t.Fatalf("mise on a direct install = %q %v", check, required)
	}
	if _, required := missingToolCheck("tmux"); !required {
		t.Fatal("tmux became optional")
	}
	// A path that would need quoting in a tmux hook or authorized_keys is not used.
	t.Setenv("JARA_SELF", "/home/a b/jara")
	if hostJara("jara") != "jara" {
		t.Fatal("an unsafe launcher path was used")
	}
}
