package journal

import "testing"

// A control plane restored from a backup gets this machine's events again,
// also those a later session counted as its own; what another machine wrote
// in between stays counted.
func TestRewindGoesBehindTheBase(t *testing.T) {
	root := t.TempDir()
	_ = Begin(root, "w", 1, nil)
	appendEvents(t, Open(root, "w"), "c", 4)
	_ = Ack(root, "w", "c", 4)
	_ = Begin(root, "w", 2, map[string]int64{"c": 4})
	if moved, err := Rewind(root, "w", "c", 2); err != nil || !moved {
		t.Fatalf("moved %v, %v", moved, err)
	}
	pending, err := Pending(root, 10)
	if err != nil || len(pending) != 1 || pending[0].Events[0].Seq != 3 || len(pending[0].Events) != 2 {
		t.Fatalf("pending %+v, %v", pending, err)
	}

	_ = Ack(root, "w", "c", 4)
	_ = Begin(root, "w", 4, map[string]int64{"c": 8}) // 5 to 8 were written elsewhere
	if _, err = Rewind(root, "w", "c", 2); err != nil {
		t.Fatal(err)
	}
	appendEvents(t, Open(root, "w"), "c", 1)
	if pending, _ = Pending(root, 10); len(pending) != 1 || pending[0].Events[0].Seq != 9 {
		t.Fatalf("the next event does not follow 8: %+v", pending)
	}
}
