package controlplane

import (
	"context"
	"database/sql"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
)

// Temporary files an interrupted write left go; young ones may belong to
// a write still running and stay.
func TestLeftoversOfInterruptedWritesAreSwept(t *testing.T) {
	home := t.TempDir()
	s := &Server{home: home, log: log.New(io.Discard, "", 0)}
	old := time.Now().Add(-2 * leftoverAge)
	write := func(rel string, at time.Time) string {
		path := filepath.Join(home, rel)
		_ = os.MkdirAll(filepath.Dir(path), 0700)
		if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(path, at, at)
		return path
	}
	stale := []string{
		write("releases/1.2.3/jara-linux-amd64.tmp", old),
		write("versions/1.2.3/jara.tmp", old),
		write("events/th-1/000001.jsonl.zst.tmp", old),
		write("native/th-1/codex-x.jsonl.tmp", old),
	}
	check := write("checks/abc/cp.db", old)
	_ = os.Chtimes(filepath.Dir(check), old, old)
	stale = append(stale, filepath.Dir(check))
	kept := []string{
		write("versions/1.2.4/jara.tmp", time.Now()), // jara-cp upgrade copying it now
		write("releases/1.2.3/jara-linux-amd64", old),
		write("events/th-1/000001.jsonl", old),
	}
	s.sweepLeftovers()
	for _, p := range stale {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", p, err)
		}
	}
	for _, p := range kept {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s went: %v", p, err)
		}
	}
}

// A backup of a stopped store is the database alone, with what its
// write-ahead log held.
func TestABackupIsOneFile(t *testing.T) {
	live := t.TempDir()
	st, err := cpstore.Open(live)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err = st.SetMeta(context.Background(), "address", "cp.lan:22", "owner"); err != nil {
		t.Fatal(err)
	}
	// The store as a crash leaves it: the database and its log.
	home := t.TempDir()
	for _, name := range []string{"cp.db", "cp.db-wal"} {
		data, err := os.ReadFile(filepath.Join(live, name))
		if err != nil {
			t.Fatal(err)
		}
		if name == "cp.db-wal" && len(data) == 0 {
			t.Fatal("the log is empty")
		}
		_ = os.WriteFile(filepath.Join(home, name), data, 0600)
	}
	backup := filepath.Join(home, "backups", "b")
	if err = backUpStore(home, backup, log.New(io.Discard, "", 0)); err != nil {
		t.Fatal(err)
	}
	if files, _ := os.ReadDir(backup); len(files) != 1 {
		t.Fatalf("the backup has %d files", len(files))
	}
	// A rollback puts it in place of the store and its log.
	_ = os.MkdirAll(versionsDir(home), 0700)
	_ = os.WriteFile(filepath.Join(home, "cp.db-wal"), []byte("what the new version wrote"), 0600)
	if err = rollBack(home, "", home, backup); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(home, "cp.db-wal")); !os.IsNotExist(err) {
		t.Fatalf("the store kept a log after the rollback: %v", err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(home, "cp.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var value string
	if err = db.QueryRow(`SELECT value FROM meta WHERE key = 'address'`).Scan(&value); err != nil || value != "cp.lan:22" {
		t.Fatalf("the backup lost a write: %q %v", value, err)
	}
}
