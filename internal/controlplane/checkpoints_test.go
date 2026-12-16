package controlplane

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// checkpointServer is a control plane with two joined workers and a
// workspace leased to the first.
func checkpointServer(t *testing.T) (*Server, *link, *link, cpstore.Workspace) {
	t.Helper()
	home := t.TempDir()
	store, err := cpstore.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	s := &Server{home: home, store: store, log: log.New(io.Discard, "", 0), links: map[string]*link{}, sessions: map[string]wire.SessionState{}}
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
	if _, err = store.Grant(ctx, w.ID, one.machine.ID, false, "cp"); err != nil {
		t.Fatal(err)
	}
	return s, one, two, w
}

func run(t *testing.T, dir string, env []string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func TestCheckpointsStayInTheirWorkspace(t *testing.T) {
	s, one, two, w := checkpointServer(t)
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
	env := []string{"JARA_REF_PREFIX=" + wire.CheckpointRefs(w.ID)} // as serveGit sets it
	if out, err := run(t, src, env, "push", "-q", mirror, "HEAD:refs/heads/main"); err == nil || !strings.Contains(out, "outside") {
		t.Fatalf("a push outside the namespace: %v %s", err, out)
	}
	ref := wire.CheckpointRefs(w.ID) + "checkpoints/1-1"
	if out, err := run(t, src, env, "push", "-q", mirror, "HEAD:"+ref); err != nil {
		t.Fatalf("a checkpoint push: %v %s", err, out)
	}

	commitParams := func(epoch int64, ref, commit string) json.RawMessage {
		p, _ := json.Marshal(wire.CheckpointParams{Workspace: w.ID, Epoch: epoch, Checkpoint: wire.Checkpoint{
			Kind: cpstore.CheckpointTurn, Ref: ref, Commit: commit, Tree: "t", Head: commit}})
		return p
	}
	if _, err = s.commitCheckpoint(ctx, one, commitParams(1, "refs/heads/main", commit)); wire.ReasonOf(err) != wire.ReasonNotPermitted {
		t.Fatalf("a ref outside the namespace: %v", err)
	}
	if _, err = s.commitCheckpoint(ctx, one, commitParams(1, ref, strings.Repeat("0", 40))); wire.ReasonOf(err) != wire.ReasonNotPermitted {
		t.Fatalf("a commit the ref does not name: %v", err)
	}
	if _, err = s.commitCheckpoint(ctx, two, commitParams(1, ref, commit)); wire.ReasonOf(err) != wire.ReasonStaleEpoch {
		t.Fatalf("a machine without the lease: %v", err)
	}
	result, err := s.commitCheckpoint(ctx, one, commitParams(1, ref, commit))
	if err != nil || result.(wire.CheckpointResult).Seq != 1 {
		t.Fatalf("commit: %v %v", result, err)
	}
	if from, err := s.latestCheckpoint(ctx, w.ID); err != nil || from == nil || from.Commit != commit {
		t.Fatalf("latest: %+v %v", from, err)
	}
}

func TestGitStreamsNeedTheLease(t *testing.T) {
	s, one, two, w := checkpointServer(t)
	open := func(l *link, epoch int64) string {
		mine, theirs := net.Pipe()
		defer mine.Close()
		header, _ := json.Marshal(wire.GitHeader{Type: wire.StreamGitUpload, Workspace: w.ID, Epoch: epoch})
		go s.serveGit(context.Background(), l, &wire.Incoming{Conn: theirs, Type: wire.StreamGitUpload, Header: header})
		line, _ := wire.ReadLine(mine)
		return string(line)
	}
	if got := open(two, 1); !strings.Contains(got, "does not hold") {
		t.Fatalf("another machine: %s", got)
	}
	if got := open(one, 2); !strings.Contains(got, wire.ReasonStaleEpoch) {
		t.Fatalf("a wrong epoch: %s", got)
	}
	if got := open(one, 1); !strings.Contains(got, `"ok":true`) {
		t.Fatalf("the holder: %s", got)
	}
}
