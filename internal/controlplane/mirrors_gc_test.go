package controlplane

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/wire"
)

// Checkpoints pushed one by one leave loose objects; collecting the mirror
// packs them, keeps every ref, and is not due again until it changes.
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
	if strings.HasPrefix(loose(), "0 objects") {
		t.Fatalf("no loose objects before: %s", loose())
	}
	note, err := s.collectMirror(ctx, w.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(loose(), "0 objects") {
		t.Fatalf("loose objects after collecting (%s): %s", note, loose())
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
