package controlplane

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// advertisement is receive-pack's ref advertisement for the mirror.
func advertisement(t *testing.T, mirror string) []byte {
	t.Helper()
	out, err := exec.Command("git", "receive-pack", "--advertise-refs", mirror).Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// refsIn parses an advertisement, returning its refs and capabilities.
func refsIn(t *testing.T, data []byte) ([]string, string) {
	t.Helper()
	in := bufio.NewReader(bytes.NewReader(data))
	var refs []string
	caps := ""
	for {
		payload, flush, err := readPacket(in)
		if err != nil {
			t.Fatalf("%v in %q", err, data)
		}
		if flush {
			if in.Buffered() != 0 {
				t.Fatalf("bytes after the flush")
			}
			return refs, caps
		}
		line, c, found := strings.Cut(strings.TrimSuffix(string(payload), "\n"), "\x00")
		if found {
			if caps != "" {
				t.Fatalf("capabilities twice")
			}
			caps = c
		}
		refs = append(refs, strings.Fields(line)[1])
	}
}

// A push is shown the workspace's newest checkpoints, not all of them.
func TestAPushIsShownOnlyTheNewestCheckpoints(t *testing.T) {
	s, one, _, w := checkpointServer(t)
	ctx := context.Background()
	mirror, err := s.mirror(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := run(t, src, nil, args...); err != nil {
			t.Fatal(out)
		}
	}
	commit, _ := run(t, src, nil, "rev-parse", "HEAD")
	empty := advertisement(t, mirror)
	if refs, caps := refsIn(t, filtered(t, empty, nil)); len(refs) != 1 || refs[0] != "capabilities^{}" || !strings.Contains(caps, "report-status") {
		t.Fatalf("an empty mirror: %v %q", refs, caps)
	}
	base := wire.CheckpointRefs(w.ID) + "checkpoints/0-base"
	if out, err := run(t, src, []string{"JARA_REF_PREFIX=" + wire.CheckpointRefs(w.ID)}, "push", "-q", mirror, "HEAD:"+base); err != nil {
		t.Fatal(out)
	}
	if out, err := run(t, mirror, nil, "update-ref", "refs/other", commit); err != nil {
		t.Fatal(out)
	}
	var updates strings.Builder
	const total = 500
	for i := range total {
		ref := fmt.Sprintf("%scheckpoints/1-%d", wire.CheckpointRefs(w.ID), 1000+i)
		fmt.Fprintf(&updates, "create %s %s\n", ref, commit)
		if i >= total-advertisedCheckpoints-5 {
			if _, err = s.store.RecordCheckpoint(ctx, cpstore.Checkpoint{Workspace: w.ID, Epoch: 1, Machine: one.machine.ID,
				Kind: cpstore.CheckpointTurn, Ref: ref, Commit: commit}); err != nil {
				t.Fatal(err)
			}
		}
	}
	cmd := exec.Command("git", "-C", mirror, "update-ref", "--stdin")
	cmd.Stdin = strings.NewReader(updates.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	all := advertisement(t, mirror)
	got := filtered(t, all, s.advertisedRefs(ctx, w.ID))
	refs, caps := refsIn(t, got)
	_, wantCaps := refsIn(t, all)
	if len(refs) != advertisedCheckpoints+1 || caps != wantCaps || !strings.Contains(string(got), "refs/other") ||
		!strings.Contains(string(got), fmt.Sprintf("checkpoints/1-%d\n", 1000+total-1)) {
		t.Fatalf("%d refs shown (%v), capabilities %q", len(refs), refs, caps)
	}
	if len(got)*10 > len(all) {
		t.Fatalf("shown %d of %d bytes", len(got), len(all))
	}
	t.Logf("advertisement: %d bytes for %d refs, %d shown", len(all), total+1, len(got))
}

func filtered(t *testing.T, data []byte, keep map[string]bool) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := relayReceivePack(bytes.NewReader(append(data, "rest"...)), &out, keep); err != nil {
		t.Fatal(err)
	}
	rest, found := bytes.CutSuffix(out.Bytes(), []byte("rest"))
	if !found {
		t.Fatalf("what followed the advertisement was lost: %q", out.Bytes())
	}
	return rest
}

// pushThrough pushes HEAD of src to ref through receivePack, the way
// serveGit relays a machine's push: git's ext transport talks to the test
// over two FIFOs.
func pushThrough(t *testing.T, s *Server, workspace, mirror, src, ref string) string {
	t.Helper()
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
	for _, p := range []string{in, out} {
		if err := exec.Command("mkfifo", p).Run(); err != nil {
			t.Skip("no mkfifo")
		}
	}
	served := make(chan error, 1)
	go func() {
		r, err := os.Open(in)
		if err != nil {
			served <- err
			return
		}
		defer r.Close()
		w, err := os.OpenFile(out, os.O_WRONLY, 0)
		if err != nil {
			served <- err
			return
		}
		defer w.Close()
		cmd := exec.Command("git", "receive-pack", mirror)
		cmd.Env = append(os.Environ(), "JARA_REF_PREFIX="+wire.CheckpointRefs(workspace))
		cmd.Stdin = r
		served <- s.receivePack(context.Background(), cmd, w, workspace)
	}()
	url := "ext::sh -c cat% " + out + "% &% exec% cat% >" + in
	got, err := run(t, src, nil, "-c", "protocol.ext.allow=always", "push", "--porcelain", url, "HEAD:"+ref)
	if err != nil {
		t.Fatalf("push: %v %s (served: %v)", err, got, <-served)
	}
	if err = <-served; err != nil {
		t.Fatalf("receive-pack: %v", err)
	}
	return got
}

// Pushes through the filter land, and many small packs are rolled up.
func TestPushesThroughTheFilterLandAndPacksRollUp(t *testing.T) {
	s, one, _, w := checkpointServer(t)
	ctx := context.Background()
	mirror, err := s.mirror(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	if out, err := run(t, src, nil, "init", "-q"); err != nil {
		t.Fatal(out)
	}
	for i := range packLimit + 2 {
		_ = os.WriteFile(filepath.Join(src, "f"), []byte(fmt.Sprint(i)), 0600)
		for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", fmt.Sprint(i)}} {
			if out, err := run(t, src, nil, args...); err != nil {
				t.Fatalf("%v: %s", args, out)
			}
		}
		ref := fmt.Sprintf("%scheckpoints/1-%d", wire.CheckpointRefs(w.ID), i)
		if i < 3 {
			pushThrough(t, s, w.ID, mirror, src, ref)
			commit, _ := run(t, src, nil, "rev-parse", "HEAD")
			if have, _ := run(t, mirror, nil, "rev-parse", ref); have != commit {
				t.Fatalf("pushed %s, the mirror has %q", commit, have)
			}
			if _, err = s.store.RecordCheckpoint(ctx, cpstore.Checkpoint{Workspace: w.ID, Epoch: 1, Machine: one.machine.ID,
				Kind: cpstore.CheckpointTurn, Ref: ref, Commit: commit}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if out, err := run(t, src, []string{"JARA_REF_PREFIX=" + wire.CheckpointRefs(w.ID)}, "push", "-q", mirror, "HEAD:"+ref); err != nil {
			t.Fatal(out)
		}
	}
	s.consolidatePacks(ctx, w.ID, mirror)
	packs, _ := filepath.Glob(filepath.Join(mirror, "objects", "pack", "*.pack"))
	if len(packs) > 2 {
		t.Fatalf("%d packs after rolling up", len(packs))
	}
	if refs, _ := run(t, mirror, nil, "for-each-ref", "--format=%(refname)"); len(strings.Fields(refs)) != packLimit+2 {
		t.Fatalf("refs: %s", refs)
	}
	if out, _ := run(t, mirror, nil, "fsck", "--connectivity-only"); out != "" {
		t.Fatalf("fsck: %s", out)
	}
}
