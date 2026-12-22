package journal

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A quiet workspace's files are not looked at, until a session writes there
// or, for one that does not mark the directory, a while passed.
func TestAReaderLeavesAQuietWorkspaceAlone(t *testing.T) {
	root := t.TempDir()
	if err := Begin(root, "ws", 1, nil); err != nil {
		t.Fatal(err)
	}
	w := Open(root, "ws")
	dir := filepath.Join(root, "ws")
	file := filepath.Join(dir, "conv.jsonl")
	appendEvents(t, w, "conv", 1)
	r := NewReader(root)
	if got := seqs(must(r.Pending(10))); len(got) != 1 {
		t.Fatalf("pending %v", got)
	}
	if err := Ack(root, "ws", "conv", 1); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	look := func() time.Time {
		t.Helper()
		if got := must(r.Pending(10)); len(got) != 0 {
			t.Fatalf("pending %v", got)
		}
		return r.spaces[dir].at
	}
	first := look()
	if again := look(); !again.Equal(first) {
		t.Fatal("a quiet workspace was looked at again")
	}

	// An event of a session that does not mark the directory.
	info := must(os.Stat(dir))
	appendEvents(t, w, "conv", 1)
	if err := os.Chtimes(dir, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := must(r.Pending(10)); len(got) != 0 {
		t.Fatalf("pending %v before the next look", got)
	}
	q := r.spaces[dir]
	q.at = q.at.Add(-quietLook)
	r.spaces[dir] = q
	if got := seqs(must(r.Pending(10))); len(got) != 1 || got[0] != 2 {
		t.Fatalf("pending %v", got)
	}

	// The next one marks it, and is found at once.
	if err := Ack(root, "ws", "conv", 2); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	look()
	appendEvents(t, w, "conv", 1)
	if got := seqs(must(r.Pending(10))); len(got) != 1 || got[0] != 3 {
		t.Fatalf("pending %v", got)
	}
}
