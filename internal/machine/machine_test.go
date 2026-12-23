package machine

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/agentfake"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/sshkey"
	"krystof.liskovec/jara/internal/testenv"
	"krystof.liskovec/jara/internal/wire"
)

var (
	jaraBinary string
	jaraCP     string // jaraBinary started as jara-cp: the control plane's commands
)

func TestMain(m *testing.M) {
	agentfake.ServeIfRequested() // as `codex app-server` for the worker's sessions
	dir, err := os.MkdirTemp("", "jara-machine-test")
	if err != nil {
		panic(err)
	}
	jaraBinary = filepath.Join(dir, "jara")
	build := exec.Command("go", "build", "-o", jaraBinary, "krystof.liskovec/jara/cmd/jara")
	build.Stderr = os.Stderr
	if err = build.Run(); err != nil {
		panic(err)
	}
	jaraCP = filepath.Join(dir, "jara-cp")
	if err = os.Symlink("jara", jaraCP); err != nil {
		panic(err)
	}
	// After the build, which needs the user's Go caches: from here on
	// nothing in this process or the machines it starts reaches the user's
	// real Jara, Codex or Claude Code data.
	isolated := testenv.Isolate()
	_ = os.Setenv(testRunEnv, dir) // all it starts inherits it
	code := m.Run()
	killFakeAgents(dir)
	os.RemoveAll(dir)
	isolated()
	os.Exit(code)
}

// testRunEnv marks what one run of this binary started: another run of the
// same binary may be going on beside it.
const testRunEnv = "JARA_TEST_RUN"

// killFakeAgents ends the fake agents (this binary as Codex) of run: one
// whose daemon ended as a test cleaned up can outlive it.
func killFakeAgents(run string) {
	self, _ := os.Executable()
	processes, _ := filepath.Glob("/proc/[0-9]*")
	for _, dir := range processes {
		args, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
		env, _ := os.ReadFile(filepath.Join(dir, "environ"))
		if strings.HasPrefix(string(args), self+"\x00app-server\x00") && strings.Contains("\x00"+string(env), "\x00"+testRunEnv+"="+run+"\x00") {
			if pid, err := strconv.Atoi(filepath.Base(dir)); err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	}
}

// A run that ends beside this one must leave this one's agents alone.
func TestARunEndsOnlyItsOwnAgents(t *testing.T) {
	start := func(run string) (exited chan struct{}) {
		agent := exec.Command(must(os.Executable()), "app-server", "--listen", "stdio://")
		agent.Env = append(os.Environ(), "JARA_FAKE_AGENT=1", "JARA_FAKE_LOG="+filepath.Join(t.TempDir(), "log"), testRunEnv+"="+run)
		in, out := must(agent.StdinPipe()), must(agent.StdoutPipe())
		if err := agent.Start(); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(in, `{"id":1,"method":"initialize"}`+"\n")
		_, _ = out.Read(make([]byte, 1)) // it runs
		exited = make(chan struct{})
		go func() { _ = agent.Wait(); close(exited) }()
		t.Cleanup(func() { _ = agent.Process.Kill(); <-exited })
		return exited
	}
	one, other := t.TempDir(), t.TempDir()
	ended, stays := start(one), start(other)
	killFakeAgents(one)
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the run's own agent lives on")
	}
	select {
	case <-stays:
		t.Fatal("another run's agent was ended")
	case <-time.After(300 * time.Millisecond):
	}
}

// fakeSSH stands in for ssh and sshd: it runs the forced command the
// control plane would give the key, chosen by the remote command, on the
// control plane at JARA_TEST_CP, or at the home its route-HOST file names
// for another host (startCP).
const fakeSSH = `#!/bin/sh
host=; prev=; for a; do [ "$prev" = -- ] && host=$a; prev=$a; done
cp=$JARA_TEST_CP
[ -f "$JARA_TEST_CP/route-$host" ] && cp=$(cat "$JARA_TEST_CP/route-$host")
for last; do :; done
case "$last" in
"jara _join") exec "$JARA_TEST_BIN" _join --home "$cp" --invite "$JARA_TEST_INVITE" ;;
"jara _link") key=; prev=; for a; do [ "$prev" = -i ] && key=$a; prev=$a; done
	id=$(sed -n 's/.*"machine_id": *"\([^"]*\)".*/\1/p' "$(dirname "$key")/config.json")
	if [ -f "$cp/down" ] || [ -f "$cp/down-$id" ]; then
		echo "ssh: connect to host $host: Connection refused" >&2; exit 255
	fi
	exec "$JARA_TEST_BIN" _link --home "$cp" --machine "$id" ;;
esac
exit 1
`

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// offlineAfter is when the test control plane counts a silent machine
// offline; a test sets it before setup.
var offlineAfter = 3 * time.Second

// stopCP stops the control plane setup started.
var stopCP func()

func setup(t *testing.T) (cpHome, machineDir string) {
	t.Helper()
	cpHome, err := os.MkdirTemp("", "jcp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(cpHome) })
	bin := t.TempDir()
	if err = os.WriteFile(filepath.Join(bin, "ssh"), []byte(fakeSSH), 0700); err != nil {
		t.Fatal(err)
	}
	keyDir := t.TempDir()
	hostKey, _ := sshkey.Generate()
	_ = os.WriteFile(filepath.Join(keyDir, "host.pub"), []byte(sshkey.Public(hostKey)), 0600)
	t.Setenv("JARA_HOST_KEY_FILES", filepath.Join(keyDir, "*.pub"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("JARA_TEST_BIN", jaraBinary)
	t.Setenv("JARA_TEST_CP", cpHome)
	oldBeat, oldOffline, oldFirst, oldMax := controlplane.HeartbeatInterval, controlplane.OfflineAfter, backoffFirst, backoffMax
	controlplane.HeartbeatInterval, controlplane.OfflineAfter = time.Second, offlineAfter
	backoffFirst, backoffMax = 50*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() {
		controlplane.HeartbeatInterval, controlplane.OfflineAfter, backoffFirst, backoffMax = oldBeat, oldOffline, oldFirst, oldMax
	})
	stopCP = runCP(t, cpHome, "cp.test:2222")
	return cpHome, t.TempDir()
}

// startCP runs another control plane, at address; machines reach it
// through the first one's fake ssh (setup's cpHome).
func startCP(t *testing.T, cpHome, address string) string {
	t.Helper()
	home, err := os.MkdirTemp("", "jcp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	host, _, _ := wire.SplitAddress(address)
	if err = os.WriteFile(filepath.Join(cpHome, "route-"+host), []byte(home), 0600); err != nil {
		t.Fatal(err)
	}
	serveCP(t, home, address)
	return home
}

// serveCP runs the control plane in home until the test ends.
func serveCP(t *testing.T, home, address string) {
	t.Helper()
	runCP(t, home, address)
}

// runCP is serveCP for a control plane the test stops, to start another.
func runCP(t *testing.T, home, address string) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var cpLog io.Writer = io.Discard
	if os.Getenv("JARA_TEST_CP_LOG") == "1" { // to debug a test
		cpLog = os.Stderr
	}
	go func() { done <- controlplane.Serve(ctx, home, log.New(cpLog, "cp "+address+": ", 0)) }()
	var once sync.Once
	stop = func() { once.Do(func() { cancel(); <-done }) }
	t.Cleanup(stop)
	for range 100 {
		if _, err := os.Stat(controlplane.SocketPath(home)); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := controlplane.Admin(home, controlplane.AdminRequest{Command: "config-set", Key: "address", Value: address}); err != nil {
		t.Fatal(err)
	}
	return stop
}

func inviteCode(t *testing.T, cpHome, role, name string) string {
	t.Helper()
	a, err := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "invite", Role: role, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	code, _ := wire.DecodeInvite(a.Code)
	t.Setenv("JARA_TEST_INVITE", wire.InviteID(sshkey.Public(code.Key())))
	return a.Code
}

func linked(t *testing.T, cpHome, name string) bool {
	t.Helper()
	a, err := controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "machines"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range a.Machines {
		if m.Name == name {
			return m.Linked
		}
	}
	return false
}

func waitFor(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting until %s", what)
}

func TestJoinRunReconnectAndRevoke(t *testing.T) {
	cpHome, dir := setup(t)
	ctx := context.Background()
	c, err := Join(ctx, dir, inviteCode(t, cpHome, "worker", "build-1"), "", false)
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "build-1" || c.Role != "worker" || c.User == "" {
		t.Fatalf("config: %+v", c)
	}
	if _, err = Join(ctx, dir, inviteCode(t, cpHome, "worker", ""), "", false); err == nil || !strings.Contains(err.Error(), "already joined") {
		t.Fatalf("joined twice: %v", err)
	}
	if err = os.WriteFile(filepath.Join(cpHome, "machine"), []byte(c.MachineID), 0600); err != nil {
		t.Fatal(err)
	}
	var logs syncBuffer
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	result := make(chan error, 1)
	go func() { result <- Run(runCtx, dir, log.New(&logs, "", 0)) }()
	waitFor(t, "the worker is linked", func() bool { return linked(t, cpHome, "build-1") })

	// The control plane becomes unreachable; the link comes back by itself.
	_ = os.WriteFile(filepath.Join(cpHome, "down"), nil, 0600)
	if err = exec.Command("pkill", "-f", "_link --home "+cpHome).Run(); err != nil {
		t.Fatalf("drop the connection: %v", err)
	}
	waitFor(t, "the link drops", func() bool { return !linked(t, cpHome, "build-1") })
	waitFor(t, "the worker retries", func() bool { return strings.Contains(logs.String(), "Connection refused") })
	_ = os.Remove(filepath.Join(cpHome, "down"))
	waitFor(t, "the worker relinks", func() bool { return linked(t, cpHome, "build-1") })

	if _, err = controlplane.Admin(cpHome, controlplane.AdminRequest{Command: "revoke", Target: "build-1"}); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-result:
		if !errors.Is(err, ErrRevoked) {
			t.Fatalf("run ended with %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("the worker kept running after revocation; log:\n%s", logs.String())
	}
	if _, err = Load(dir); !errors.Is(err, ErrNotJoined) {
		t.Fatalf("a revoked machine kept its configuration: %v", err)
	}
}

func TestJoinRefusesAUsedCode(t *testing.T) {
	cpHome, dir := setup(t)
	code := inviteCode(t, cpHome, "client", "laptop")
	if _, err := Join(context.Background(), dir, code, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := Join(context.Background(), t.TempDir(), code, "", false); err == nil {
		t.Fatal("a used code worked again")
	}
}
