package jara

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJaraOffersTheControlPlanesRelease(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("config.json", `{"machine_id":"m-1","name":"laptop","role":"client","addresses":["cp:22"]}`)
	write("release.json", `{"version":"9.9.9","name":"jara-linux-amd64","sha256":"00","size":1}`)
	now := time.Now()
	offer := func(answer string) (updated bool, out string) {
		var b strings.Builder
		err := offerClientRelease(dir, bufio.NewReader(strings.NewReader(answer)), &b, now,
			func(string, io.Writer) error { updated = true; return nil })
		if err != nil {
			t.Fatal(err)
		}
		return updated, b.String()
	}
	if updated, out := offer("n\n"); updated || !strings.Contains(out, "Jara 9.9.9 is available") {
		t.Fatalf("declined: updated %v, %q", updated, out)
	}
	if updated, out := offer("y\n"); updated || out != "" {
		t.Fatalf("offered again within a day: updated %v, %q", updated, out)
	}
	now = now.Add(25 * time.Hour)
	if updated, _ := offer("\n"); !updated {
		t.Fatal("not offered again after a day, or the default answer is not yes")
	}
	write("config.json", `{"machine_id":"m-1","name":"build-1","role":"worker","addresses":["cp:22"]}`)
	if updated, out := offer("y\n"); updated || out != "" {
		t.Fatalf("a worker was offered an update: %q", out)
	}
}
