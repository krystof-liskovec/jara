package cpstore

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type segmentRow struct {
	closed     bool
	path, hash string
}

func segmentRows(t *testing.T, s *Store, conversation string) map[int]segmentRow {
	t.Helper()
	rows, err := s.read.Query(`SELECT number, closed, path, sha256 FROM event_segments WHERE conversation = ?`, conversation)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[int]segmentRow{}
	for rows.Next() {
		var n int
		var r segmentRow
		if err = rows.Scan(&n, &r.closed, &r.path, &r.hash); err != nil {
			t.Fatal(err)
		}
		out[n] = r
	}
	return out
}

// Full and idle segments are compressed, recorded with their hash, and
// read back; appends then go to a new segment.
func TestSegmentsCloseWhenFullOrIdle(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	old := segmentLimit
	segmentLimit = 200
	t.Cleanup(func() { segmentLimit = old })
	w, _ := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	for seq := int64(1); seq <= 7; seq++ {
		if _, err := s.AppendEvents(ctx, w.ID, "th-1", events(seq, seq, 1)); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(s.Dir(), "events", "th-1")
	last := lastSegment(dir)
	if last < 2 {
		t.Fatalf("segments: %d", last)
	}
	if info, err := os.Stat(segmentPath(dir, last)); err != nil || info.Size() >= segmentLimit {
		t.Fatalf("the last segment is full: %v", err)
	}
	n, err := s.CloseSegments(ctx, time.Hour)
	if err != nil || n != last-1 {
		t.Fatalf("closed %d of %d full segments: %v", n, last-1, err)
	}
	rows := segmentRows(t, s, "th-1")
	for number := 1; number < last; number++ {
		r := rows[number]
		if !r.closed || r.path != filepath.Base(compressedPath("", number)) || len(r.hash) != 64 {
			t.Fatalf("segment %d: %+v", number, r)
		}
		if sum, _ := fileSHA256(compressedPath(dir, number)); sum != r.hash {
			t.Fatalf("segment %d: hash %s, file %s", number, r.hash, sum)
		}
		if _, err = os.Stat(segmentPath(dir, number)); !os.IsNotExist(err) {
			t.Fatalf("segment %d kept its .jsonl: %v", number, err)
		}
	}
	if rows[last].closed {
		t.Fatal("the open segment closed though it is neither full nor idle")
	}

	// Idle: the open segment closes, and the next append starts another.
	if n, err = s.CloseSegments(ctx, 0); err != nil || n != 1 {
		t.Fatalf("closed %d idle segments: %v", n, err)
	}
	if _, err = s.AppendEvents(ctx, w.ID, "th-1", events(8, 8, 1)); err != nil {
		t.Fatal(err)
	}
	if lastSegment(dir) != last+1 || !segmentClosed(dir, last) {
		t.Fatalf("appended to segment %d after closing %d", lastSegment(dir), last)
	}
	got, err := s.Events(ctx, "th-1", 0, 0)
	if err != nil || len(got) != 8 || got[7].Seq != 8 {
		t.Fatalf("events: %d %v", len(got), err)
	}
	if after, _ := s.Events(ctx, "th-1", 2, 2); len(after) != 2 || after[0].Seq != 3 {
		t.Fatalf("after 2: %+v", after)
	}
}

// A crash may leave a closing segment in both forms, or compressed and
// not yet recorded; readers take either and closing finishes it.
func TestAnInterruptedClosingIsFinished(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	w, _ := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	if _, err := s.AppendEvents(ctx, w.ID, "th-1", events(1, 3, 1)); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.Dir(), "events", "th-1")
	if err := compressFile(segmentPath(dir, 1), compressedPath(dir, 1)); err != nil { // then the crash
		t.Fatal(err)
	}
	if got, err := s.Events(ctx, "th-1", 0, 0); err != nil || len(got) != 3 {
		t.Fatalf("events in both forms: %d %v", len(got), err)
	}
	// An append meanwhile goes to a new segment.
	if _, err := s.AppendEvents(ctx, w.ID, "th-1", events(4, 4, 1)); err != nil || lastSegment(dir) != 2 {
		t.Fatalf("append: %v, segment %d", err, lastSegment(dir))
	}
	_ = os.Remove(segmentPath(dir, 1)) // the crash came after removing it
	if got, err := s.Events(ctx, "th-1", 0, 0); err != nil || len(got) != 4 {
		t.Fatalf("events, compressed and not recorded: %d %v", len(got), err)
	}
	if n, err := s.CloseSegments(ctx, time.Hour); err != nil || n != 1 {
		t.Fatalf("finished %d: %v", n, err)
	}
	if r := segmentRows(t, s, "th-1")[1]; !r.closed || r.hash == "" {
		t.Fatalf("segment 1: %+v", r)
	}
}

// Appending checks only the last byte of a segment that ends with a line.
func TestTrimTornLineKeepsWholeLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	for _, c := range []struct{ in, want string }{
		{"a\nb\n", "a\nb\n"}, {"a\nb", "a\n"}, {"ab", ""}, {"", ""},
	} {
		_ = os.WriteFile(path, []byte(c.in), 0600)
		if err := trimTornLine(path); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(path); string(got) != c.want {
			t.Fatalf("%q: %q, want %q", c.in, got, c.want)
		}
	}
}
