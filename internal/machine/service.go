package machine

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"krystof.liskovec/jara/internal/fsutil"
)

// A worker on a host without Docker runs as a system service: a dedicated
// user, Jara at /usr/local/bin/jara, and a unit that runs the supervisor
// (jara worker run). Releases the control plane rolls out are installed in
// the user's machine folder, so the installed binary is never rewritten.
const (
	serviceUnitName    = "jara-worker.service"
	serviceDefaultUser = "jara-worker"
	serviceDefaultHome = "/var/lib/jara-worker"
	// servicePath leaves room for agent CLIs installed for the user only.
	servicePath = "%h/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
)

// userRE is what a service user's name may look like.
var userRE = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// The host the service is installed on; tests replace it.
var serviceHost = struct {
	unitDir, binary string
	root            func() bool
	run             func(name string, args ...string) error
	output          func(name string, args ...string) (string, error)
}{
	unitDir: "/etc/systemd/system",
	binary:  "/usr/local/bin/jara",
	root:    func() bool { return os.Geteuid() == 0 },
	run: func(name string, args ...string) error {
		cmd := exec.Command(name, args...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd.Run()
	},
	output: func(name string, args ...string) (string, error) {
		out, err := exec.Command(name, args...).CombinedOutput()
		return string(out), err
	},
}

const serviceUsage = `jara worker service: this host as a worker without Docker (as root)

  jara worker service install --code CODE [--name N] [--user U] [--replace]
        create user U (default jara-worker), install Jara at /usr/local/bin,
        join the control plane as U and start jara-worker.service
  jara worker service install           without --code: reinstall for a user
                                        that joined already
  jara worker service status            the unit, what the user joined, and the agents
  jara worker service uninstall [--user U]
        stop and remove the unit; U and its data stay. Revoke the machine on the
        control plane with jara cp machines revoke NAME
`

func serviceCommand(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Print(serviceUsage)
		return nil
	}
	f := flag.NewFlagSet("jara worker service "+args[0], flag.ContinueOnError)
	user := f.String("user", serviceDefaultUser, "the user the worker runs as")
	code := f.String("code", "", "an invite code from jara cp invite --worker")
	name := f.String("name", "", "this machine's name (default: the host name)")
	replace := f.Bool("replace", false, "leave the control plane the user joined before")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 || !userRE.MatchString(*user) {
		return fmt.Errorf("see jara worker service help")
	}
	if !serviceHost.root() {
		return fmt.Errorf("run jara worker service as root (sudo jara worker service %s)", args[0])
	}
	switch args[0] {
	case "install":
		return installService(*user, *code, *name, *replace)
	case "uninstall":
		return uninstallService()
	case "status":
		return serviceStatus(*user)
	}
	return fmt.Errorf("unknown command jara worker service %s; see jara worker service help", args[0])
}

func installService(user, code, name string, replace bool) error {
	if err := ensureServiceUser(user); err != nil {
		return err
	}
	if err := installServiceBinary(); err != nil {
		return err
	}
	as := func(args ...string) []string { return append([]string{"-u", user, "--", serviceHost.binary}, args...) }
	if code != "" {
		join := as("join", code)
		if name != "" {
			join = append(join, "--name", name)
		}
		if replace {
			join = append(join, "--replace")
		}
		if err := serviceHost.run("runuser", join...); err != nil {
			return fmt.Errorf("join the control plane as %s: %w", user, err)
		}
	} else if out, err := serviceHost.output("runuser", as("worker", "status")...); err != nil {
		return fmt.Errorf("%s has not joined a control plane; give --code CODE (from jara cp invite --worker)\n%s", user, strings.TrimSpace(out))
	}
	unit := filepath.Join(serviceHost.unitDir, serviceUnitName)
	if err := os.MkdirAll(serviceHost.unitDir, 0755); err != nil {
		return err
	}
	if err := fsutil.WritePrivateFile(unit, []byte(serviceUnit(serviceHost.binary, user))); err != nil {
		return err
	}
	if err := os.Chmod(unit, 0644); err != nil {
		return err
	}
	for _, step := range [][]string{{"daemon-reload"}, {"enable", serviceUnitName}, {"restart", serviceUnitName}} {
		if err := serviceHost.run("systemctl", step...); err != nil {
			return fmt.Errorf("systemctl %s: %w", strings.Join(step, " "), err)
		}
	}
	fmt.Printf("The worker runs as %s under %s; journalctl -u %s shows its log.\n", user, serviceUnitName, serviceUnitName)
	if missing := missingAgents(user); len(missing) > 0 {
		fmt.Printf("Not found for %s: %s. Install them on this host, on the PATH or in %s/.local/bin, for sessions to run.\n",
			user, strings.Join(missing, ", "), serviceHome(user))
	}
	return nil
}

// ensureServiceUser creates the worker's system user, unless it exists.
func ensureServiceUser(user string) error {
	if _, err := serviceHost.output("id", "-u", user); err == nil {
		return nil
	}
	home := serviceDefaultHome
	if user != serviceDefaultUser {
		home = "/var/lib/" + user
	}
	if err := serviceHost.run("useradd", "--system", "--create-home", "--home-dir", home,
		"--shell", "/usr/sbin/nologin", "--comment", "Jara worker", user); err != nil {
		return fmt.Errorf("create the user %s: %w", user, err)
	}
	return nil
}

// serviceHome is the user's home folder, as the system knows it.
func serviceHome(user string) string {
	out, err := serviceHost.output("getent", "passwd", user)
	if fields := strings.Split(strings.TrimSpace(out), ":"); err == nil && len(fields) >= 6 {
		return fields[5]
	}
	return "~" + user
}

// installServiceBinary copies this binary to the service's path, unless it
// is that file.
func installServiceBinary() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, e := filepath.EvalSymlinks(self); e == nil {
		self = resolved
	}
	if target, e := filepath.EvalSymlinks(serviceHost.binary); e == nil && target == self {
		return nil
	}
	in, err := os.Open(self)
	if err != nil {
		return err
	}
	defer in.Close()
	if err = os.MkdirAll(filepath.Dir(serviceHost.binary), 0755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(serviceHost.binary), ".jara-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = io.Copy(temp, in); err == nil {
		err = temp.Chmod(0755)
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), serviceHost.binary)
}

// serviceUnit runs the supervisor as user. A stop signals the supervisor
// only (KillMode=mixed): it drains the worker, whose sessions hand over
// before anything is killed.
func serviceUnit(binary, user string) string {
	return fmt.Sprintf(`[Unit]
Description=Jara worker
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
User=%s
ExecStart=%s worker run
Environment=PATH=%s
Restart=always
RestartSec=5
KillMode=mixed
TimeoutStopSec=60
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=full

[Install]
WantedBy=multi-user.target
`, user, binary, servicePath)
}

func uninstallService() error {
	unit := filepath.Join(serviceHost.unitDir, serviceUnitName)
	if _, err := os.Stat(unit); errors.Is(err, os.ErrNotExist) {
		fmt.Println("No worker service is installed.")
		return nil
	}
	if err := serviceHost.run("systemctl", "disable", "--now", serviceUnitName); err != nil {
		return fmt.Errorf("stop the worker: %w", err)
	}
	if err := os.Remove(unit); err != nil {
		return err
	}
	if err := serviceHost.run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	fmt.Println("Removed the worker service; its user and data stay. Revoke the machine with jara cp machines revoke NAME.")
	return nil
}

func serviceStatus(user string) error {
	state, _ := serviceHost.output("systemctl", "is-active", serviceUnitName)
	fmt.Printf("%s: %s\n", serviceUnitName, strings.TrimSpace(state))
	out, err := serviceHost.output("runuser", "-u", user, "--", serviceHost.binary, "worker", "status")
	fmt.Print(out)
	if err != nil && out == "" {
		fmt.Printf("%s has not joined a control plane.\n", user)
	}
	if missing := missingAgents(user); len(missing) > 0 {
		fmt.Printf("Not found for %s: %s\n", user, strings.Join(missing, ", "))
	}
	return nil
}

// missingAgents lists the agent CLIs the user's service PATH lacks.
func missingAgents(user string) []string {
	path := strings.ReplaceAll(servicePath, "%h", serviceHome(user))
	var missing []string
	for _, agent := range []string{"codex", "claude"} {
		if _, err := serviceHost.output("runuser", "-u", user, "--", "env", "PATH="+path, "sh", "-c", "command -v "+agent); err != nil {
			missing = append(missing, agent)
		}
	}
	return missing
}
