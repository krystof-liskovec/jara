package machine

import (
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/journal"
	"krystof.liskovec/jara/internal/wire"
)

// evictingHost is a fakeHost that keeps checkouts in dir.
type evictingHost struct {
	fakeHost
	dir     string
	evicted []string
}

func (h *evictingHost) Evict(workspace string) (string, error) {
	h.evicted = append(h.evicted, workspace)
	trash := filepath.Join(h.dir, ".evicted-"+workspace)
	return trash, os.Rename(filepath.Join(h.dir, workspace), trash)
}

func evictionSetup(t *testing.T, worker bool) (*sessions, *evictingHost) {
	t.Helper()
	t.Setenv("JARA_DATA", t.TempDir())
	dir := t.TempDir()
	host := &evictingHost{fakeHost: fakeHost{running: map[string]bool{}}, dir: t.TempDir()}
	s := newSessions(dir, host, log.New(io.Discard, "", 0))
	s.worker, s.client = worker, !worker
	s.cp = newCheckpointer(dir, &atomic.Pointer[wire.Session]{}, log.New(io.Discard, "", 0))
	for _, w := range []string{"old", "recent", "unsent", "held"} {
		if err := os.MkdirAll(filepath.Join(host.dir, w), 0700); err != nil {
			t.Fatal(err)
		}
		if err := journal.Begin(journal.Root(), w, 1, nil); err != nil {
			t.Fatal(err)
		}
		_ = journal.Open(journal.Root(), w).Append("th", "note", nil)
		if w != "unsent" {
			_ = journal.Ack(journal.Root(), w, "th", 1)
		}
		if err := writeWork(w, wire.WorkFiles{Schedules: json.RawMessage(`[]`)}); err != nil {
			t.Fatal(err)
		}
		s.cp.adopt(w, 1, checkpoint.Repo{Root: filepath.Join(host.dir, w)})
		if err := s.admit(w, 1, ""); err != nil {
			t.Fatal(err)
		}
		if w != "held" {
			s.drop(w)
		}
	}
	long := time.Now().Add(-evictAfter - time.Hour).Unix()
	s.mu.Lock()
	s.ended["old"], s.ended["unsent"] = long, long
	s.mu.Unlock()
	return s, host
}

func TestAWorkerDeletesTheCopiesOfAWorkspaceUnusedForAWeek(t *testing.T) {
	s, host := evictionSetup(t, true)
	s.sweep(time.Now())
	if strings.Join(host.evicted, ",") != "old" {
		t.Fatalf("evicted %v, want only old", host.evicted)
	}
	if _, err := os.Stat(filepath.Join(host.dir, ".evicted-old")); !os.IsNotExist(err) {
		t.Fatalf("the evicted checkout is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(journal.Root(), "old")); !os.IsNotExist(err) {
		t.Fatalf("the evicted journal is still there: %v", err)
	}
	if schedules, _ := WorkPaths("old"); fileExists(schedules) {
		t.Fatal("the evicted waiting work is still there")
	}
	s.cp.mu.Lock()
	_, kept := s.cp.spaces["old"]
	_, recentKept := s.cp.spaces["recent"]
	s.cp.mu.Unlock()
	if kept || !recentKept {
		t.Fatalf("spaces: old kept %v, recent kept %v", kept, recentKept)
	}
	saved := newSessions(s.dir, s.host, s.logger)
	if at, ok := saved.ended["old"]; !ok || at != 0 || saved.epochs["old"] != 1 {
		t.Fatalf("after eviction: ended %v, epoch %d (the fence stays)", saved.ended, saved.epochs["old"])
	}
	for _, w := range []string{"recent", "unsent", "held"} {
		if _, err := os.Stat(filepath.Join(host.dir, w)); err != nil {
			t.Fatalf("%s was deleted: %v", w, err)
		}
	}
}

func TestAClientNeverDeletesItsWorkspaces(t *testing.T) {
	s, host := evictionSetup(t, false)
	s.sweep(time.Now())
	if len(host.evicted) != 0 {
		t.Fatalf("a client evicted %v", host.evicted)
	}
}

// TestAnEvictedWorkspaceIsRestoredWhenItRunsAgain: the worker deletes the
// copy of a workspace unused for a week, and the control plane restores
// its files and conversation when it runs there again.
func TestAnEvictedWorkspaceIsRestoredWhenItRunsAgain(t *testing.T) {
	cpHome, _ := setup(t)
	one := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "first"})
	if a.Reply != "codex: first (turn 1)" {
		t.Fatalf("first reply = %q", a.Reply)
	}
	id := a.Workspaces[0].ID
	root := filepath.Join(one.data, "workspaces", id)
	if err := os.WriteFile(filepath.Join(root, "wip.txt"), []byte("not committed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
	journalDir := filepath.Join(one.data, "journal", id)
	waitFor(t, "the journal is acknowledged", func() bool { return settledIn(one.data, id) })

	// A week passes: the worker starts again and sweeps.
	one.kill()
	var leases leaseFile
	if err := json.Unmarshal([]byte(readText(t, leasesPath(one.dir))), &leases); err != nil || leases.Ended[id] == 0 {
		t.Fatalf("the lease's end is not recorded: %+v %v", leases, err)
	}
	leases.Ended[id] -= int64((evictAfter + time.Hour) / time.Second)
	data, _ := json.Marshal(leases)
	if err := os.WriteFile(leasesPath(one.dir), data, 0600); err != nil {
		t.Fatal(err)
	}
	one.run()
	waitFor(t, "the copy is deleted", func() bool {
		_, err := os.Stat(root)
		_, journalErr := os.Stat(journalDir)
		return os.IsNotExist(err) && os.IsNotExist(journalErr)
	})

	a = admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "second"})
	if a.Reply != "codex: second (turn 2)" {
		t.Fatalf("after eviction the conversation did not continue natively: %q\n%s", a.Reply, readText(t, filepath.Join(one.home, "fake.log")))
	}
	if got := readText(t, filepath.Join(root, "wip.txt")); got != "not committed\n" {
		t.Fatalf("wip.txt after eviction = %q", got)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
}

// settledIn says whether a machine's journal of workspace, under its data
// folder, is all acknowledged.
func settledIn(data, workspace string) bool {
	return journal.Settled(filepath.Join(data, "journal"), workspace) && fileExists(filepath.Join(data, "journal", workspace))
}
