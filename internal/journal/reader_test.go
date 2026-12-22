package journal

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func appendEvents(t *testing.T, w *Writer, conversation string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := w.Append(conversation, "note", map[string]int{"n": i}); err != nil {
			t.Fatal(err)
		}
	}
}

func seqs(batches []Batch) []int64 {
	var out []int64
	for _, b := range batches {
		for _, e := range b.Events {
			out = append(out, e.Seq)
		}
	}
	return out
}

func TestAReaderReadsOnFromWhereTheAcknowledgedEventsEnd(t *testing.T) {
	root := t.TempDir()
	_ = Begin(root, "w1", 1, nil)
	w := Open(root, "w1")
	appendEvents(t, w, "th", 3)
	r := NewReader(root)
	if got := seqs(must(r.Pending(10))); len(got) != 3 || got[0] != 1 {
		t.Fatalf("first read: %v", got)
	}
	_ = Ack(root, "w1", "th", 3)
	if got := seqs(must(r.Pending(10))); len(got) != 0 {
		t.Fatalf("after the ack: %v", got)
	}
	file := filepath.Join(root, "w1", "th.jsonl")
	info, _ := os.Stat(file)
	if c := r.files[file]; !c.idle || c.offset != info.Size() {
		t.Fatalf("the cursor is not past the acknowledged events: %+v (size %d)", c, info.Size())
	}

	appendEvents(t, w, "th", 2)
	if got := seqs(must(r.Pending(10))); len(got) != 2 || got[0] != 4 {
		t.Fatalf("new events: %v", got)
	}
	if c := r.files[file]; c.offset != info.Size() {
		t.Fatalf("the cursor moved off the first new event: %+v", c)
	}

	// The CP lost events (restored from a backup): it asks from seq 2 on.
	if _, err := Rewind(root, "w1", "th", 1); err != nil {
		t.Fatal(err)
	}
	if got := seqs(must(r.Pending(10))); len(got) != 4 || got[0] != 2 {
		t.Fatalf("after a rewind: %v", got)
	}

	// Set aside, then a new file in its place.
	if err := SetAside(root, "w1", "th"); err != nil {
		t.Fatal(err)
	}
	if got := seqs(must(r.Pending(10))); len(got) != 0 {
		t.Fatalf("after setting aside: %v", got)
	}
	appendEvents(t, Open(root, "w1"), "th", 1)
	if got := seqs(must(r.Pending(10))); len(got) != 1 {
		t.Fatalf("the new file: %v", got)
	}
}

func TestAReaderWaitsForALineStillBeingWritten(t *testing.T) {
	root := t.TempDir()
	_ = Begin(root, "w1", 1, nil)
	appendEvents(t, Open(root, "w1"), "th", 1)
	_ = Ack(root, "w1", "th", 1)
	file := filepath.Join(root, "w1", "th.jsonl")
	r := NewReader(root)
	f, _ := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
	_, _ = f.Write([]byte(`{"seq":2,"epoch":1,"ki`))
	if got := seqs(must(r.Pending(10))); len(got) != 0 {
		t.Fatalf("half a line: %v", got)
	}
	_, _ = f.Write([]byte(`nd":"note"}` + "\n"))
	f.Close()
	if got := seqs(must(r.Pending(10))); len(got) != 1 || got[0] != 2 {
		t.Fatalf("the finished line: %v", got)
	}
}

func TestAWriterFollowsANewEpoch(t *testing.T) {
	root := t.TempDir()
	_ = Begin(root, "w1", 1, nil)
	w := Open(root, "w1")
	appendEvents(t, w, "th", 1)
	_ = Begin(root, "w1", 2, nil)
	appendEvents(t, w, "th", 1)
	batches := must(Pending(root, 10))
	if len(batches) != 1 || batches[0].Epoch != 1 {
		t.Fatalf("first batch: %+v", batches)
	}
	_ = Ack(root, "w1", "th", 1)
	if batches = must(Pending(root, 10)); len(batches) != 1 || batches[0].Epoch != 2 {
		t.Fatalf("the event after Begin is not at the new epoch: %+v", batches)
	}
}

func TestCompactingEmptiesOnlyAcknowledgedQuietJournals(t *testing.T) {
	root := t.TempDir()
	_ = Begin(root, "w1", 1, nil)
	w := Open(root, "w1")
	appendEvents(t, w, "done", 3)
	appendEvents(t, w, "open", 2)
	appendEvents(t, w, "recent", 1)
	_ = Ack(root, "w1", "done", 3)
	_ = Ack(root, "w1", "open", 1)
	_ = Ack(root, "w1", "recent", 1)
	long := time.Now().Add(-48 * time.Hour)
	for _, c := range []string{"done", "open"} {
		_ = os.Chtimes(filepath.Join(root, "w1", c+".jsonl"), long, long)
	}
	if Settled(root, "w1") {
		t.Fatal("settled with an unacknowledged event")
	}
	if err := Compact(root, "w1", 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	size := func(c string) int64 {
		info, err := os.Stat(filepath.Join(root, "w1", c+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	if size("done") != 0 || size("open") == 0 || size("recent") == 0 {
		t.Fatalf("sizes: done %d, open %d, recent %d", size("done"), size("open"), size("recent"))
	}
	if info, _ := os.Stat(filepath.Join(root, "w1", "done.jsonl")); !info.ModTime().Equal(long) {
		t.Fatalf("the compacted file's time changed: %v", info.ModTime())
	}
	if latest := Conversations(root, "w1"); len(latest) != 3 {
		t.Fatalf("conversations after compacting: %v", latest)
	}
	// A new session counts on.
	appendEvents(t, Open(root, "w1"), "done", 1)
	if got := seqs(must(Pending(root, 10))); len(got) != 2 {
		t.Fatalf("after compacting: %v", got)
	}
	for _, b := range must(Pending(root, 10)) {
		if b.Conversation == "done" && b.Events[0].Seq != 4 {
			t.Fatalf("the count started over: %+v", b.Events)
		}
	}
}

func TestRemovingAJournalKeepsWhatWasSetAside(t *testing.T) {
	root := t.TempDir()
	_ = Begin(root, "w1", 1, nil)
	appendEvents(t, Open(root, "w1"), "th", 1)
	appendEvents(t, Open(root, "w1"), "kept", 1)
	_ = Ack(root, "w1", "th", 1)
	if err := SetAside(root, "w1", "kept"); err != nil {
		t.Fatal(err)
	}
	if !Settled(root, "w1") {
		t.Fatal("not settled")
	}
	if err := Remove(root, "w1"); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "w1", "*")); len(left) != 1 || filepath.Base(left[0]) != "aside" {
		t.Fatalf("left: %v", left)
	}
	_ = Begin(root, "w2", 1, nil)
	if err := Remove(root, "w2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "w2")); !os.IsNotExist(err) {
		t.Fatalf("w2's journal is still there: %v", err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
