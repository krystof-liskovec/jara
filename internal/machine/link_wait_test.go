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
