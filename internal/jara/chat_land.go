package jara

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/fsutil"
)

// The session's side of /land: it brings the checkout onto origin's target
// branch, tests that, commits exactly the files it tested and pushes them,
// never by force. When someone landed meanwhile, it does so again.

const (
	chatLandMethod   = "jara/git/land"
	chatLandAttempts = 3
	chatLandGitTime  = 10 * time.Minute // a commit or push, with its hooks
)

type chatLandRequest struct {
	Message string `json:"message,omitempty"`
	Target  string `json:"target,omitempty"`
	NoTest  bool   `json:"noTest,omitempty"`
}

// chatLandResult says how far it got: Conflicts, Changes (it needs a commit
// message), a failed Test, or what it pushed as Commit.
type chatLandResult struct {
	Target    string                `json:"target"`
	Conflicts []string              `json:"conflicts,omitempty"`
	Before    string                `json:"before,omitempty"` // keeps commits undone for the conflicts
	Changes   *chatGitChangesResult `json:"changes,omitempty"`
	Test      *chatTestResult       `json:"test,omitempty"`
	Untested  string                `json:"untested,omitempty"` // why no tests ran
	Nothing   bool                  `json:"nothing,omitempty"`
	Commit    string                `json:"commit,omitempty"`
	Subject   string                `json:"subject,omitempty"`
	Commits   int                   `json:"commits,omitempty"`
}

func landChat(env chatWorkflowEnv, request chatLandRequest) (chatLandResult, error) {
	var result chatLandResult
	git := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), chatLandGitTime)
		defer cancel()
		return chatGitRun(ctx, env.cwd, "", args...)
	}
	var err error
	if result.Target, err = chatLandTarget(env.cwd, request.Target); err != nil {
		return result, err
	}
	if err = chatLandReady(env.cwd, git); err != nil {
		return result, err
	}
	unlock, err := chatLandLock(git)
	if err != nil {
		return result, err
	}
	defer unlock()
	if err = noSharedTasks(env.name); err != nil {
		return result, err
	}
	message := strings.TrimSpace(request.Message)
	for attempt := 1; ; attempt++ {
		target, err := chatLandFetch(git, result.Target)
		if err != nil {
			return result, err
		}
		moved, err := checkpoint.Onto(env.cwd, target)
		if err != nil {
			return result, fmt.Errorf("bring this workspace onto %s: %w", result.Target, err)
		}
		if moved.Squashed {
			result.Before = moved.Before
		}
		if result.Conflicts = moved.Conflicts; len(result.Conflicts) > 0 {
			return result, nil
		}
		tree, headTree, err := checkpoint.WorkingTree(env.cwd)
		if err != nil {
			return result, err
		}
		head, err := git("rev-parse", "HEAD")
		if err != nil {
			return result, err
		}
		if left := chatLeftMarkers(env.cwd, git, target, tree); len(left) > 0 {
			return result, fmt.Errorf("conflict markers are left in %s; resolve them first", strings.Join(left, ", "))
		}
		dirty := tree != headTree
		switch {
		case !dirty && head == target:
			result.Nothing = true
			return result, nil
		case dirty && message == "":
			changes, err := chatGitChanges(env.cwd)
			result.Changes = &changes
			return result, err
		}
		if request.NoTest {
			result.Untested = "you asked for none"
		} else if test, err := runChatTests(env.testFile(), env.cwd, ""); err != nil {
			result.Untested = "no test command was found; /test set COMMAND sets one"
		} else if result.Test = &test; test.ExitCode != 0 || test.TimedOut || test.Error != "" {
			return result, nil
		}
		if now, err := git("rev-parse", "HEAD"); err != nil || now != head {
			return result, errors.New("something was committed here while the tests ran; use /land again")
		}
		if dirty {
			if err = chatLandCommit(env.cwd, git, tree, message); err != nil {
				return result, err
			}
		}
		pushErr := error(nil)
		if _, pushErr = git("push", "--quiet", "origin", "HEAD:refs/heads/"+result.Target); pushErr == nil {
			line, _ := git("log", "-1", "--format=%h%x00%s")
			result.Commit, result.Subject, _ = strings.Cut(line, "\x00")
			count, _ := git("rev-list", "--count", target+"..HEAD")
			_, _ = fmt.Sscan(count, &result.Commits)
			return result, nil
		}
		if now, err := chatLandFetch(git, result.Target); err != nil || now == target {
			return result, fmt.Errorf("origin did not take the push: %w\nThe work is committed here. If %s takes no direct pushes, open a pull request with /pr", pushErr, result.Target)
		}
		if attempt == chatLandAttempts {
			return result, fmt.Errorf("others kept landing on %s first; the work is committed here, use /land again", result.Target)
		}
		// What is uncommitted now was not there when it was tested.
		if tree, headTree, err = checkpoint.WorkingTree(env.cwd); err != nil || tree != headTree {
			return result, fmt.Errorf("someone landed on %s first, and files changed here while the tests ran; the work is committed here, use /land again", result.Target)
		}
	}
}

// chatLandLock keeps a checkout to one landing or /bring at a time.
func chatLandLock(git func(...string) (string, error)) (func(), error) {
	dir, err := git("rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	unlock, err := fsutil.LockFile(filepath.Join(dir, "jara-land.lock"), 0)
	if errors.Is(err, fsutil.ErrLockTimeout) {
		return nil, errors.New("a landing or a merge from another workspace is running here already")
	}
	return unlock, err
}

// noSharedTasks refuses while a delegated task edits this very checkout:
// its half-done work would land.
func noSharedTasks(workspace string) error {
	if workspace == "" {
		return nil
	}
	tasks, err := listTasks(workspace)
	for _, task := range tasks {
		if task.Worktree == "" && task.Permission != permissionReadOnly && reconcileTask(task).Status == taskRunning {
			return fmt.Errorf("the delegated task %s is still working in this checkout", task.ID)
		}
	}
	return err
}

// chatLandTarget is the branch to land on: the one asked for, or origin's
// default branch from that branch itself or one Jara made. Work on another
// branch may belong elsewhere, so it has to be said.
func chatLandTarget(cwd, asked string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), chatGitTimeout)
	defer cancel()
	if err := chatGitCheckout(ctx, cwd); err != nil {
		return "", err
	}
	if _, err := chatGitRun(ctx, cwd, "", "remote", "get-url", "origin"); err != nil {
		return "", errors.New("this checkout has no origin remote to land on")
	}
	branch, _ := chatGitRun(ctx, cwd, "", "branch", "--show-current")
	if branch == "" {
		return "", errors.New("HEAD is detached; switch to a branch first (!git switch -c jara/NAME)")
	}
	if asked != "" {
		if _, err := chatGitRun(ctx, cwd, "", "check-ref-format", "--branch", asked); err != nil {
			return "", fmt.Errorf("%q is not a branch name", asked)
		}
		return asked, nil
	}
	main := chatDefaultBranch(ctx, cwd)
	if branch != main && !strings.HasPrefix(branch, "jara/") {
		return "", fmt.Errorf("this workspace is on %s; say where it lands: /land --on %s, or /land --on %s", branch, main, branch)
	}
	return main, nil
}

// chatLandReady refuses a checkout in the middle of a Git operation.
func chatLandReady(cwd string, git func(...string) (string, error)) error {
	if unmerged, err := git("ls-files", "--unmerged"); err != nil || unmerged != "" {
		return errors.Join(err, errors.New("Git has unmerged files here; finish or abort that merge first"))
	}
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"} {
		path, err := git("rev-parse", "--git-path", name)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		if _, err = os.Stat(path); err == nil {
			return errors.New("a merge, rebase, cherry-pick or revert is under way here; finish or abort it first")
		}
	}
	return nil
}

// chatLandFetch fetches origin's branch and returns its commit.
func chatLandFetch(git func(...string) (string, error), branch string) (string, error) {
	tracking := "refs/remotes/origin/" + branch
	if _, err := git("fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+branch+":"+tracking); err != nil {
		return "", err
	}
	return git("rev-parse", "--verify", tracking+"^{commit}")
}

// chatLeftMarkers are the files whose changes from target to tree add
// conflict markers.
func chatLeftMarkers(cwd string, git func(...string) (string, error), target, tree string) []string {
	// --check fails when it finds something, and then its findings are the
	// error's text; it also takes a heading's ======= for a marker.
	_, err := git("-c", "core.quotepath=off", "diff", "--check", target, tree)
	if err == nil {
		return nil
	}
	var left []string
	seen := map[string]bool{}
	for _, line := range strings.Split(err.Error(), "\n") {
		place, ok := strings.CutSuffix(line, ": leftover conflict marker")
		if !ok {
			continue
		}
		place = strings.TrimPrefix(place, "git -c: ")
		file := place[:max(0, strings.LastIndexByte(place, ':'))]
		if file == "" || seen[file] {
			continue
		}
		seen[file] = true
		if _, err := git("grep", "--quiet", "-e", "^<<<<<<< ", tree, "--", ":(top,literal)"+file); err == nil {
			left = append(left, file)
		}
	}
	return left
}

// chatLandCommit commits tree, the files that were tested, whatever the
// tests or anyone wrote since; the checkout's commit hooks run.
func chatLandCommit(cwd string, git func(...string) (string, error), tree, message string) error {
	if _, err := git("read-tree", tree); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), chatLandGitTime)
	defer cancel()
	_, err := chatGitRun(ctx, cwd, message+"\n", "commit", "--quiet", "--file=-")
	return err
}

func init() {
	chatWorkflowHandlers[chatLandMethod] = chatWorkflowHandler{refuseBusy: true, handle: func(env chatWorkflowEnv, params json.RawMessage) (any, error) {
		var request chatLandRequest
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, errors.New("invalid land request")
		}
		return landChat(env, request)
	}}
}
