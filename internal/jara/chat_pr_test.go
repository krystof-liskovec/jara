package jara

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseChatRemote(t *testing.T) {
	for origin, want := range map[string]string{
		"git@github.com:me/app.git":                     "github https://github.com me/app",
		"https://gitlab.example.com/group/sub/app.git":  "gitlab https://gitlab.example.com group/sub/app",
		"ssh://git@git.example.com:2222/me/app.git":     "gitea https://git.example.com me/app",
		"https://codeberg.org/me/app":                   "gitea https://codeberg.org me/app",
		"http://127.0.0.1:3000/me/app.git":              "gitea http://127.0.0.1:3000 me/app",
		"https://github.enterprise.example/org/app.git": "github https://github.enterprise.example org/app",
	} {
		remote, err := parseChatRemote(origin)
		if got := remote.kind() + " " + remote.web() + " " + remote.Owner + "/" + remote.Repo; err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", origin, got, err, want)
		}
	}
	for _, origin := range []string{"/srv/git/app.git", "https://example.com/app", "file:///srv/app.git"} {
		if _, err := parseChatRemote(origin); err == nil {
			t.Errorf("%s parsed", origin)
		}
	}
}

// The Gitea API gets the token and the pull request's fields; tea's login
// for the host supplies the token.
func TestChatGiteaPullRequest(t *testing.T) {
	isolatedGit(t)
	var got struct {
		path, auth string
		pull       chatGiteaPull
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.path, got.auth = r.URL.Path, r.Header.Get("Authorization")
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &got.pull)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"html_url":"` + "http://" + r.Host + `/me/app/pulls/7"}`))
	}))
	defer server.Close()
	remote, err := parseChatRemote(server.URL + "/me/app.git")
	if err != nil {
		t.Fatal(err)
	}
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("GITEA_TOKEN", "")
	t.Setenv("FORGEJO_TOKEN", "")
	writeTestFile(t, config, "tea/config.yml", "logins:\n  - name: other\n    url: https://elsewhere.example\n    token: wrong\n  - name: here\n    url: "+server.URL+"\n    token: tea-token\n    user: me\n", time.Now())
	if token := chatGiteaToken(context.Background(), t.TempDir(), remote); token != "tea-token" {
		t.Fatalf("token %q", token)
	}
	url, err := openChatPR(context.Background(), t.TempDir(), remote, chatPRInfo{Branch: "jara/x", Default: "main"}, chatPRRequest{Title: "Add x", Body: "Why."})
	if err != nil || url != server.URL+"/me/app/pulls/7" {
		t.Fatalf("url %q %v", url, err)
	}
	if got.path != "/api/v1/repos/me/app/pulls" || got.auth != "token tea-token" ||
		got.pull != (chatGiteaPull{Title: "Add x", Body: "Why.", Head: "jara/x", Base: "main"}) {
		t.Fatalf("request %+v", got)
	}
}

// On GitHub, /pr runs gh pr create and reports the address it printed;
// without gh it says where to open the pull request by hand.
func TestChatGitHubPullRequestUsesGh(t *testing.T) {
	bin := t.TempDir()
	argsFile := filepath.Join(t.TempDir(), "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\necho 'Creating pull request'\necho https://github.com/me/app/pull/3\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	remote, _ := parseChatRemote("git@github.com:me/app.git")
	info := chatPRInfo{Branch: "jara/x", Default: "main"}
	url, err := openChatPR(context.Background(), t.TempDir(), remote, info, chatPRRequest{Title: "Add x", Body: "Why."})
	if err != nil || url != "https://github.com/me/app/pull/3" {
		t.Fatalf("url %q %v", url, err)
	}
	args, _ := os.ReadFile(argsFile)
	if string(args) != "pr\ncreate\n--title\nAdd x\n--body\nWhy.\n--base\nmain\n--head\njara/x\n" {
		t.Fatalf("gh args %q", args)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := openChatPR(context.Background(), t.TempDir(), remote, info, chatPRRequest{Title: "x"}); err == nil ||
		!strings.Contains(err.Error(), "https://github.com/me/app/compare/main...jara/x?expand=1") {
		t.Fatalf("without gh: %v", err)
	}
}

// /pr refuses the default branch, and on a branch pushes it and opens the
// pull request on the host.
func TestCreateChatPR(t *testing.T) {
	repo := undoTestRepo(t)
	bare := t.TempDir()
	runTestGit(t, bare, "init", "-q", "--bare")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"html_url":"https://git.example/me/app/pulls/1"}`))
	}))
	defer server.Close()
	runTestGit(t, repo, "remote", "add", "origin", server.URL+"/me/app.git")
	runTestGit(t, repo, "config", "remote.origin.pushurl", bare)
	runTestGit(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	runTestGit(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	t.Setenv("GITEA_TOKEN", "secret")
	if _, err := createChatPR(context.Background(), repo, chatPRRequest{Title: "x"}); err == nil || !strings.Contains(err.Error(), "default branch") {
		t.Fatalf("on main: %v", err)
	}
	runTestGit(t, repo, "switch", "-q", "-c", "jara/feature")
	if _, err := createChatPR(context.Background(), repo, chatPRRequest{Title: "x"}); err == nil || !strings.Contains(err.Error(), "/commit first") {
		t.Fatalf("no commits: %v", err)
	}
	writeTestFile(t, repo, "a.txt", "feature\n", time.Now())
	if _, err := chatGitCommit(repo, "feat: the feature"); err != nil {
		t.Fatal(err)
	}
	info, err := chatGitPRInfo(repo)
	if err != nil || info.Ahead != 1 || info.Default != "main" || info.Host != "gitea" || !strings.Contains(info.Log, "- feat: the feature") {
		t.Fatalf("info %+v %v", info, err)
	}
	result, err := createChatPR(context.Background(), repo, chatPRRequest{Title: "The feature", Body: "Body"})
	if err != nil || result.URL != "https://git.example/me/app/pulls/1" {
		t.Fatalf("pr %+v %v", result, err)
	}
	if out, _ := chatGitRun(context.Background(), bare, "", "rev-parse", "refs/heads/jara/feature"); out == "" {
		t.Fatal("the branch was not pushed")
	}
}

// Without a title the window asks the agent on the side and opens the
// pull request with what it wrote.
func TestChatPRCommandAsksForTheTitle(t *testing.T) {
	var out, sent bytes.Buffer
	u := newChatCommandTestUI(&out, &sent)
	u.persistentSession, u.connected = true, true
	if _, err := u.line("/pr"); err != nil || !strings.Contains(sent.String(), `"method":"jara/git/prInfo"`) {
		t.Fatalf("info request: %v %s", err, sent.String())
	}
	if err := u.response(appMessage{ID: json.RawMessage(`1`), Result: json.RawMessage(`{"branch":"main","default":"main","ahead":0}`)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "new worktree") || !strings.Contains(out.String(), "git switch -c jara/") {
		t.Fatalf("default branch: %q", out.String())
	}
	sent.Reset()
	if _, err := u.line("/pr"); err != nil {
		t.Fatal(err)
	}
	if err := u.response(appMessage{ID: json.RawMessage(`2`), Result: json.RawMessage(`{"branch":"jara/x","default":"main","ahead":2,"log":"- feat: one\n- fix: two\n"}`)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent.String(), `"method":"jara/btw"`) || !strings.Contains(sent.String(), "feat: one") {
		t.Fatalf("side request %s", sent.String())
	}
	sent.Reset()
	answer, _ := json.Marshal(map[string]string{"answer": "Title: Add one and fix two\n\nAdds one.\n"})
	if err := u.response(appMessage{ID: json.RawMessage(`3`), Result: answer}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent.String(), `"method":"jara/git/pr"`) || !strings.Contains(sent.String(), `"title":"Add one and fix two"`) || !strings.Contains(sent.String(), `"body":"Adds one."`) {
		t.Fatalf("pr request %s", sent.String())
	}
	if err := u.response(appMessage{ID: json.RawMessage(`4`), Result: json.RawMessage(`{"url":"https://github.com/me/app/pull/9"}`)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Opened the pull request: https://github.com/me/app/pull/9") {
		t.Fatalf("output %q", out.String())
	}
}
