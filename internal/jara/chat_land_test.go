package jara

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// landTestClones are two clones of one bare origin, whose tests pass.
func landTestClones(t *testing.T) (mine, theirs chatWorkflowEnv, origin string) {
	t.Helper()
	seed := undoTestRepo(t)
	dir := t.TempDir()
	origin = filepath.Join(dir, "origin.git")
	runTestGit(t, dir, "clone", "-q", "--bare", seed, origin)
	env := func(name string) chatWorkflowEnv {
		runTestGit(t, dir, "clone", "-q", origin, name)
		env := chatWorkflowEnv{cwd: filepath.Join(dir, name), paths: chatDaemonPaths{state: filepath.Join(dir, name+".json")}}
		if err := setChatTestCommand(env.testFile(), "true"); err != nil {
			t.Fatal(err)
		}
		return env
	}
	return env("mine"), env("theirs"), origin
}

func landTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := chatGitRun(context.Background(), dir, "", args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func landTestCommit(t *testing.T, env chatWorkflowEnv, name, text, message string) {
	t.Helper()
	writeTestFile(t, env.cwd, name, text, time.Now())
	runTestGit(t, env.cwd, "add", "-A")
	runTestGit(t, env.cwd, "commit", "-qm", message)
}

func landTest(t *testing.T, env chatWorkflowEnv, request chatLandRequest) chatLandResult {
	t.Helper()
	result, err := landChat(env, request)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// Commits and uncommitted work land on top of what others landed, each
// commit kept, and nothing else changes in the checkout.
func TestLandPutsWorkOnTopOfOthers(t *testing.T) {
	mine, theirs, origin := landTestClones(t)
	if result := landTest(t, mine, chatLandRequest{}); !result.Nothing {
		t.Fatalf("nothing to land: %+v", result)
	}
	landTestCommit(t, theirs, "b.txt", "b2\n", "theirs")
	runTestGit(t, theirs.cwd, "push", "-q", "origin", "main")
	landTestCommit(t, mine, "a.txt", "a2\n", "mine one\n\nWhy.")
	writeTestFile(t, mine.cwd, "new.txt", "new\n", time.Now())

	result := landTest(t, mine, chatLandRequest{})
	if result.Changes == nil || !strings.Contains(result.Changes.Diff, "+new") || strings.Contains(result.Changes.Diff, "a2") {
		t.Fatalf("asks for a message for the uncommitted part: %+v", result)
	}
	result = landTest(t, mine, chatLandRequest{Message: "mine two"})
	if result.Commits != 2 || result.Subject != "mine two" || result.Test == nil || result.Target != "main" {
		t.Fatalf("landed: %+v", result)
	}
	if got := landTestGit(t, origin, "log", "--format=%s", "main"); got != "mine two\nmine one\ntheirs\nbase" {
		t.Fatalf("history:\n%s", got)
	}
	if got := landTestGit(t, origin, "log", "-1", "--format=%b", "main^"); got != "Why." {
		t.Fatalf("the replayed commit's body is %q", got)
	}
	if status := landTestGit(t, mine.cwd, "status", "--porcelain"); status != "" || readUndoTestFile(t, mine.cwd, "b.txt") != "b2\n" ||
		readUndoTestFile(t, mine.cwd, "notes.log") != "<missing>" {
		t.Fatalf("the checkout after: %q", status)
	}
}

// A conflict pushes nothing: the files get markers, on top of the target,
// and landing goes on once they are resolved.
func TestLandLeavesConflictsToResolve(t *testing.T) {
	mine, theirs, origin := landTestClones(t)
	landTestCommit(t, theirs, "a.txt", "theirs\n", "theirs")
	runTestGit(t, theirs.cwd, "push", "-q", "origin", "main")
	landTestCommit(t, mine, "a.txt", "mine\n", "mine")
	writeTestFile(t, mine.cwd, "b.txt", "b mine\n", time.Now())
	before := landTestGit(t, mine.cwd, "rev-parse", "HEAD")

	result := landTest(t, mine, chatLandRequest{Message: "x"})
	if !slices.Equal(result.Conflicts, []string{"a.txt"}) || result.Before == "" || result.Commit != "" {
		t.Fatalf("conflict: %+v", result)
	}
	text := readUndoTestFile(t, mine.cwd, "a.txt")
	if !strings.HasPrefix(text, "<<<<<<< ") || strings.Index(text, "mine") > strings.Index(text, "theirs") || readUndoTestFile(t, mine.cwd, "b.txt") != "b mine\n" {
		t.Fatalf("files: %q", text)
	}
	if got := landTestGit(t, mine.cwd, "rev-parse", result.Before+"^"); got != before {
		t.Fatal("the commits undone are not kept")
	}
	if _, err := landChat(mine, chatLandRequest{Message: "x"}); err == nil || !strings.Contains(err.Error(), "markers are left in a.txt") {
		t.Fatalf("landing the markers: %v", err)
	}
	writeTestFile(t, mine.cwd, "a.txt", "both\n=======\n", time.Now()) // a heading, not a marker
	if result = landTest(t, mine, chatLandRequest{Message: "resolved"}); result.Commits != 1 {
		t.Fatalf("landed: %+v", result)
	}
	if got := landTestGit(t, origin, "log", "--format=%s", "main"); got != "resolved\ntheirs\nbase" {
		t.Fatalf("history:\n%s", got)
	}
}

// Failing tests push and commit nothing. What they write is not landed.
func TestLandTestsBeforeItPushes(t *testing.T) {
	mine, _, origin := landTestClones(t)
	base := landTestGit(t, origin, "rev-parse", "main")
	writeTestFile(t, mine.cwd, "a.txt", "a2\n", time.Now())
	_ = setChatTestCommand(mine.testFile(), "echo broken; exit 1")
	result := landTest(t, mine, chatLandRequest{Message: "m"})
	if result.Test == nil || result.Test.ExitCode != 1 || result.Commit != "" ||
		landTestGit(t, origin, "rev-parse", "main") != base || landTestGit(t, mine.cwd, "rev-parse", "HEAD") != base {
		t.Fatalf("failing tests: %+v", result)
	}
	_ = setChatTestCommand(mine.testFile(), "echo junk > report.txt; echo late > a.txt")
	if result = landTest(t, mine, chatLandRequest{Message: "m"}); result.Commit == "" {
		t.Fatalf("landed: %+v", result)
	}
	if files := landTestGit(t, origin, "ls-tree", "--name-only", "main"); strings.Contains(files, "report") || landTestGit(t, origin, "show", "main:a.txt") != "a2" {
		t.Fatalf("landed what was not tested: %s", files)
	}
	if readUndoTestFile(t, mine.cwd, "a.txt") != "late\n" {
		t.Fatal("the file written meanwhile was lost")
	}
}

// Someone lands while the tests run: it catches up, tests again and lands
// on top, without forcing.
func TestLandGoesAgainWhenOthersLandFirst(t *testing.T) {
	mine, theirs, origin := landTestClones(t)
	landTestCommit(t, theirs, "b.txt", "b2\n", "theirs")
	writeTestFile(t, mine.cwd, "a.txt", "a2\n", time.Now())
	runs := filepath.Join(t.TempDir(), "runs")
	_ = setChatTestCommand(mine.testFile(), "echo run >> '"+runs+"'; git -C '"+theirs.cwd+"' push -q origin main")
	if result := landTest(t, mine, chatLandRequest{Message: "mine"}); result.Commits != 1 {
		t.Fatalf("landed: %+v", result)
	}
	if got := landTestGit(t, origin, "log", "--format=%s", "main"); got != "mine\ntheirs\nbase" {
		t.Fatalf("history:\n%s", got)
	}
	if got := readUndoTestFile(t, filepath.Dir(runs), "runs"); got != "run\nrun\n" {
		t.Fatalf("tested %q", got)
	}
}

func TestLandRefusesWhatItCannotDecide(t *testing.T) {
	mine, _, origin := landTestClones(t)
	refused := func(want string, request chatLandRequest) {
		t.Helper()
		if _, err := landChat(mine, request); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q: %v", want, err)
		}
	}
	runTestGit(t, mine.cwd, "switch", "-qc", "release")
	writeTestFile(t, mine.cwd, "a.txt", "a2\n", time.Now())
	refused("/land --on main", chatLandRequest{Message: "m"})
	refused("not a branch name", chatLandRequest{Message: "m", Target: "--force"})
	runTestGit(t, mine.cwd, "switch", "-qc", "jara/x")

	// Origin refuses: the work stays committed here and nothing loops.
	writeTestFile(t, origin, "hooks/pre-receive", "#!/bin/sh\necho protected >&2\nexit 1\n", time.Now())
	runTestGit(t, origin, "config", "core.hooksPath", filepath.Join(origin, "hooks"))
	if err := os.Chmod(filepath.Join(origin, "hooks/pre-receive"), 0700); err != nil {
		t.Fatal(err)
	}
	refused("/pr", chatLandRequest{Message: "m"})
	if got := landTestGit(t, mine.cwd, "log", "-1", "--format=%s"); got != "m" {
		t.Fatalf("HEAD is %q", got)
	}
	writeTestFile(t, mine.cwd, ".git/MERGE_HEAD", landTestGit(t, mine.cwd, "rev-parse", "HEAD")+"\n", time.Now())
	refused("under way", chatLandRequest{Message: "m"})
}

func TestLandCommandInTheWindow(t *testing.T) {
	for args, want := range map[string]chatLandRequest{
		"": {}, "fix: it\n\nWhy --no-test.": {Message: "fix: it\n\nWhy --no-test."},
		"--on dev --no-test done": {Target: "dev", NoTest: true, Message: "done"},
	} {
		if got, err := parseChatLand(args); err != nil || got != want {
			t.Errorf("%q: %+v %v", args, got, err)
		}
	}
	if _, err := parseChatLand("--force"); err == nil {
		t.Error("--force was taken")
	}

	var out, sent bytes.Buffer
	u := newChatCommandTestUI(&out, &sent)
	u.persistentSession, u.connected = true, true
	if _, err := u.line("/land --no-test"); err != nil || !strings.Contains(sent.String(), `"method":"jara/git/land"`) {
		t.Fatalf("%v %s", err, sent.String())
	}
	sent.Reset()
	if err := u.response(appMessage{ID: json.RawMessage(`1`), Result: json.RawMessage(`{"target":"main","changes":{"stat":"a.txt","diff":"+a2"}}`)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent.String(), "jara/btw") || !strings.Contains(sent.String(), "+a2") {
		t.Fatalf("side request %s", sent.String())
	}
	var asked struct {
		ID json.RawMessage `json:"id"`
	}
	for _, line := range strings.Split(sent.String(), "\n") {
		if strings.Contains(line, "jara/btw") {
			_ = json.Unmarshal([]byte(line), &asked)
		}
	}
	sent.Reset()
	if err := u.response(appMessage{ID: asked.ID, Result: json.RawMessage(`{"answer":"feat: a"}`)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent.String(), `"message":"feat: a"`) || !strings.Contains(sent.String(), `"noTest":true`) {
		t.Fatalf("lands with the message and the flags: %s", sent.String())
	}
}

// A history with a merge is not replayed: its changes land as one commit.
func TestLandSquashesAMergedHistory(t *testing.T) {
	mine, theirs, origin := landTestClones(t)
	landTestCommit(t, theirs, "b.txt", "b2\n", "theirs")
	runTestGit(t, theirs.cwd, "push", "-q", "origin", "main")
	runTestGit(t, mine.cwd, "switch", "-qc", "side")
	landTestCommit(t, mine, "side.txt", "side\n", "side")
	runTestGit(t, mine.cwd, "switch", "-q", "main")
	landTestCommit(t, mine, "a.txt", "a2\n", "mine")
	runTestGit(t, mine.cwd, "merge", "-q", "--no-edit", "side")
	result := landTest(t, mine, chatLandRequest{})
	if result.Changes == nil || result.Before == "" {
		t.Fatalf("asks for the one commit's message: %+v", result)
	}
	if result = landTest(t, mine, chatLandRequest{Message: "all"}); result.Commits != 1 ||
		landTestGit(t, origin, "log", "--format=%s", "main") != "all\ntheirs\nbase" ||
		landTestGit(t, origin, "show", "main:side.txt") != "side" {
		t.Fatalf("landed: %+v", result)
	}
}
