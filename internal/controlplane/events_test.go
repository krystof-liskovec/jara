package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

func TestEventsAreFencedByEpoch(t *testing.T) {
	store, err := cpstore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	s := &Server{store: store, log: log.New(io.Discard, "", 0), links: map[string]*link{}, sessions: map[string]wire.SessionState{}}
	join := func(name string) *link {
		now := time.Now().Unix()
		_ = store.CreateInvite(ctx, cpstore.Invite{ID: "i-" + name, PublicKey: "k " + name, Role: cpstore.RoleWorker, Name: name,
			CreatedAt: now, ExpiresAt: now + 60}, "owner")
		m, err := store.Join(ctx, "i-"+name, cpstore.JoinRequest{PublicKey: "ssh-ed25519 " + name}, "SHA256:"+name)
		if err != nil {
			t.Fatal(err)
		}
		return &link{machine: m}
	}
	one, two := join("one"), join("two")
	w, _ := store.CreateWorkspace(ctx, cpstore.Workspace{Name: "demo", Kind: cpstore.KindGit}, "owner")
	send := func(l *link, epoch, first, last int64) error {
		var events []wire.Event
		for seq := first; seq <= last; seq++ {
			events = append(events, wire.Event{Seq: seq, Epoch: epoch, Kind: "note"})
		}
		params, _ := json.Marshal(wire.AppendParams{Workspace: w.ID, Epoch: epoch, Conversation: "th", FirstSeq: first, Events: events})
		_, err := s.appendEvents(ctx, l, params)
		return err
	}
	if err = send(one, 1, 1, 1); wire.ReasonOf(err) != wire.ReasonNotPermitted {
		t.Fatalf("before any lease: %v", err)
	}
	_, _ = store.Grant(ctx, w.ID, one.machine.ID, false, "cp")
	if err = send(one, 1, 1, 2); err != nil {
		t.Fatal(err)
	}
	if err = send(two, 1, 3, 3); wire.ReasonOf(err) != wire.ReasonStaleEpoch {
		t.Fatalf("another machine at the holder's epoch: %v", err)
	}
	if err = send(one, 2, 3, 3); wire.ReasonOf(err) != wire.ReasonStaleEpoch {
		t.Fatalf("an epoch never granted: %v", err)
	}
	// The workspace moves to two. One's late events of epoch 1 still land,
	// until two writes to the conversation.
	_, _ = store.Grant(ctx, w.ID, two.machine.ID, true, "cp")
	if err = send(one, 1, 3, 3); err != nil {
		t.Fatalf("late events of the old epoch: %v", err)
	}
	if err = send(two, 2, 4, 4); err != nil {
		t.Fatal(err)
	}
	if err = send(one, 1, 5, 5); wire.ReasonOf(err) != wire.ReasonStaleEpoch {
		t.Fatalf("old epoch after the new one wrote: %v", err)
	}
	var e *wire.Error
	if err = send(two, 2, 7, 7); wire.ReasonOf(err) != wire.ReasonGap || !asWireError(err, &e) || e.Data.Expected != 5 {
		t.Fatalf("gap: %v", err)
	}
}

func asWireError(err error, target **wire.Error) bool { return errors.As(err, target) }
