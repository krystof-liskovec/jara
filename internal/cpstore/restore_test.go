package cpstore

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Only the database is put back from a backup, as the supervisor does: the
// events written since are still on disk, in open and closed segments, and
// leases go on above them.
func TestEventsOnDiskAreRecovered(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	add := func(from, to, epoch int64) {
		t.Helper()
		if _, err := s.AppendEvents(ctx, w.ID, "th-1", events(from, to, epoch)); err != nil {
			t.Fatal(err)
		}
	}
	add(1, 3, 1)
	backup := t.TempDir()
	if err = s.CopyTo(ctx, backup); err != nil {
		t.Fatal(err)
	}
	add(4, 6, 2)
	long := time.Now().Add(-2 * SegmentIdle)
	_ = os.Chtimes(segmentPath(s.eventDir("th-1"), 1), long, long)
	if n, err := s.CloseSegments(ctx, SegmentIdle); n != 1 || err != nil {
		t.Fatalf("closed %d, %v", n, err)
	}
	add(7, 9, 4)
	s.Close()
	for _, name := range []string{"cp.db-wal", "cp.db-shm"} {
		_ = os.Remove(filepath.Join(dir, name))
	}
	data, err := os.ReadFile(filepath.Join(backup, "cp.db"))
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "cp.db"), data, 0600)
	}
	if err != nil {
		t.Fatal(err)
	}
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, want := range []int{1, 0} { // the second time there is nothing to do
		if n, err := s.RecoverEvents(ctx); n != want || err != nil {
			t.Fatalf("recovered %d, %v; want %d", n, err, want)
		}
	}
	got, err := s.Events(ctx, "th-1", 0, 0)
	if err != nil || len(got) != 9 || got[8].Seq != 9 {
		t.Fatalf("%d events, %v", len(got), err)
	}
	add(10, 10, 4)
	if lease, err := s.Grant(ctx, w.ID, joinTest(t, s, "m").ID, false, "cp"); err != nil || lease.Epoch != 5 {
		t.Fatalf("granted %+v, %v; want an epoch above the events'", lease, err)
	}
}
