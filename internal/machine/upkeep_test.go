package machine

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAnIdleSessionsFilesAreCheckedLessOftenWhileTheyStayTheSame(t *testing.T) {
	idle := time.Duration(0)
	var waits []time.Duration
	for i := 0; i < 6; i++ {
		idle = nextIdle(idle, "files", false)
		waits = append(waits, idle)
	}
	if waits[0] != 2*checkpointInterval || waits[1] != 4*checkpointInterval || waits[5] != maxIdleInterval {
		t.Fatalf("waits: %v", waits)
	}
	if got := nextIdle(idle, "turn", false); got != idle {
		t.Fatalf("a turn checkpoint that found nothing changed the wait: %v", got)
	}
	if got := nextIdle(idle, "files", true); got != 0 {
		t.Fatalf("a change did not start over: %v", got)
	}
}

func TestTheSupervisorRemovesVersionsItWillNotStart(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"0.1.0", "0.2.0", "0.3.0", "0.4.0"} {
		if err := os.MkdirAll(filepath.Join(versionsDir(dir), v), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(versionsDir(dir), v, "jara"), []byte("binary"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	_ = writeVersion(dir, "current", "0.4.0")
	_ = writeVersion(dir, "previous", "0.3.0")
	_ = writeVersion(dir, "confirmed", "0.2.0")
	pruneVersions(dir, log.New(io.Discard, "", 0))
	entries, _ := os.ReadDir(versionsDir(dir))
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	if strings.Join(dirs, " ") != "0.2.0 0.3.0 0.4.0" {
		t.Fatalf("versions left: %v", dirs)
	}
	if readVersion(dir, "current") != "0.4.0" {
		t.Fatal("the version files went")
	}
}

func TestAnAgentsVersionIsAskedAgainOnlyWhenItsBinaryChanged(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	launcher := filepath.Join(dir, "codex")
	script := func(version string) {
		text := "#!/bin/sh\necho x >> " + calls + "\necho codex-cli " + version + "\n"
		if err := os.WriteFile(launcher, []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
	}
	count := func() int {
		data, _ := os.ReadFile(calls)
		return strings.Count(string(data), "x")
	}
	script("1.2.3")
	if v := cachedAgentVersion(launcher); v != "1.2.3" {
		t.Fatalf("version %q", v)
	}
	if v := cachedAgentVersion(launcher); v != "1.2.3" || count() != 1 {
		t.Fatalf("asked %d times, version %q", count(), v)
	}
	script("1.2.40")
	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(launcher, later, later)
	if v := cachedAgentVersion(launcher); v != "1.2.40" || count() != 2 {
		t.Fatalf("after an update: asked %d times, version %q", count(), v)
	}
}
