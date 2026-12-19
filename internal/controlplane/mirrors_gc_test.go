package controlplane

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// Checkpoints pushed one by one leave a pack each (receive.unpackLimit 1),
// not loose objects; collecting the mirror packs them into one, keeps every
// ref, and is not due again until it changes.
func TestCollectingAMirrorPacksItsCheckpoints(t *testing.T) {
	s, _, _, w := checkpointServer(t)
	ctx := context.Background()
	mirror, err := s.mirror(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	if out, err := run(t, src, nil, "init", "-q"); err != nil {
		t.Fatal(out)
	}
	env := []string{"JARA_REF_PREFIX=" + wire.CheckpointRefs(w.ID)}
	text := strings.Repeat("a line of the file that changes a little each time\n", 200)
	for i := range 20 {
		_ = os.WriteFile(filepath.Join(src, "file.txt"), []byte(fmt.Sprintf("%s%d\n", text, i)), 0600)
		for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", fmt.Sprint(i)},
			{"push", "-q", mirror, fmt.Sprintf("HEAD:%scheckpoints/1-%d", wire.CheckpointRefs(w.ID), i)}} {
			if out, err := run(t, src, env, args...); err != nil {
				t.Fatalf("%v: %s", args, out)
			}
		}
	}
	loose := func() string {
		out, _ := run(t, mirror, nil, "count-objects")
		return out
	}
	packs := func() int {
		list, _ := filepath.Glob(filepath.Join(mirror, "objects", "pack", "*.pack"))
		return len(list)
	}
	if !strings.HasPrefix(loose(), "0 objects") || packs() != 20 {
		t.Fatalf("before: %s, %d packs", loose(), packs())
	}
	note, err := s.collectMirror(ctx, w.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(loose(), "0 objects") || packs() != 1 {
		t.Fatalf("after collecting (%s): %s, %d packs", note, loose(), packs())
	}
	if refs, _ := run(t, mirror, nil, "for-each-ref", "--format=%(refname)"); len(strings.Fields(refs)) != 20 {
		t.Fatalf("refs after collecting: %s", refs)
	}
	if note, err = s.collectMirror(ctx, w.ID, false); note != "" || err != nil {
		t.Fatalf("collected again though nothing changed: %q %v", note, err)
	}
	a := &AdminAnswer{}
	if err = s.collectAdmin(ctx, AdminRequest{Command: "gc", Key: "demo"}, a); err != nil || !strings.HasPrefix(a.Value, "demo: ") {
		t.Fatalf("jara cp gc demo: %q %v", a.Value, err)
	}
}

// Deleting a workspace removes its mirror and what the store kept of it;
// a mirror left by a workspace deleted before is removed by jara cp gc.
func TestADeletedWorkspaceLosesItsMirror(t *testing.T) {
	s, one, _, w := checkpointServer(t)
	ctx := context.Background()
	mirror, err := s.mirror(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.RecordCheckpoint(ctx, cpstore.Checkpoint{Workspace: w.ID, Epoch: 1, Machine: one.machine.ID,
		Kind: cpstore.CheckpointTurn, Ref: "r", Commit: "c"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.AppendEvents(ctx, w.ID, "th", []cpstore.Event{{Seq: 1, At: 1, Epoch: 1, Kind: "user.message", Data: []byte(`{}`)}}); err != nil {
		t.Fatal(err)
	}
	if err = s.store.SetLeaseState(ctx, w.ID, one.machine.ID, 1, cpstore.LeaseReleased, "test"); err != nil {
		t.Fatal(err)
	}
	if err = s.workspaceAdmin(ctx, AdminRequest{Command: "workspace-delete", Target: "demo"}, &AdminAnswer{}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(mirror); !os.IsNotExist(err) {
		t.Fatalf("the mirror is still there: %v", err)
	}
	if list, _ := s.store.Checkpoints(ctx, w.ID, 10); len(list) != 0 {
		t.Fatalf("checkpoints left: %v", list)
	}
	if got, _ := s.store.Events(ctx, "th", 0, 0); len(got) != 0 {
		t.Fatalf("events left: %d", len(got))
	}

	// As if deleted before mirrors went with their workspace.
	if _, err = s.mirror(w.ID); err != nil {
		t.Fatal(err)
	}
	a := &AdminAnswer{}
	if err = s.collectAdmin(ctx, AdminRequest{Command: "gc"}, a); err != nil || !strings.Contains(a.Value, "(deleted): removed its mirror") {
		t.Fatalf("jara cp gc: %q %v", a.Value, err)
	}
	if _, err = os.Stat(mirror); !os.IsNotExist(err) {
		t.Fatalf("the old mirror is still there: %v", err)
	}
}

// Without a terminal to ask on, deleting needs --yes.
func TestDeletingAWorkspaceWithoutATerminalNeedsYes(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	err = deleteWorkspaceCommand(t.TempDir(), []string{"demo"}, r)
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("deleted without asking: %v", err)
	}
	if err = deleteWorkspaceCommand(t.TempDir(), []string{"demo", "--force"}, r); err == nil || !strings.Contains(err.Error(), "Usage") {
		t.Fatalf("an unknown flag: %v", err)
	}
}
