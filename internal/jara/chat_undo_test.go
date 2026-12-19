package jara

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
)

// undoTestRepo is a checkout with a commit: a.txt, b.txt, sub/c.txt, and
// an ignored notes.log.
func undoTestRepo(t *testing.T) string {
	t.Helper()
	isolatedGit(t)
	repo := t.TempDir()
	runTestGit(t, repo, "init", "-q", "-b", "main")
	old := time.Now().Add(-time.Hour)
	writeTestFile(t, repo, ".gitignore", "*.log\n", old)
	writeTestFile(t, repo, "a.txt", "a1\n", old)
	writeTestFile(t, repo, "b.txt", "b1\n", old)
	writeTestFile(t, repo, "sub/c.txt", "c1\n", old)
	writeTestFile(t, repo, "notes.log", "mine\n", old)
	runTestGit(t, repo, "add", "-A")
	runTestGit(t, repo, "commit", "-qm", "base")
	return repo
}

func readUndoTestFile(t *testing.T, repo, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, name))
	if errors.Is(err, os.ErrNotExist) {
		return "<missing>"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func newTestChatUndo(t *testing.T, repo string) *chatUndo {
	t.Helper()
	return &chatUndo{path: filepath.Join(t.TempDir(), "s.undo.json"), cwd: repo}
}

// /undo puts back changed and deleted files and removes added ones, never
// touching ignored files or .git; /redo returns to where /undo started.
func TestChatUndoRestoresTheFilesBeforeATurn(t *testing.T) {
	repo := undoTestRepo(t)
	undo := newTestChatUndo(t, repo)
	later := time.Now().Add(-30 * time.Minute)
	writeTestFile(t, repo, "a.txt", "a2 before the turn\n", later) // uncommitted work the turn starts from
	undo.beforeTurn("thread-1")
	undo.turnStarted("thread-1", "turn-1")

	// The turn edits, deletes and adds files, and the user's ignored file changes.
	now := time.Now()
	writeTestFile(t, repo, "a.txt", "a3 by the agent\n", now)
	if err := os.Remove(filepath.Join(repo, "b.txt")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, repo, "new/deep/d.txt", "added\n", now)
	writeTestFile(t, repo, "e.txt", "added\n", now)
	writeTestFile(t, repo, "notes.log", "changed by me\n", now)

	result, err := undo.restore(chatUndoRequest{ThreadID: "thread-1", TurnID: "turn-1"})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(result.Restored)
	sort.Strings(result.Removed)
	if strings.Join(result.Restored, ",") != "a.txt,b.txt" || strings.Join(result.Removed, ",") != "e.txt,new/deep/d.txt" {
		t.Fatalf("result %+v", result)
	}
	for name, want := range map[string]string{
		"a.txt": "a2 before the turn\n", "b.txt": "b1\n", "sub/c.txt": "c1\n",
		"e.txt": "<missing>", "new/deep/d.txt": "<missing>", "notes.log": "changed by me\n",
	} {
		if got := readUndoTestFile(t, repo, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the emptied folder stayed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "HEAD")); err != nil {
		t.Fatalf(".git was touched: %v", err)
	}

	result, err = undo.restore(chatUndoRequest{Redo: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Restored)+len(result.Removed) != 4 {
		t.Fatalf("redo %+v", result)
	}
	for name, want := range map[string]string{"a.txt": "a3 by the agent\n", "b.txt": "<missing>", "e.txt": "added\n", "new/deep/d.txt": "added\n"} {
		if got := readUndoTestFile(t, repo, name); got != want {
			t.Errorf("after /redo %s = %q, want %q", name, got, want)
		}
	}
	if _, err := undo.restore(chatUndoRequest{Redo: true}); err == nil || !strings.Contains(err.Error(), "nothing to redo") {
		t.Fatalf("second redo: %v", err)
	}
}

// /redo does not overwrite files changed since /undo unless forced, and a
// new turn drops the redo point.
func TestChatRedoKeepsLaterChanges(t *testing.T) {
	repo := undoTestRepo(t)
	undo := newTestChatUndo(t, repo)
	undo.beforeTurn("thread-1")
	writeTestFile(t, repo, "a.txt", "agent\n", time.Now())
	if _, err := undo.restore(chatUndoRequest{ThreadID: "thread-1"}); err != nil {
		t.Fatal(err) // the thread's latest point: no turn ID needed
	}
	writeTestFile(t, repo, "a.txt", "mine since\n", time.Now().Add(time.Second))
	if _, err := undo.restore(chatUndoRequest{Redo: true}); err == nil || !strings.Contains(err.Error(), "/redo force") {
		t.Fatalf("redo over later changes: %v", err)
	}
	if _, err := undo.restore(chatUndoRequest{Redo: true, Force: true}); err != nil || readUndoTestFile(t, repo, "a.txt") != "agent\n" {
		t.Fatalf("forced redo: %v %q", err, readUndoTestFile(t, repo, "a.txt"))
	}
	if _, err := undo.restore(chatUndoRequest{ThreadID: "thread-1"}); err != nil {
		t.Fatal(err)
	}
	undo.beforeTurn("thread-1")
	if _, err := undo.restore(chatUndoRequest{Redo: true}); err == nil {
		t.Fatal("a new turn should drop the redo point")
	}
	if _, err := undo.restore(chatUndoRequest{TurnID: "unknown"}); err == nil || !strings.Contains(err.Error(), "no checkpoint") {
		t.Fatalf("unknown turn: %v", err)
	}
}

// A turn the session starts itself (a queued prompt) is recorded when it
// starts; a turn a window started is linked to the point taken before.
func TestChatUndoRecordsTurnsTheSessionStarts(t *testing.T) {
	repo := undoTestRepo(t)
	undo := newTestChatUndo(t, repo)
	undo.turnStarted("thread-1", "queued-turn")
	undo.beforeTurn("thread-1")
	undo.turnStarted("thread-1", "window-turn")
	record := undo.load()
	if len(record.Turns) != 2 || record.Turns[0].Turn != "queued-turn" || record.Turns[1].Turn != "window-turn" {
		t.Fatalf("turns %+v", record.Turns)
	}
	if out, err := checkpoint.Git(repo, "rev-parse", "--verify", record.Turns[1].Ref); err != nil || out != record.Turns[1].Commit {
		t.Fatalf("the point is not kept under a ref: %v", err)
	}
}

// The session refuses /undo while a turn runs, and outside a Git checkout.
func TestChatUndoRefusals(t *testing.T) {
	isolatedGit(t)
	env := chatWorkflowEnv{paths: chatDaemonPaths{state: filepath.Join(t.TempDir(), "s.json")}, cwd: t.TempDir(), busy: true}
	if _, err := env.handle(chatUndoMethod, json.RawMessage(`{}`)); !errors.Is(err, errChatTurnRunning) {
		t.Fatalf("busy: %v", err)
	}
	env.busy = false
	if _, err := env.handle(chatUndoMethod, json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "not a Git checkout") {
		t.Fatalf("not a checkout: %v", err)
	}
}

// The window refuses while a turn runs, asks for the chosen prompt's turn,
// says what changed, and with --conversation rewinds as well.
func TestChatUndoCommand(t *testing.T) {
	var out, sent bytes.Buffer
	u := newChatCommandTestUI(&out, &sent)
	u.persistentSession, u.connected = true, true
	u.promptLog = []chatPromptEntry{{turnID: "t1", text: "one"}, {turnID: "t2", text: "two"}}
	u.busy = true
	if _, err := u.line("/undo"); err != nil || sent.Len() != 0 || !strings.Contains(out.String(), "A turn is running") {
		t.Fatalf("busy: %v %q %q", err, sent.String(), out.String())
	}
	u.busy = false
	if _, err := u.line("/undo 1 --conversation"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent.String(), `"method":"jara/undo"`) || !strings.Contains(sent.String(), `"turnId":"t1"`) {
		t.Fatalf("request %s", sent.String())
	}
	sent.Reset()
	if err := u.response(appMessage{ID: json.RawMessage(`1`), Result: json.RawMessage(`{"restored":["a.txt","b.txt"],"removed":["c.txt"]}`)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Restored 3 files to before turn 1 · /redo puts them back.") || !strings.Contains(out.String(), "c.txt (removed)") {
		t.Fatalf("summary %q", out.String())
	}
	if !strings.Contains(sent.String(), `"method":"jara/rewind"`) || !strings.Contains(sent.String(), `"turnId":"t1"`) {
		t.Fatalf("no rewind: %s", sent.String())
	}
	out.Reset()
	if _, err := u.line("/undo 9"); err != nil || !strings.Contains(out.String(), "from 1 to 2") {
		t.Fatalf("out of range: %v %q", err, out.String())
	}
}

// The session records the files when a window's prompt starts a turn and
// links the point to the conversation's turn, not to a subagent's.
func TestTheSessionRecordsUndoPointsAsTurnsStart(t *testing.T) {
	repo := undoTestRepo(t)
	paths := chatDaemonPaths{state: filepath.Join(t.TempDir(), "w.json")}
	state := chatDaemonState{CWD: repo, Conversation: "conversation"}
	var mu sync.Mutex
	noteChatTurnStart(paths, &state, &mu, "")
	observeChatUndoTurn(paths, appMessage{Method: "turn/started", Params: json.RawMessage(`{"threadId":"subagent","turn":{"id":"sub-turn"}}`)}, &state, &mu)
	observeChatUndoTurn(paths, appMessage{Method: "turn/started", Params: json.RawMessage(`{"threadId":"conversation","turn":{"id":"turn-1"}}`)}, &state, &mu)
	record := chatUndoFor(paths, repo, "").load()
	if len(record.Turns) != 1 || record.Turns[0].Thread != "conversation" || record.Turns[0].Turn != "turn-1" {
		t.Fatalf("turns %+v", record.Turns)
	}
}
