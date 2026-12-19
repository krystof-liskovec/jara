package jara

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"krystof.liskovec/jara/internal/termout"
)

const (
	daemonUnitName = "jara.service"
	daemonUsage    = "jara daemon install [--no-linger] | uninstall | reload | run"
)

// errDaemonUsage is how to run jara daemon.
var errDaemonUsage = termout.Usage(daemonUsage, "`jara status` shows whether it runs")

// daemonCommand is `jara daemon`: the per-user service that keeps a
// client's link to its control plane.
func daemonCommand(args []string) error {
	if len(args) == 0 {
		return errDaemonUsage
	}
	switch args[0] {
	case "run":
		if len(args) != 1 {
			return errDaemonUsage
		}
		return runDaemon()
	case "install":
		noLinger := len(args) == 2 && args[1] == "--no-linger"
		if len(args) > 2 || len(args) == 2 && !noLinger {
			return errDaemonUsage
		}
		return installDaemon(!noLinger)
	case "uninstall":
		if len(args) != 1 {
			return errDaemonUsage
		}
		return uninstallDaemon()
	case "reload":
		if len(args) != 1 {
			return errDaemonUsage
		}
		return reloadDaemon()
	}
	return errDaemonUsage
}

// daemonServiceFile is where the service definition is installed.
func daemonServiceFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(home, ".config")
	}
	return filepath.Join(config, "systemd", "user", daemonUnitName), nil
}

// daemonSystemdUnit stops only the daemon process first (KillMode=mixed):
// it then hands each session over itself before anything is killed.
func daemonSystemdUnit(executable string) string {
	return fmt.Sprintf(`[Unit]
Description=Jara client link

[Service]
Type=simple
ExecStart=%s daemon run
Restart=on-failure
RestartSec=5
KillMode=mixed
TimeoutStopSec=60

[Install]
WantedBy=default.target
`, systemdQuote(executable))
}

func systemdQuote(path string) string {
	if !strings.ContainsAny(path, " \t\"'\\") {
		return path
	}
	return strconv.Quote(path)
}

func installDaemon(linger bool) error {
	file, err := daemonServiceFile()
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, e := filepath.EvalSymlinks(executable); e == nil {
		executable = resolved
	}
	if err = os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		return err
	}
	if err = os.WriteFile(file, []byte(daemonSystemdUnit(executable)), 0644); err != nil {
		return err
	}
	if err = runServiceTool("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if err = runServiceTool("systemctl", "--user", "enable", "--now", daemonUnitName); err != nil {
		return err
	}
	out := termout.Stdout()
	out.Success("The Jara daemon runs now and keeps this client linked to its control plane")
	// A user service runs inside the user's service manager, which logind
	// starts at the first login and stops after the last logout unless the
	// user lingers. Lingering makes it a real background service: running
	// from boot, without a login, after logging out.
	state := lingering()
	if state == "no" && linger {
		if err = runServiceTool("loginctl", "enable-linger"); err != nil {
			out.Warn("Could not turn on lingering: %v", err)
			out.Hint("The daemon starts at your next login, not at boot, and stops when you log out of every session.")
			return nil
		}
		state = "yes"
	}
	switch state {
	case "yes":
		out.Hint("It starts at boot, without a login, and keeps running after you log out.")
	case "no":
		out.Hint("It starts at your next login, not at boot, and stops when you log out of every session (--no-linger).")
	}
	return nil
}

func uninstallDaemon() error {
	file, err := daemonServiceFile()
	if err != nil {
		return err
	}
	_ = exec.Command("systemctl", "--user", "disable", "--now", daemonUnitName).Run()
	if err = os.Remove(file); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	out := termout.Stdout()
	out.Success("Removed the Jara daemon")
	out.Hint("This client's running sessions were handed over to workers.")
	return nil
}

// UninstallDaemon stops and removes the client's link service when it is
// installed, as jara leave does.
func UninstallDaemon() error {
	file, err := daemonServiceFile()
	if err != nil {
		return err
	}
	if _, err = os.Stat(file); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return uninstallDaemon()
}

// InstallDaemon installs and starts the client's link service, as jara
// join does.
func InstallDaemon() error { return installDaemon(true) }

// DaemonStatus prints whether the client's link service runs, for jara
// status.
func DaemonStatus() { _ = daemonStatus() }

func daemonStatus() error {
	out := termout.Stdout()
	if answer, err := callDaemon(daemonMessage{Op: "ping"}); err == nil {
		out.Success("The Jara daemon %s is running (pid %d)", answer.Version, answer.PID)
	} else {
		out.Warn("The Jara daemon is not running, so this client has no link to its control plane")
	}
	if file, err := daemonServiceFile(); err == nil {
		if _, statErr := os.Stat(file); statErr == nil {
			out.Hint("Installed as " + file + ".")
		} else {
			out.Hint("Not installed; `jara daemon install` sets it up.")
		}
	}
	switch lingering() {
	case "yes":
		out.Hint("Lingering is on: it runs without a login and starts at boot.")
	case "no":
		out.Hint("Lingering is off: it stops when you log out of every session.")
	}
	return nil
}

// lingering reports systemd-logind's Linger setting for this user: yes, no,
// or "" when it cannot tell.
func lingering() string {
	account, err := user.Current()
	if err != nil {
		return ""
	}
	out, err := exec.Command("loginctl", "show-user", account.Username, "--property=Linger", "--value").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func runServiceTool(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
