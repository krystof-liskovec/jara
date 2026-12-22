package machine

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/wire"
)

// After offline work became a fork, the conversation goes on here: its new
// events follow the control plane's line, though more were written offline
// than that line has.
func TestAConversationContinuesAfterItsFork(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	t.Setenv("JARA_MACHINE_HOME", t.TempDir())
	root := journal.Root()
	last := int64(8) // where the control plane's line ends, at epoch 2
	var line, fork []wire.Event
	ours, theirs := net.Pipe()
	cp := wire.NewConn(theirs, func(_ context.Context, method string, params json.RawMessage, _ bool) (any, error) {
		var p wire.AppendParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		switch {
		case method == wire.MethodEventsFork:
			fork = append(fork, p.Events...)
			return wire.ForkResult{Conversation: "fork", AckedSeq: p.Events[len(p.Events)-1].Seq}, nil
		case p.Epoch < 2:
			return nil, wire.Errorf(wire.ReasonStaleEpoch, "moved on")
		case p.FirstSeq != last+1:
			e := wire.Errorf(wire.ReasonGap, "gap")
			e.Data.Expected = last + 1
			return nil, e
		}
		line = append(line, p.Events...)
		last += int64(len(p.Events))
		return wire.AppendResult{AckedSeq: last}, nil
	})
	control := wire.NewConn(ours, nil)
	defer cp.Close()
	defer control.Close()
	reader := journal.NewReader(root)
	ship := func() {
		t.Helper()
		for round := 0; shipOnce(context.Background(), control, root, reader, map[string]time.Time{}, log.New(io.Discard, "", 0), func(string) bool { return false }); round++ {
			if round > 20 {
				t.Fatal("shipping never settles")
			}
		}
	}
	write := func(w *journal.Writer, kinds ...string) {
		t.Helper()
		for _, kind := range kinds {
			if err := w.Append("c", kind, nil); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Events 1–4 are the control plane's; 5–12 were written offline.
	if err := journal.Begin(root, "w", 1, map[string]int64{"c": 4}); err != nil {
		t.Fatal(err)
	}
	write(journal.Open(root, "w"), "off", "off", "off", "off", "off", "off", "off", "off")
	ship()
	if err := journal.Begin(root, "w", 3, map[string]int64{"c": 8}); err != nil {
		t.Fatal(err)
	}
	w := journal.Open(root, "w")
	write(w, "new")
	ship()
	write(w, "newer") // the writer goes on from the new count
	ship()
	if len(line) != 2 || line[0].Seq != 9 || line[0].Kind != "new" || line[1].Seq != 10 || line[1].Kind != "newer" {
		t.Fatalf("the line got %+v", line)
	}
	if len(fork) != 8 || fork[0].Seq != 5 || fork[7].Seq != 12 {
		t.Fatalf("the fork got %+v", fork)
	}
	if !journal.Settled(root, "w") {
		t.Fatal("events are left to send")
	}
}

// Events the control plane lost and no machine has any more leave a gap:
// the later ones wait for them a while, then follow its line without them.
func TestLostEventsDoNotBlockLaterOnes(t *testing.T) {
	t.Setenv("JARA_DATA", t.TempDir())
	root := journal.Root()
	last := int64(3) // restored: it had 6
	ours, theirs := net.Pipe()
	cp := wire.NewConn(theirs, func(_ context.Context, method string, params json.RawMessage, _ bool) (any, error) {
		var p wire.AppendParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if p.FirstSeq != last+1 {
			e := wire.Errorf(wire.ReasonGap, "gap")
			e.Data.Expected = last + 1
			return nil, e
		}
		last += int64(len(p.Events))
		return wire.AppendResult{AckedSeq: last}, nil
	})
	control := wire.NewConn(ours, nil)
	defer cp.Close()
	defer control.Close()
	if err := journal.Begin(root, "w", 2, map[string]int64{"c": 6}); err != nil {
		t.Fatal(err)
	}
	w := journal.Open(root, "w")
	reader, gaps := journal.NewReader(root), map[string]time.Time{}
	send := func(kind string) {
		t.Helper()
		if err := w.Append("c", kind, nil); err != nil {
			t.Fatal(err)
		}
		for round := 0; shipOnce(context.Background(), control, root, reader, gaps, log.New(io.Discard, "", 0), func(string) bool { return false }); round++ {
			if round > 20 {
				t.Fatal("shipping never settles")
			}
		}
	}
	send("seven")
	if last != 3 {
		t.Fatalf("sent past the gap at once: %d", last)
	}
	gaps["c"] = time.Now().Add(-gapWait)
	send("eight")
	if last != 5 {
		t.Fatalf("the control plane has %d events, want both that followed the gap", last)
	}
	send("nine")
	if last != 6 {
		t.Fatalf("the conversation did not go on: %d", last)
	}
}
