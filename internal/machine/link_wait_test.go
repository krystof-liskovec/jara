package machine

import (
	"context"
	"io"
	"log"
	"testing"
	"time"
)

// A daemon that started before its machine joined, as `jara join` leaves it
// when one already runs, brings the link up once the join lands, and waits
// for the next join after a revocation.
func TestRunWhenJoinedWaitsForJoin(t *testing.T) {
	oldPoll := joinPoll
	joinPoll = 10 * time.Millisecond
	t.Cleanup(func() { joinPoll = oldPoll })
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runs := make(chan struct{}, 4)
	run := func(ctx context.Context, dir string, _ *log.Logger) error {
		runs <- struct{}{}
		_ = forget(dir)
		return ErrRevoked
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runWhenJoined(ctx, dir, "client", log.New(io.Discard, "", 0), run)
	}()
	join := func(role string) {
		t.Helper()
		if err := save(dir, Config{MachineID: "m-1", Role: role, Addresses: []string{"cp:422"}}); err != nil {
			t.Fatal(err)
		}
	}
	expectRun := func(want bool) {
		t.Helper()
		select {
		case <-runs:
			if !want {
				t.Fatal("the link ran for a machine that did not join as a client")
			}
		case <-time.After(200 * time.Millisecond):
			if want {
				t.Fatal("the link did not start after the join")
			}
		}
	}
	expectRun(false)
	join("worker")
	expectRun(false)
	join("client")
	expectRun(true)
	join("client") // joined again after the revocation
	expectRun(true)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("did not stop with its context")
	}
}

// jara join --replace while the daemon is linked: the old link ends and one
// for the new join starts, and the old control plane's addresses and a late
// revocation from it leave the new join alone.
func TestRunWhenJoinedFollowsReplace(t *testing.T) {
	oldPoll := joinPoll
	joinPoll = 10 * time.Millisecond
	t.Cleanup(func() { joinPoll = oldPoll })
	dir := t.TempDir()
	first := Config{MachineID: "m-old", Name: "pc", Role: "client", Addresses: []string{"old:422"}}
	if err := save(dir, first); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan string, 4)
	run := func(ctx context.Context, dir string, _ *log.Logger) error {
		c, err := Load(dir)
		if err != nil {
			return err
		}
		started <- c.MachineID
		<-ctx.Done()
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runWhenJoined(ctx, dir, "client", log.New(io.Discard, "", 0), run)
	}()
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-started:
			if got != want {
				t.Fatalf("the link started as %s, want %s", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("no link started as %s", want)
		}
	}
	expect("m-old")
	second := Config{MachineID: "m-new", Name: "pc", Role: "client", Addresses: []string{"new:422"}}
	if err := save(dir, second); err != nil {
		t.Fatal(err)
	}
	expect("m-new")

	// What a link still running for m-old would do.
	adoptAddresses(dir, "m-old", []string{"old-2:422"}, "old:422", log.New(io.Discard, "", 0))
	if got := currentAddresses(dir, "m-old", first.Addresses); got[0] != "old:422" {
		t.Fatalf("the old link reconnects to %v", got)
	}
	if joinedAs(dir, "m-old") {
		t.Fatal("a revocation from the old control plane would forget the new join")
	}
	if c, err := Load(dir); err != nil || c.MachineID != "m-new" || c.Addresses[0] != "new:422" {
		t.Fatalf("the new join changed: %+v, %v", c, err)
	}
	cancel()
	<-done
}
