package jara

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/protocol"
)

// TestChatUntrackedDiffMatchesGit compares the diff built for a new file
// with what `git diff --no-index` shows for it.
func TestChatUntrackedDiffMatchesGit(t *testing.T) {
	isolatedGit(t)
	dir := t.TempDir()
	contents := map[string]string{
		"empty": "", "one": "a", "one-line": "a\n", "two": "a\nb", "crlf": "a\r\nb\r\n",
		"blank-lines": "\n\n\n", "marker-like": "--- x\n\\ y\n@@ z\n", "unicode": "日本\n👍 é\n",
		"tabs": "\tx := 1\n", "binary": "PNG\x00\x01\x02", "late-nul": strings.Repeat("a", 9000) + "\x00",
		"long": strings.Repeat("line\n", 500),
	}
	for name, content := range contents {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(context.Background(), "git", append(chatGitDiffFlags, "--no-index", "--", os.DevNull, name)...)
		cmd.Dir = dir
		out, err := cmd.Output()
		var exit *exec.ExitError
		if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) {
			t.Fatalf("%s: git diff: %v", name, err)
		}
		want := ""
		if parsed := parseChatGitDiff(string(out)); len(parsed) == 1 {
			want = parsed[0].Diff
		}
		if got := chatUntrackedDiff([]byte(content)); got != want {
			t.Errorf("%s: diff = %q, git shows %q", name, got, want)
		}
	}
}

func TestGitDiffAnswersUnchanged(t *testing.T) {
	isolatedGit(t)
	repo := t.TempDir()
	runTestGit(t, repo, "init", "-q")
	writeTestFile(t, repo, "a.txt", "hi\n", time.Now())
	full, err := answerChatGitDiff(nil, repo)
	if err != nil || full.Signature == "" || full.Unchanged || len(full.Changes) != 1 {
		t.Fatalf("first answer = %+v %v", full, err)
	}
	since, _ := json.Marshal(chatGitDiffParams{Since: full.Signature})
	if again, err := answerChatGitDiff(since, repo); err != nil || !again.Unchanged || again.Signature != full.Signature || len(again.Changes) != 0 {
		t.Fatalf("unchanged answer = %+v %v", again, err)
	}
	writeTestFile(t, repo, "a.txt", "hello\n", time.Now())
	if changed, err := answerChatGitDiff(since, repo); err != nil || changed.Unchanged || changed.Signature == full.Signature || len(changed.Changes) != 1 {
		t.Fatalf("changed answer = %+v %v", changed, err)
	}
}

func TestChangesPaneAsksOnlyForNewChanges(t *testing.T) {
	var wire bytes.Buffer
	u := &chatUI{c: &appConnection{encoder: json.NewEncoder(&wire)}, out: &bytes.Buffer{}, pending: map[string]chatPending{}}
	reply := func(result chatGitDiffResult) {
		data, _ := json.Marshal(result)
		u.acceptGitDiffResponse(appMessage{Result: data})
	}
	lastParams := func() chatGitDiffParams {
		lines := strings.Split(strings.TrimSpace(wire.String()), "\n")
		var request struct{ Params chatGitDiffParams }
		_ = json.Unmarshal([]byte(lines[len(lines)-1]), &request)
		return request.Params
	}
	u.refreshGitDiff()
	if lastParams().Since != "" {
		t.Fatal("the first request asks for everything")
	}
	changes := []protocol.FileChange{{Path: "dirty.go", Diff: "+x\n"}}
	reply(chatGitDiffResult{Git: true, Changes: changes, Omitted: 2, Signature: "s1"})
	u.refreshGitDiff()
	if lastParams().Since != "s1" {
		t.Fatalf("a refresh names the changes shown: %s", wire.String())
	}
	reply(chatGitDiffResult{Git: true, Signature: "s1", Unchanged: true})
	if len(u.diff.git.changes) != 1 || u.diff.git.omitted != 2 || u.diff.git.requesting {
		t.Fatalf("an unchanged reply keeps the pane: %+v", u.diff.git)
	}
	// An unchanged reply about other changes asks again for everything.
	wire.Reset()
	u.refreshGitDiff()
	reply(chatGitDiffResult{Git: true, Signature: "other", Unchanged: true})
	if !strings.Contains(wire.String(), "jara/git/diff") || lastParams().Since != "" {
		t.Fatalf("expected a full request after a mismatched reply: %s", wire.String())
	}
	// A session from before signatures never gets asked with one.
	reply(chatGitDiffResult{Git: true, Changes: changes})
	wire.Reset()
	u.refreshGitDiff()
	if lastParams().Since != "" {
		t.Fatal("no signature to name")
	}
}
