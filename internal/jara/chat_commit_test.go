package jara

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// /commit stages what is not ignored, untracked files too, and refuses a
// clean tree; the changes it reads for the message include new files.
func TestChatGitCommit(t *testing.T) {
	repo := undoTestRepo(t)
	if _, err := chatGitCommit(repo, "nothing"); err == nil || !strings.Contains(err.Error(), "clean") {
		t.Fatalf("clean tree: %v", err)
	}
	if changes, err := chatGitChanges(repo); err != nil || !changes.Clean {
		t.Fatalf("clean changes: %+v %v", changes, err)
	}
	now := time.Now()
	writeTestFile(t, repo, "a.txt", "a2\n", now)
	writeTestFile(t, repo, "new.txt", "brand new\n", now)
	writeTestFile(t, repo, "notes.log", "ignored\n", now)
	changes, err := chatGitChanges(repo)
	if err != nil || changes.Clean || !strings.Contains(changes.Diff, "+brand new") || !strings.Contains(changes.Diff, "+a2") ||
		strings.Contains(changes.Diff, "ignored") || changes.Branch != "main" {
		t.Fatalf("changes %+v %v", changes, err)
	}
	result, err := chatGitCommit(repo, "feat: add new\n\nBecause.")
	if err != nil || result.Subject != "feat: add new" || result.Files != 2 || result.Branch != "main" || result.Commit == "" {
		t.Fatalf("commit %+v %v", result, err)
	}
	if status, _ := chatGitRun(context.Background(), repo, "", "status", "--porcelain"); status != "" {
		t.Fatalf("left uncommitted: %q", status)
	}
	if _, err := chatGitCommit(t.TempDir(), "x"); err == nil || !strings.Contains(err.Error(), "not a Git checkout") {
		t.Fatalf("outside a checkout: %v", err)
	}
}

// Without a message, /commit asks the agent on the side and commits what
// it wrote, out of its code fence.
func TestChatCommitCommandAsksForTheMessage(t *testing.T) {
	var out, sent bytes.Buffer
	u := newChatCommandTestUI(&out, &sent)
	u.persistentSession, u.connected = true, true
	if _, err := u.line("/commit"); err != nil || !strings.Contains(sent.String(), `"method":"jara/git/changes"`) {
		t.Fatalf("changes request: %v %s", err, sent.String())
	}
	sent.Reset()
	changes := `{"clean":false,"stat":" a.txt | 2 +-","diff":"-a1\n+a2\n"}`
	if err := u.response(appMessage{ID: json.RawMessage(`1`), Result: json.RawMessage(changes)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent.String(), `"method":"jara/btw"`) || !strings.Contains(sent.String(), `+a2`) || strings.Contains(sent.String(), "turn/start") {
		t.Fatalf("side request %s", sent.String())
	}
	sent.Reset()
	answer, _ := json.Marshal(map[string]string{"answer": "```\nfix: change a\n\nIt was wrong.\n```"})
	if err := u.response(appMessage{ID: json.RawMessage(`2`), Result: answer}); err != nil {
		t.Fatal(err)
	}
	var request struct {
		Method string `json:"method"`
		Params struct {
			Message string `json:"message"`
		} `json:"params"`
	}
	if json.Unmarshal(sent.Bytes(), &request) != nil || request.Method != chatCommitMethod || request.Params.Message != "fix: change a\n\nIt was wrong." {
		t.Fatalf("commit request %s", sent.String())
	}
	if err := u.response(appMessage{ID: json.RawMessage(`3`), Result: json.RawMessage(`{"commit":"abc1234","subject":"fix: change a","branch":"main","files":1}`)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Committed abc1234 on main: fix: change a (1 file)") {
		t.Fatalf("output %q", out.String())
	}
	out.Reset()
	u.busy = true
	if _, err := u.line("/commit now"); err != nil || !strings.Contains(out.String(), "A turn is running") {
		t.Fatalf("busy: %v %q", err, out.String())
	}
}
