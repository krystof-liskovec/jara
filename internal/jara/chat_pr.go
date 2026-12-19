package jara

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// /pr pushes the branch to origin and opens a pull request on the host
// the origin names: GitHub with gh, GitLab with glab, and anything else
// as Gitea or Forgejo, through its API.

const chatPRLogLimit = 12 << 10 // commit log bytes a title is written from

// chatPRInfo is the branch a pull request would come from.
type chatPRInfo struct {
	Branch  string `json:"branch"`
	Default string `json:"default"`
	Origin  string `json:"origin"`
	Host    string `json:"host"` // github, gitlab or gitea
	Ahead   int    `json:"ahead"`
	Log     string `json:"log,omitempty"`
	Dirty   bool   `json:"dirty,omitempty"`
}

type chatPRRequest struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type chatPRResult struct {
	URL  string `json:"url"`
	Host string `json:"host"`
}

// chatRemote is a Git origin as its host's web address and repository.
type chatRemote struct {
	Scheme, Host, Owner, Repo string // Host may carry a port
}

var chatSCPRemote = regexp.MustCompile(`^(?:[^@/:]+@)?([^/:]+):(.+)$`)

func parseChatRemote(origin string) (chatRemote, error) {
	remote := chatRemote{Scheme: "https"}
	var path string
	if strings.Contains(origin, "://") {
		u, err := url.Parse(origin)
		if err != nil {
			return remote, fmt.Errorf("origin %q is not a URL", origin)
		}
		remote.Host, path = u.Host, u.Path
		switch u.Scheme {
		case "http", "https":
			remote.Scheme = u.Scheme
		case "ssh", "git":
			remote.Host = u.Hostname() // the web runs on its own port
		default:
			return remote, fmt.Errorf("origin %q is not on a Git host", origin)
		}
	} else if m := chatSCPRemote.FindStringSubmatch(origin); m != nil {
		remote.Host, path = m[1], m[2]
	} else {
		return remote, fmt.Errorf("origin %q is not on a Git host", origin)
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	slash := strings.LastIndex(path, "/")
	if remote.Host == "" || slash <= 0 || slash == len(path)-1 {
		return remote, fmt.Errorf("origin %q does not name an owner and repository", origin)
	}
	remote.Owner, remote.Repo = path[:slash], path[slash+1:]
	return remote, nil
}

// kind is the host's family: github, gitlab, or gitea (Gitea, Forgejo,
// Codeberg, and any host that is not one of the others).
func (r chatRemote) kind() string {
	host := strings.ToLower(r.Host)
	switch {
	case strings.Contains(host, "github"):
		return "github"
	case strings.Contains(host, "gitlab"):
		return "gitlab"
	}
	return "gitea"
}

func (r chatRemote) web() string { return r.Scheme + "://" + r.Host }

// chatDefaultBranch is origin's default branch: as origin/HEAD records
// it, as origin says, or main or master.
func chatDefaultBranch(ctx context.Context, cwd string) string {
	if ref, err := chatGitRun(ctx, cwd, "", "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		return strings.TrimPrefix(ref, "origin/")
	}
	lsCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if out, err := chatGitRun(lsCtx, cwd, "", "ls-remote", "--symref", "origin", "HEAD"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
				if name, _, ok := strings.Cut(ref, "\t"); ok {
					return name
				}
			}
		}
	}
	for _, name := range []string{"main", "master"} {
		if _, err := chatGitRun(ctx, cwd, "", "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+name); err == nil {
			return name
		}
	}
	return "main"
}

func chatGitPRInfo(cwd string) (chatPRInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), chatGitTimeout)
	defer cancel()
	var info chatPRInfo
	if err := chatGitCheckout(ctx, cwd); err != nil {
		return info, err
	}
	var err error
	if info.Origin, err = chatGitRun(ctx, cwd, "", "remote", "get-url", "origin"); err != nil {
		return info, errors.New("this checkout has no origin remote to open a pull request on")
	}
	remote, err := parseChatRemote(info.Origin)
	if err != nil {
		return info, err
	}
	info.Host = remote.kind()
	info.Branch, _ = chatGitRun(ctx, cwd, "", "branch", "--show-current")
	info.Default = chatDefaultBranch(ctx, cwd)
	status, _ := chatGitRun(ctx, cwd, "", "status", "--porcelain", "--untracked-files=normal")
	info.Dirty = status != ""
	base := "refs/remotes/origin/" + info.Default
	if _, err := chatGitRun(ctx, cwd, "", "rev-parse", "--verify", "--quiet", base); err != nil {
		base = info.Default // not fetched: the local branch, if any
	}
	if count, err := chatGitRun(ctx, cwd, "", "rev-list", "--count", base+"..HEAD"); err == nil {
		info.Ahead, _ = strconv.Atoi(count)
	}
	if log, err := chatGitRun(ctx, cwd, "", "log", "--max-count=50", "--format=- %s%n%w(0,2,2)%b", base+"..HEAD"); err == nil {
		info.Log = trimChatTail(log, chatPRLogLimit, false)
	}
	return info, nil
}

// chatPRRefusal says why the branch cannot be proposed, or "".
func chatPRRefusal(info chatPRInfo) string {
	switch {
	case info.Branch == "":
		return "HEAD is detached; switch to a branch first (!git switch -c jara/NAME)."
	case info.Branch == info.Default:
		return "You are on " + info.Default + ", the default branch, so there is nothing to propose a merge from. " +
			"Start the work in a new worktree from the launcher (\"New conversation in a new worktree\"), or move it to a branch here: !git switch -c jara/NAME, then /pr."
	case info.Ahead == 0:
		return "Branch " + info.Branch + " has no commits that " + info.Default + " lacks; /commit first."
	}
	return ""
}

func createChatPR(ctx context.Context, cwd string, request chatPRRequest) (chatPRResult, error) {
	info, err := chatGitPRInfo(cwd)
	if err != nil {
		return chatPRResult{}, err
	}
	if refusal := chatPRRefusal(info); refusal != "" {
		return chatPRResult{}, errors.New(refusal)
	}
	request.Title = strings.TrimSpace(request.Title)
	if request.Title == "" {
		return chatPRResult{}, errors.New("the pull request needs a title")
	}
	remote, err := parseChatRemote(info.Origin)
	if err != nil {
		return chatPRResult{}, err
	}
	if _, err = chatGitRun(ctx, cwd, "", "push", "--set-upstream", "origin", "HEAD:refs/heads/"+info.Branch); err != nil {
		return chatPRResult{}, err
	}
	url, err := openChatPR(ctx, cwd, remote, info, request)
	return chatPRResult{URL: url, Host: info.Host}, err
}
