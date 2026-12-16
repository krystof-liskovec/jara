package machine

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeServiceHost records what the service commands run; users lists the
// users that exist and joined those that joined a control plane.
type fakeServiceHost struct {
	commands []string
	users    map[string]bool
	joined   map[string]bool
	agents   map[string]bool
}

func useFakeServiceHost(t *testing.T) (*fakeServiceHost, string) {
	t.Helper()
	saved := serviceHost
	t.Cleanup(func() { serviceHost = saved })
	dir := t.TempDir()
	h := &fakeServiceHost{users: map[string]bool{}, joined: map[string]bool{}, agents: map[string]bool{"codex": true}}
	serviceHost.unitDir = filepath.Join(dir, "systemd")
	serviceHost.binary = filepath.Join(dir, "bin", "jara")
	serviceHost.root = func() bool { return true }
	serviceHost.run = func(name string, args ...string) error {
		h.commands = append(h.commands, name+" "+strings.Join(args, " "))
		switch {
		case name == "useradd":
			h.users[args[len(args)-1]] = true
		case name == "runuser" && len(args) > 4 && args[4] == "join":
			h.joined[args[1]] = true
		}
		return nil
	}
	serviceHost.output = func(name string, args ...string) (string, error) {
		joinedArgs := strings.Join(args, " ")
		switch {
		case name == "id" && h.users[args[len(args)-1]]:
			return "999\n", nil
		case name == "getent" && h.users[args[len(args)-1]]:
			return args[len(args)-1] + ":x:999:999::/var/lib/" + args[len(args)-1] + ":/usr/sbin/nologin\n", nil
		case name == "runuser" && strings.HasSuffix(joinedArgs, "worker status") && h.joined[args[1]]:
			return "Machine gpu-1 (worker)\n", nil
		case name == "runuser" && strings.Contains(joinedArgs, "command -v "):
			if agent := joinedArgs[strings.LastIndex(joinedArgs, " ")+1:]; h.agents[agent] {
				return "/usr/bin/" + agent + "\n", nil
			}
		case name == "systemctl":
			return "active\n", nil
		}
		return "", errors.New("exit status 1")
	}
	return h, dir
}

func TestWorkerServiceInstall(t *testing.T) {
	h, _ := useFakeServiceHost(t)
	if err := serviceCommand([]string{"install", "--code", "jara2.CODE", "--name", "gpu-1"}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"useradd --system --create-home --home-dir /var/lib/jara-worker --shell /usr/sbin/nologin --comment Jara worker jara-worker",
		"runuser -u jara-worker -- " + serviceHost.binary + " join jara2.CODE --name gpu-1",
		"systemctl daemon-reload", "systemctl enable jara-worker.service", "systemctl restart jara-worker.service",
	}
	if strings.Join(h.commands, "\n") != strings.Join(want, "\n") {
		t.Fatalf("commands:\n%s", strings.Join(h.commands, "\n"))
	}
	self, _ := os.ReadFile(must(os.Executable()))
	if installed, err := os.ReadFile(serviceHost.binary); err != nil || len(installed) != len(self) {
		t.Fatalf("binary not installed: %v", err)
	}
	if info, _ := os.Stat(serviceHost.binary); info.Mode().Perm() != 0755 {
		t.Fatalf("binary mode %v", info.Mode())
	}
	unitPath := filepath.Join(serviceHost.unitDir, serviceUnitName)
	unit := readText(t, unitPath)
	for _, line := range []string{"User=jara-worker", "ExecStart=" + serviceHost.binary + " worker run", "KillMode=mixed", "TimeoutStopSec=60", "WantedBy=multi-user.target"} {
		if !strings.Contains(unit, line+"\n") {
			t.Fatalf("unit lacks %s:\n%s", line, unit)
		}
	}
	if info, _ := os.Stat(unitPath); info.Mode().Perm() != 0644 {
		t.Fatalf("unit mode %v", info.Mode())
	}
	// systemd itself reads the unit, where it is available.
	if analyze, err := exec.LookPath("systemd-analyze"); err == nil {
		check := filepath.Join(t.TempDir(), serviceUnitName)
		_ = os.WriteFile(check, []byte(strings.Replace(unit, "User=jara-worker", "User=root", 1)), 0644)
		if out, err := exec.Command(analyze, "verify", "--man=no", check).CombinedOutput(); err != nil &&
			!strings.Contains(string(out), "Failed to") { // no system bus in a sandbox
			t.Fatalf("systemd-analyze verify: %v\n%s", err, out)
		} else if strings.Contains(string(out), serviceUnitName+":") {
			t.Fatalf("systemd-analyze warns:\n%s", out)
		}
	}

	// Again without a code: the user exists and joined, so only the unit.
	h.commands = nil
	if err := serviceCommand([]string{"install"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(h.commands, "\n"), "useradd") || strings.Contains(strings.Join(h.commands, "\n"), " join ") {
		t.Fatalf("reinstall:\n%s", strings.Join(h.commands, "\n"))
	}

	h.commands = nil
	if err := serviceCommand([]string{"uninstall"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unitPath); !os.IsNotExist(err) {
		t.Fatal("the unit stayed")
	}
	if h.commands[0] != "systemctl disable --now jara-worker.service" {
		t.Fatalf("uninstall: %v", h.commands)
	}
}

func TestWorkerServiceRefusals(t *testing.T) {
	_, _ = useFakeServiceHost(t)
	if err := serviceCommand([]string{"install"}); err == nil || !strings.Contains(err.Error(), "give --code") {
		t.Fatalf("a user that never joined: %v", err)
	}
	if err := serviceCommand([]string{"install", "--user", "Root;x", "--code", "c"}); err == nil {
		t.Fatal("an odd user name was accepted")
	}
	serviceHost.root = func() bool { return false }
	if err := serviceCommand([]string{"install", "--code", "c"}); err == nil || !strings.Contains(err.Error(), "as root") {
		t.Fatalf("not root: %v", err)
	}
}

func TestWorkerServiceNamesMissingAgents(t *testing.T) {
	h, _ := useFakeServiceHost(t)
	h.users["jara-worker"] = true
	if got := missingAgents("jara-worker"); strings.Join(got, ",") != "claude" {
		t.Fatalf("missing %v", got)
	}
	var seen string
	saved := serviceHost.output
	serviceHost.output = func(name string, args ...string) (string, error) {
		seen += strings.Join(args, " ") + "\n"
		return saved(name, args...)
	}
	missingAgents("jara-worker")
	if !strings.Contains(seen, "PATH=/var/lib/jara-worker/.local/bin:") {
		t.Fatalf("the user's own bin folder is not searched:\n%s", seen)
	}
}
