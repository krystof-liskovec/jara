package jara

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
)

func TestRunnerReclaimRecordsOnlyAttachedWorkspacesAndExpires(t *testing.T) {
	runnerTestHomes(t)
	q := Request{ID: "local-abc123", RemoteName: "hub", Workspace: "ws1", Root: "/src/project", Runner: "laptop",
		Conversation: "thread-1", Prompt: "do it", Continue: "note", Epoch: 4}
	if err := saveRunnerReclaim(Request{ID: "local-only"}); err != nil {
		t.Fatal(err)
	}
	if err := saveRunnerReclaim(q); err != nil {
		t.Fatal(err)
	}
	if ids := pendingRunnerReclaims(); len(ids) != 1 || ids[0] != q.ID {
		t.Fatalf("pending reclaims = %v, want only the attached workspace", ids)
	}
	entry, ok := loadRunnerReclaim(q.ID)
	if !ok || entry.Executable == "" || len(entry.Env) == 0 {
		t.Fatalf("reclaim entry = %+v %v", entry, ok)
	}
	// It claims afresh: no conversation, prompt, note or stale epoch.
	saved := entry.Request
	if saved.Conversation != "" || saved.Prompt != "" || saved.Continue != "" || saved.Epoch != 0 || saved.Root != q.Root {
		t.Fatalf("saved request = %+v", saved)
	}
	dropRunnerReclaim(q.ID)
	if _, ok = loadRunnerReclaim(q.ID); ok || len(pendingRunnerReclaims()) != 0 {
		t.Fatal("dropped reclaim is still pending")
	}
	entry.At = time.Now().Add(-daemonResumeMaxAge - time.Hour).Unix()
	if err := fsutil.WriteJSON(runnerReclaimPath(q.ID), entry); err != nil {
		t.Fatal(err)
	}
	if _, ok = loadRunnerReclaim(q.ID); ok {
		t.Fatal("a week-old reclaim was still taken")
	}
	if _, err := os.Stat(runnerReclaimPath(q.ID)); !os.IsNotExist(err) {
		t.Fatal("an expired reclaim was not removed")
	}
}

func TestReclaimHelperDropsDetachedFolders(t *testing.T) {
	base := runnerTestHomes(t)
	config := base + "/config.json"
	t.Setenv("JARA_CONFIG", config)
	data, _ := json.Marshal(Config{Remotes: map[string]Remote{"hub": {Host: "fakehost"}}})
	if err := os.WriteFile(config, data, 0600); err != nil {
		t.Fatal(err)
	}
	q := Request{ID: "local-abc123", RemoteName: "hub", Workspace: "ws1", Root: base, Runner: "laptop"}
	if err := saveRunnerReclaim(q); err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	reader, writer, _ := os.Pipe()
	os.Stdout = writer
	err := runRunnerReclaim(q)
	os.Stdout = stdout
	writer.Close()
	out := make([]byte, 256)
	n, _ := reader.Read(out)
	if err != nil || !strings.Contains(string(out[:n]), reclaimDropped) {
		t.Fatalf("reclaim of a folder no longer attached = %q %v", out[:n], err)
	}
	if len(pendingRunnerReclaims()) != 0 {
		t.Fatal("the reclaim of a detached folder was kept")
	}
}

func TestReconnectingWindowWaitsForTheDeviceTheHostHandsBackTo(t *testing.T) {
	runnerTestHomes(t)
	makeRunnerWorkspace(t, "ws1")
	paths, err := runnerPathSet("ws1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = updateRunnerLease(paths, "ws1", func(lease *runnerLease) error {
		lease.Wants = map[string]int64{"laptop": time.Now().Unix(), "desktop": time.Now().Unix()}
		lease.Prefers = []string{"desktop"}
		lease.HandBackAt = time.Now().Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	q := Request{ID: "ws1", Reconnect: true}
	if conn, err := hubRunnerRoute(&q); conn != nil || err == nil || !strings.Contains(err.Error(), "moving to desktop") {
		t.Fatalf("reconnecting window during a hand-back = %v %v", conn, err)
	}
	// A window opened on purpose, or one reconnecting after the grace,
	// starts the host's session as before.
	q = Request{ID: "ws1"}
	if conn, err := hubRunnerRoute(&q); conn != nil || err != nil {
		t.Fatalf("explicit open during a hand-back = %v %v", conn, err)
	}
	if _, err = updateRunnerLease(paths, "ws1", func(lease *runnerLease) error {
		lease.HandBackAt = time.Now().Add(-runnerHandBackGrace - time.Second).Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	q = Request{ID: "ws1", Reconnect: true}
	if conn, err := hubRunnerRoute(&q); conn != nil || err != nil {
		t.Fatalf("reconnecting window after the grace = %v %v", conn, err)
	}
}
