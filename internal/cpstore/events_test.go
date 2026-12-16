package cpstore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func events(from, to int64, epoch int64) []Event {
	var out []Event
	for seq := from; seq <= to; seq++ {
		data, _ := json.Marshal(map[string]any{"text": "message " + string(rune('a'+seq%26))})
		out = append(out, Event{Seq: seq, At: 1, Epoch: epoch, Kind: "user.message", Data: data})
	}
	return out
}

func TestEventsAppendIdempotentlyAndRefuseGaps(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	w, _ := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	if last, err := s.AppendEvents(ctx, w.ID, "th-1", events(1, 3, 1)); err != nil || last != 3 {
		t.Fatalf("append: %d %v", last, err)
	}
	// A resend overlapping what is stored adds only the new events.
	if last, err := s.AppendEvents(ctx, w.ID, "th-1", events(2, 5, 1)); err != nil || last != 5 {
		t.Fatalf("overlap: %d %v", last, err)
	}
	var gap *GapError
	if _, err := s.AppendEvents(ctx, w.ID, "th-1", events(7, 8, 1)); !errors.As(err, &gap) || gap.Expected != 6 {
		t.Fatalf("gap: %v", err)
	}
	got, err := s.Events(ctx, "th-1", 0, 0)
	if err != nil || len(got) != 5 || got[4].Seq != 5 {
		t.Fatalf("events: %d %v", len(got), err)
	}
	if after, _ := s.Events(ctx, "th-1", 3, 1); len(after) != 1 || after[0].Seq != 4 {
		t.Fatalf("after 3: %+v", after)
	}
	c, err := s.Conversation(ctx, "th-1")
	if err != nil || c.LastSeq != 5 || c.Title != "message b" || c.Workspace != w.ID {
		t.Fatalf("conversation: %+v %v", c, err)
	}
	other, _ := s.CreateWorkspace(ctx, Workspace{Name: "other", Kind: KindGit}, "owner")
	if _, err = s.AppendEvents(ctx, other.ID, "th-1", events(6, 6, 1)); err == nil {
		t.Fatal("another workspace appended to the conversation")
	}
	if _, err = s.AppendEvents(ctx, w.ID, "../x", events(1, 1, 1)); err == nil {
		t.Fatal("a path as conversation id was accepted")
	}
	if list, _ := s.Conversations(ctx, w.ID); len(list) != 1 {
		t.Fatalf("conversations: %+v", list)
	}
}

func TestEventsSurviveATornLineAndAnUncommittedWrite(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	w, _ := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	if _, err := s.AppendEvents(ctx, w.ID, "th-1", events(1, 2, 1)); err != nil {
		t.Fatal(err)
	}
	// A crash wrote event 3 to the segment but never committed it, then
	// tore the next line in half.
	path := filepath.Join(s.Dir(), "events", "th-1", "000001.jsonl")
	f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	line, _ := json.Marshal(events(3, 3, 1)[0])
	_, _ = f.Write(append(line, '\n'))
	_, _ = f.Write([]byte(`{"seq":4,"at":1,"ki`))
	f.Close()
	if got, _ := s.Events(ctx, "th-1", 0, 0); len(got) != 2 {
		t.Fatalf("uncommitted events are visible: %d", len(got))
	}
	// The machine resends 3 and 4.
	if last, err := s.AppendEvents(ctx, w.ID, "th-1", events(3, 4, 1)); err != nil || last != 4 {
		t.Fatalf("resend: %d %v", last, err)
	}
	got, err := s.Events(ctx, "th-1", 0, 0)
	if err != nil || len(got) != 4 {
		t.Fatalf("events after resend: %d %v", len(got), err)
	}
	for i, e := range got {
		if e.Seq != int64(i+1) {
			t.Fatalf("seq %d at %d", e.Seq, i)
		}
	}
}

func TestSegmentsRollOver(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	old := segmentLimit
	segmentLimit = 200
	t.Cleanup(func() { segmentLimit = old })
	w, _ := s.CreateWorkspace(ctx, Workspace{Name: "demo", Kind: KindGit}, "owner")
	for seq := int64(1); seq <= 10; seq++ {
		if _, err := s.AppendEvents(ctx, w.ID, "th-1", events(seq, seq, 1)); err != nil {
			t.Fatal(err)
		}
	}
	if n := lastSegment(filepath.Join(s.Dir(), "events", "th-1")); n < 3 {
		t.Fatalf("segments: %d", n)
	}
	if got, _ := s.Events(ctx, "th-1", 0, 0); len(got) != 10 {
		t.Fatalf("events across segments: %d", len(got))
	}
}
