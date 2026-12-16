package jara

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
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
		fmt.Println("No Jara daemon is installed; nothing to restart.")
		return nil
	}
	before, err := callDaemon(daemonMessage{Op: "ping"})
	if err != nil {
		fmt.Println("The Jara daemon is not running; it starts on the new binary next time.")
		return nil
	}
	if blockers := daemonReloadBlockers(); len(blockers) > 0 {
		fmt.Printf("The Jara daemon keeps running %s until its sessions are idle: %s.\n"+
			"Run jara daemon reload once they finish.\n", before.Version, strings.Join(blockers, "; "))
		return nil
	}
	if err = restartDaemonService(); err != nil {
		return fmt.Errorf("restart the Jara daemon: %w", err)
	}
	deadline := time.Now().Add(daemonReloadWait)
	for {
		after, pingErr := callDaemon(daemonMessage{Op: "ping"})
		if pingErr == nil && after.PID != before.PID {
			fmt.Printf("Restarted the Jara daemon on %s.\n", after.Version)
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the Jara daemon did not come back after its restart; see jara daemon status")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// daemonReloadBlockers stops idle sessions (clients that reconnect by
// themselves come back on the new binary) and names the ones still busy.
func daemonReloadBlockers() []string {
	release, err := lockLifecycle()
	if err != nil {
		return []string{err.Error()}
	}
	defer release()
	stopped, err := stopIdleChatDaemonsForUpdate()
	if err != nil {
		return []string{err.Error()}
	}
	var b updateBlockers
	if err = workspaceUpdateBlockers(&b); err != nil {
		return []string{err.Error()}
	}
	return append(b.status().Blockers, stopped.Blockers...)
}

func restartInstalledDaemonService() error {
	if runtime.GOOS == "darwin" {
		return runServiceTool("launchctl", "kickstart", "-k", "gui/"+strconv.Itoa(os.Getuid())+"/"+daemonLaunchLabel)
	}
	return runServiceTool("systemctl", "--user", "restart", daemonUnitName)
}

// ReloadDaemon is reloadDaemon for jara client update.
func ReloadDaemon() error { return reloadDaemon() }
