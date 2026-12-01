package jara

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
)

// A device is the home of the workspaces it runs. When it gives one up
// without being asked (it slept or shut down, lost power or its network, and
// the remote host continued), it records a reclaim. Its background daemon
// then takes the conversation back once the remote host is idle, as an open
// window would, so work returns to the machine that started it without
// opening anything. Moving a conversation on purpose (/quit, /remote, or
// another device taking over) records nothing, and a reclaim is dropped once
// another device holds the workspace.

// runnerReclaimInterval is how often the daemon tries; a claim that has to
// wait registers the device, and the host hands back within its 20-second
// grace for waiting devices.
const runnerReclaimInterval = 10 * time.Second

// runnerReclaimWaitingInterval is how often it tries while the host is busy.
const runnerReclaimWaitingInterval = 3 * time.Second

// runnerReclaimTimeout bounds one attempt, which may catch up on the
// checkout and every conversation the host continued.
const runnerReclaimTimeout = 5 * time.Minute

// Outcomes the reclaim helper reports on its last output line.
const (
	reclaimTaken   = "jara-reclaim: taken"
	reclaimWaiting = "jara-reclaim: waiting"
	reclaimDropped = "jara-reclaim: dropped"
)

var errRunnerWaiting = errors.New("another machine runs this conversation")

// runnerWaitError reports which machine a background claim waits for.
type runnerWaitError struct{ runner string }

func (e *runnerWaitError) Error() string { return e.runner + " runs this conversation" }
func (e *runnerWaitError) Unwrap() error { return errRunnerWaiting }

func runnerReclaimPath(id string) string {
	return filepath.Join(daemonDir(), "reclaim", id+".json")
}

// saveRunnerReclaim records q's workspace for this device's daemon to take
// back, with the executable and environment of the session (your shell's,
// so the agent CLIs and credentials are found).
func saveRunnerReclaim(q Request) error {
	if q.RemoteName == "" || !nameRE.MatchString(q.ID) {
		return nil
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	q.Conversation, q.New, q.Resume, q.ResumeLatest = "", false, false, false
	q.Prompt, q.BackgroundPromptID, q.Continue, q.Epoch = "", "", "", 0
	entry := daemonResume{Executable: executable, Request: q, Env: os.Environ(), At: time.Now().Unix()}
	return fsutil.WriteJSON(runnerReclaimPath(q.ID), entry)
}

func dropRunnerReclaim(id string) { _ = os.Remove(runnerReclaimPath(id)) }

func loadRunnerReclaim(id string) (daemonResume, bool) {
	data, err := os.ReadFile(runnerReclaimPath(id))
	if err != nil {
		return daemonResume{}, false
	}
	var entry daemonResume
	if json.Unmarshal(data, &entry) != nil || entry.Request.ID != id ||
		time.Since(time.Unix(entry.At, 0)) > daemonResumeMaxAge {
		dropRunnerReclaim(id)
		return daemonResume{}, false
	}
	return entry, true
}

func pendingRunnerReclaims() []string {
	entries, _ := os.ReadDir(filepath.Join(daemonDir(), "reclaim"))
	var ids []string
	for _, entry := range entries {
		if id, ok := strings.CutSuffix(entry.Name(), ".json"); ok && nameRE.MatchString(id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// runRunnerReclaims is the daemon's loop: it tries each recorded reclaim
// whose session is not running here, backing off after failures (no
// network yet after boot, a conflicting checkout) but not while waiting for
// a busy host.
func runRunnerReclaims(stop <-chan struct{}) {
	retry := map[string]time.Time{}
	failures := map[string]int{}
	timer := time.NewTimer(2 * time.Second) // the network may still be coming up
	defer timer.Stop()
	for {
		select {
		case <-stop:
			return
		case <-timer.C:
		}
		for _, id := range pendingRunnerReclaims() {
			if chatDaemonRunning(id) || time.Now().Before(retry[id]) {
				continue
			}
			retry[id] = time.Now().Add(runnerReclaimInterval)
			entry, ok := loadRunnerReclaim(id)
			if !ok {
				continue
			}
			outcome, err := attemptRunnerReclaim(entry)
			switch {
			case err != nil:
				failures[id]++
				delay := min(runnerReclaimInterval<<min(failures[id], 5), 2*time.Minute)
				retry[id] = time.Now().Add(delay)
				fmt.Fprintf(os.Stderr, "Could not take %s back yet (retrying in %s): %v\n", entry.Request.Root, delay, err)
			case outcome == reclaimTaken:
				delete(failures, id)
				fmt.Fprintf(os.Stderr, "Took the conversation in %s back from %s.\n", entry.Request.Root, entry.Request.RemoteName)
			case outcome == reclaimWaiting:
				// Registered with the busy host: claim again soon after it
				// hands back, within its grace for waiting devices.
				delete(failures, id)
				retry[id] = time.Now().Add(runnerReclaimWaitingInterval)
			default:
				delete(failures, id)
			}
		}
		timer.Reset(runnerReclaimWaitingInterval)
	}
}

// attemptRunnerReclaim runs `jara _runner-reclaim` as the session that
// recorded the reclaim would have run.
func attemptRunnerReclaim(entry daemonResume) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), runnerReclaimTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, entry.Executable, "_runner-reclaim", token(entry.Request))
	if len(entry.Env) > 0 {
		cmd.Env = entry.Env
	}
	if info, err := os.Stat(entry.Request.Root); err == nil && info.IsDir() {
		cmd.Dir = entry.Request.Root
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	outcome := ""
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		if line := strings.TrimSpace(scanner.Text()); strings.HasPrefix(line, "jara-reclaim: ") {
			outcome = line
		}
	}
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			return outcome, err
		}
		return outcome, errors.New(lastLine(detail))
	}
	return outcome, nil
}

func lastLine(text string) string {
	if index := strings.LastIndexByte(text, '\n'); index >= 0 {
		return text[index+1:]
	}
	return text
}

// runRunnerReclaim is `jara _runner-reclaim`: it claims q's workspace for
// this device without a window, as a window reconnecting by itself would
// (never displacing another online device), and starts its session here,
// kept running without a window and loaded on its conversation.
func runRunnerReclaim(q Request) error {
	report := func(outcome string) error { fmt.Println(outcome); return nil }
	config, err := readConfig()
	if err != nil {
		return err
	}
	binding, attached := config.Bindings[q.Root]
	if !attached || binding.Remote != q.RemoteName || binding.Workspace != q.Workspace {
		dropRunnerReclaim(q.ID) // the folder was detached or moved elsewhere
		return report(reclaimDropped)
	}
	remote, ok := config.Remotes[binding.Remote]
	if !ok {
		dropRunnerReclaim(q.ID)
		return report(reclaimDropped)
	}
	if info, statErr := os.Stat(q.Root); statErr != nil || !info.IsDir() {
		dropRunnerReclaim(q.ID)
		return report(reclaimDropped)
	}
	if !localRunnerAvailable() {
		return fmt.Errorf("the Codex CLI is not on this session's PATH")
	}
	_, _, isGit := workspaceContext(config, q.Root, false)
	o := localRunnerOpen{remote: remote, remoteName: binding.Remote, binding: binding, root: q.Root, isGit: isGit, background: true}
	q.Runner, q.Headless = runnerDeviceName(), true
	app, _, err := connectLocalRunner(o, q, false)
	var waiting *runnerWaitError
	if errors.As(err, &waiting) {
		if waiting.runner != runnerHub {
			dropRunnerReclaim(q.ID) // you moved the conversation to another device
			return report(reclaimDropped)
		}
		return report(reclaimWaiting)
	}
	if err != nil {
		return err
	}
	app.close()
	return report(reclaimTaken)
}
