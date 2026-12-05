package jara

import (
	"slices"
	"strings"
	"testing"
)

func TestValidTimezone(t *testing.T) {
	for _, name := range []string{"Europe/Prague", "UTC", "America/Argentina/Buenos_Aires"} {
		if !validTimezone(name) {
			t.Errorf("rejected %q", name)
		}
	}
	for _, name := range []string{"", "Local", "../etc/passwd", "Europe/Nowhere", "UTC; rm -rf /", "Europe/Prague\n"} {
		if validTimezone(name) {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestAddMissingTimezoneKeepsAnExistingOne(t *testing.T) {
	t.Setenv("TZ", "Europe/Prague")
	settings := map[string]string{}
	env, added := addMissingTimezone([]byte("CODEX_VERSION=1.0.0\n"), settings)
	if !added || !strings.Contains(string(env), "JARA_TIMEZONE=Europe/Prague\n") || settings[timezoneSetting] != "Europe/Prague" {
		t.Fatalf("timezone not recorded: %q %v", env, settings)
	}
	t.Setenv("TZ", "Asia/Tokyo")
	if again, added := addMissingTimezone(env, settings); added || string(again) != string(env) {
		t.Fatalf("existing timezone was replaced: %q", again)
	}
}

func TestNativeRunArgsPassTimezone(t *testing.T) {
	d := newNativeDeployment("work", "127.0.0.1", 2222)
	args := nativeRunArgs(d, map[string]string{timezoneSetting: "Europe/Prague"}, "image", "/deploy", "")
	if !slices.Contains(args, "TZ=Europe/Prague") {
		t.Fatalf("TZ missing: %q", args)
	}
	args = nativeRunArgs(d, map[string]string{timezoneSetting: "bad zone"}, "image", "/deploy", "")
	if slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "TZ=") }) {
		t.Fatalf("invalid TZ passed: %q", args)
	}
}
