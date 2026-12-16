package journal

import (
	"os"
	"path/filepath"
	"testing"
)

func TestJournalCountsOnSendsAndAcknowledges(t *testing.T) {
	root := t.TempDir()
	if Open(root, "w1") != nil {
		t.Fatal("a workspace without an epoch is journaled")
	}
	if err := Begin(root, "w1", 3, map[string]int64{"th-old": 7}); err != nil {
		t.Fatal(err)
	}
	w := Open(root, "w1")
	for i := 0; i < 3; i++ {
		if err := w.Append("th-new", "item.completed", map[string]int{"n": i}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Append("th-old", "user.message", map[string]string{"text": "again"}); err != nil {
		t.Fatal(err)
	}
	batches, err := Pending(root, 2)
	if err != nil || len(batches) != 2 {
		t.Fatalf("pending: %+v %v", batches, err)
	}
	for _, b := range batches {
		switch b.Conversation {
		case "th-new":
			if len(b.Events) != 2 || b.Events[0].Seq != 1 || b.Epoch != 3 {
				t.Fatalf("th-new batch: %+v", b)
			}
		case "th-old":
			if len(b.Events) != 1 || b.Events[0].Seq != 8 {
				t.Fatalf("th-old continues after the CP's seq: %+v", b)
			}
		}
	}
	if err = Ack(root, "w1", "th-new", 2); err != nil {
		t.Fatal(err)
	}
	if err = Ack(root, "w1", "th-old", 8); err != nil {
		t.Fatal(err)
	}
	batches, _ = Pending(root, 10)
	if len(batches) != 1 || batches[0].Events[0].Seq != 3 {
		t.Fatalf("after acks: %+v", batches)
	}

	// A new epoch starts a new batch, and a reopened writer counts on.
	if err = Begin(root, "w1", 4, nil); err != nil {
		t.Fatal(err)
	}
	if err = Open(root, "w1").Append("th-new", "turn.completed", nil); err != nil {
		t.Fatal(err)
	}
	batches, _ = Pending(root, 10)
	if len(batches) != 1 || len(batches[0].Events) != 1 || batches[0].Epoch != 3 {
		t.Fatalf("epoch split: %+v", batches)
	}
	_ = Ack(root, "w1", "th-new", 3)
	batches, _ = Pending(root, 10)
	if len(batches) != 1 || batches[0].Events[0].Seq != 4 || batches[0].Epoch != 4 {
		t.Fatalf("next epoch: %+v", batches)
	}
}

func TestJournalCutsATornLineAndSetsAside(t *testing.T) {
	root := t.TempDir()
	_ = Begin(root, "w1", 1, nil)
	w := Open(root, "w1")
	_ = w.Append("th", "note", nil)
	path := filepath.Join(root, "w1", "th.jsonl")
	f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	_, _ = f.Write([]byte(`{"seq":2,"ki`))
	f.Close()
	if err := Open(root, "w1").Append("th", "note", nil); err != nil {
		t.Fatal(err)
	}
	batches, _ := Pending(root, 10)
	if len(batches) != 1 || len(batches[0].Events) != 2 || batches[0].Events[1].Seq != 2 {
		t.Fatalf("after a torn line: %+v", batches)
	}
	if err := SetAside(root, "w1", "th"); err != nil {
		t.Fatal(err)
	}
	if batches, _ = Pending(root, 10); len(batches) != 0 {
		t.Fatalf("set aside still pending: %+v", batches)
	}
	if aside, _ := filepath.Glob(filepath.Join(root, "w1", "aside", "th-*.jsonl")); len(aside) != 1 {
		t.Fatalf("aside: %v", aside)
	}
	if Begin(root, "../x", 1, nil) == nil {
		t.Fatal("a path as workspace was accepted")
	}
}
