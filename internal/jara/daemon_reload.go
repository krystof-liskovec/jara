package jara

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/termout"
)

// The daemon keeps running the binary it started from, so after an install it
// runs old code until it restarts. jara daemon reload (which install.sh runs)
// restarts it once no session needs it; restarting stops every session it
// started, so a busy one defers the restart instead of being interrupted.

// Seams for tests: the service restart and the daemon answering afterwards.
var (
	restartDaemonService = restartInstalledDaemonService
	daemonReloadWait     = 10 * time.Second
)

func reloadDaemon() error {
	file, err := daemonServiceFile()
	if err != nil {
		return nil // no daemon on this platform: nothing to reload
	}
	if _, err = os.Stat(file); err != nil {
		termout.Stdout().Info("No Jara daemon is installed; nothing to restart.")
		return nil
	}
	before, err := callDaemon(daemonMessage{Op: "ping"})
	if err != nil {
		termout.Stdout().Info("The Jara daemon is not running; it starts on the new binary next time.")
		return nil
	}
	if blockers := daemonReloadBlockers(); len(blockers) > 0 {
		out := termout.Stdout()
		out.Warn("The Jara daemon keeps running %s until its sessions are idle: %s", before.Version, strings.Join(blockers, "; "))
		out.Hint("Run `jara daemon reload` once they finish.")
		return nil
	}
	if err = restartDaemonService(); err != nil {
		return fmt.Errorf("restart the Jara daemon: %w", err)
	}
	deadline := time.Now().Add(daemonReloadWait)
	for {
		after, pingErr := callDaemon(daemonMessage{Op: "ping"})
		if pingErr == nil && after.PID != before.PID {
			termout.Stdout().Success("Restarted the Jara daemon on %s", after.Version)
			return nil
		}
		if time.Now().After(deadline) {
			return termout.Fail("The Jara daemon did not come back after its restart", "See `jara status`, and its log: `journalctl --user -u jara`")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// daemonReloadBlockers names the sessions busy with a turn or waiting work:
// restarting the daemon would hand them over to a worker. Idle ones stop
// and start again on the new binary when a window opens them.
func daemonReloadBlockers() []string {
	entries, _ := os.ReadDir(filepath.Join(fsutil.DataRoot(), "chat"))
	var busy []string
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".sock")
		if !ok {
			continue
		}
		state, running := readChatDaemonState(id)
		paths, err := chatDaemonPathSet(id)
		if running && err == nil && (state.ActiveTurn || chatWorkPending(paths)) {
			busy = append(busy, state.Workspace+" is working")
		}
	}
	return busy
}

func restartInstalledDaemonService() error {
	return runServiceTool("systemctl", "--user", "restart", daemonUnitName)
}

// ReloadDaemon is reloadDaemon for jara update.
func ReloadDaemon() error { return reloadDaemon() }

// chatWorkPending reads the saved schedule and crunch stores directly; loading
// them through their managers would rewrite interrupted jobs.
func chatWorkPending(paths chatDaemonPaths) bool {
	var schedules []struct {
		Status string `json:"status"`
	}
	if data, err := os.ReadFile(paths.schedules); err == nil {
		if json.Unmarshal(data, &schedules) != nil {
			return true
		}
		for _, job := range schedules {
			if job.Status == "pending" || job.Status == "running" {
				return true
			}
		}
	} else if !os.IsNotExist(err) {
		return true
	}
	var crunch struct {
		Status string `json:"status"`
	}
	if data, err := os.ReadFile(paths.crunch); err == nil {
		if json.Unmarshal(data, &crunch) != nil {
			return true
		}
		return crunchJobActive(crunch.Status)
	} else if !os.IsNotExist(err) {
		return true
	}
	return false
}
