package controlplane

import (
	"context"
	"io"
	"log"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
)

// joinedMachine opens a store in a temporary directory with one linked
// machine.
func joinedMachine(t *testing.T) (*cpstore.Store, cpstore.Machine) {
	t.Helper()
	st, err := cpstore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	now := time.Now().Unix()
	if err = st.CreateInvite(ctx, cpstore.Invite{ID: "i", PublicKey: "k", Role: cpstore.RoleWorker, CreatedAt: now, ExpiresAt: now + 60}, "owner"); err != nil {
		t.Fatal(err)
	}
	m, err := st.Join(ctx, "i", cpstore.JoinRequest{Name: "w", PublicKey: "ssh-ed25519 AAA1", OS: "linux", Arch: "amd64"}, "SHA256:a")
	if err != nil {
		t.Fatal(err)
	}
	if err = st.LinkUp(ctx, m.ID, cpstore.LinkInfo{LinkVersion: 1}); err != nil {
		t.Fatal(err)
	}
	return st, m
}

func TestHeartbeatsWriteLastSeenAtMostEveryMinute(t *testing.T) {
	st, m := joinedMachine(t)
	s := &Server{store: st, log: log.New(io.Discard, "", 0)}
	ctx := context.Background()
	start := time.Now().Add(-time.Hour)
	l := &link{machine: m}
	l.seenWritten.Store(start.UnixNano())
	stored := func() int64 {
		got, err := st.Machine(ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.LastSeen
	}
	linkedAt := stored()

	l.lastBeat.Store(start.Add(30 * time.Second).UnixNano())
	s.recordSeen(ctx, l, false)
	if got := stored(); got != linkedAt {
		t.Fatalf("a heartbeat 30 s after the last write wrote last_seen %d", got)
	}
	beat := start.Add(61 * time.Second)
	l.lastBeat.Store(beat.UnixNano())
	s.recordSeen(ctx, l, false)
	if got := stored(); got != beat.Unix() {
		t.Fatalf("last_seen %d after a minute, want %d", got, beat.Unix())
	}
	last := beat.Add(5 * time.Second)
	l.lastBeat.Store(last.UnixNano())
	s.recordSeen(ctx, l, true) // the link went down
	if got := stored(); got != last.Unix() {
		t.Fatalf("last_seen %d at link down, want %d", got, last.Unix())
	}
}
