package controlplane

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/sshkey"
	"krystof.liskovec/jara/internal/wire"
)

// startServer runs a control plane in a short temporary directory (Unix
// socket paths are limited to about 100 bytes).
func startServer(t *testing.T) string {
	t.Helper()
	home, err := os.MkdirTemp("", "jcp")
	if err != nil {
		t.Fatal(err)
	}
	keyDir := t.TempDir()
	hostKey, _ := sshkey.Generate()
	if err = os.WriteFile(filepath.Join(keyDir, "ssh_host_ed25519_key.pub"), []byte(sshkey.Public(hostKey)+" host\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARA_HOST_KEY_FILES", filepath.Join(keyDir, "*.pub"))
	oldBeat, oldOffline := HeartbeatInterval, OfflineAfter
	HeartbeatInterval, OfflineAfter = 100*time.Millisecond, 600*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, home, log.New(io.Discard, "", 0)) }()
	t.Cleanup(func() {
		cancel()
		<-done
		HeartbeatInterval, OfflineAfter = oldBeat, oldOffline
		os.RemoveAll(home)
	})
	for range 100 {
		if _, err := os.Stat(SocketPath(home)); err == nil {
			return home
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the control plane did not start")
	return ""
}

func invite(t *testing.T, home, role, name string) wire.Invite {
	t.Helper()
	if _, err := Admin(home, AdminRequest{Command: "config-set", Key: "address", Value: "cp.test:2222"}); err != nil {
		t.Fatal(err)
	}
	a, err := Admin(home, AdminRequest{Command: "invite", Role: role, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	code, err := wire.DecodeInvite(a.Code)
	if err != nil {
		t.Fatal(err)
	}
	if code.Addresses[0] != "cp.test:2222" || len(code.HostKeys) != 1 || code.Role != role {
		t.Fatalf("code: %+v", code)
	}
	return code
}

// join redeems an invitation the way `jara _join` relays it.
func join(t *testing.T, home string, code wire.Invite, name string) JoinAnswer {
	t.Helper()
	key, _ := sshkey.Generate()
	conn, err := dial(home, request{Op: "join", Invite: wire.InviteID(sshkey.Public(code.Key()))})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = wire.WriteJSONLine(conn, cpstore.JoinRequest{Name: name, PublicKey: sshkey.Public(key) + " comment", OS: "linux", Arch: "amd64"})
	var answer JoinAnswer
	if err = json.NewDecoder(conn).Decode(&answer); err != nil {
		t.Fatal(err)
	}
	return answer
}

// linkUp opens a link for machine the way `jara _link` relays it.
func linkUp(t *testing.T, home, machineID, role string) (*wire.Session, *wire.Conn, chan struct{}, error) {
	t.Helper()
	conn, err := dial(home, request{Op: "link", Machine: machineID})
	if err != nil {
		t.Fatal(err)
	}
	session, err := wire.Client(conn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	stream, err := session.Open(wire.ControlHeader{Type: wire.StreamControl})
	if err != nil {
		return session, nil, nil, err
	}
	revoked := make(chan struct{})
	control := wire.NewConn(stream, func(_ context.Context, method string, _ json.RawMessage, _ bool) (any, error) {
		if method == wire.MethodRevoked {
			close(revoked)
		}
		return nil, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var welcome wire.Welcome
	err = control.Call(ctx, wire.MethodHello, wire.Hello{LinkVersions: [2]int{1, 1},
		Machine: wire.MachineInfo{Name: "x", Role: role, OS: "linux", Arch: "amd64"}, JaraVersion: "test"}, &welcome)
	if err == nil && welcome.MachineID != machineID {
		t.Fatalf("welcome for %q", welcome.MachineID)
	}
	return session, control, revoked, err
}

func machineState(t *testing.T, home, name string) MachineStatus {
	t.Helper()
	a, err := Admin(home, AdminRequest{Command: "machines"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range a.Machines {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("no machine %s in %+v", name, a.Machines)
	return MachineStatus{}
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for range 100 {
		if check() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timed out waiting until %s", what)
}

func TestJoinLinkHeartbeatAndOffline(t *testing.T) {
	home := startServer(t)
	code := invite(t, home, "worker", "build")
	answer := join(t, home, code, "ignored")
	if answer.Error != "" || answer.Name != "build" || answer.Role != "worker" {
		t.Fatalf("join: %+v", answer)
	}
	if again := join(t, home, code, "again"); again.Error == "" {
		t.Fatal("an invite code worked twice")
	}
	session, control, _, err := linkUp(t, home, answer.MachineID, "worker")
	if err != nil {
		t.Fatal(err)
	}
	if m := machineState(t, home, "build"); !m.Linked || m.State != "online" || m.JaraVersion != "test" {
		t.Fatalf("after hello: %+v", m)
	}
	for range 10 { // heartbeats keep it online past OfflineAfter
		time.Sleep(100 * time.Millisecond)
		if err = control.Notify(wire.MethodHeartbeat, wire.Heartbeat{}); err != nil {
			t.Fatal(err)
		}
	}
	if !machineState(t, home, "build").Linked {
		t.Fatal("went offline despite heartbeats")
	}
	// Silence: the control plane ends the link and records it offline.
	eventually(t, "the silent machine is offline", func() bool { return machineState(t, home, "build").State == "offline" })
	select {
	case <-session.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the control plane did not close a silent link")
	}
}

func TestRoleMismatchAndRevocation(t *testing.T) {
	home := startServer(t)
	answer := join(t, home, invite(t, home, "client", "laptop"), "laptop")
	if _, _, _, err := linkUp(t, home, answer.MachineID, "worker"); wire.ReasonOf(err) != wire.ReasonNotPermitted {
		t.Fatalf("a client linked as a worker: %v", err)
	}
	_, _, revoked, err := linkUp(t, home, answer.MachineID, "client")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Admin(home, AdminRequest{Command: "revoke", Target: "laptop"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-revoked:
	case <-time.After(3 * time.Second):
		t.Fatal("the machine was not told it is revoked")
	}
	if _, _, _, err = linkUp(t, home, answer.MachineID, "client"); wire.ReasonOf(err) != wire.ReasonRevoked {
		t.Fatalf("a revoked machine linked: %v", err)
	}
	if m := machineState(t, home, "laptop"); m.RevokedAt == 0 || m.Linked {
		t.Fatalf("after revoke: %+v", m)
	}
}

func TestAuthorizedKeysRestrictEveryMachineKey(t *testing.T) {
	home := startServer(t)
	worker := join(t, home, invite(t, home, "worker", "build"), "")
	pending := invite(t, home, "client", "laptop")
	phone, _ := sshkey.Generate()
	if _, err := Admin(home, AdminRequest{Command: "key-add", Key: sshkey.Public(phone), Name: "phone", Role: "connect-only"}); err != nil {
		t.Fatal(err)
	}
	conn, err := dial(home, request{Op: "keys"})
	if err != nil {
		t.Fatal(err)
	}
	_ = wire.WriteJSONLine(conn, "/usr/local/bin/jara")
	data, _ := io.ReadAll(conn)
	conn.Close()
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 3 {
		t.Fatalf("keys:\n%s", data)
	}
	for _, line := range lines {
		if !strings.HasPrefix(line, "restrict,") {
			t.Fatalf("unrestricted key: %s", line)
		}
	}
	if !strings.Contains(string(data), `command="/usr/local/bin/jara _link --home `+home+` --machine `+worker.MachineID+`"`) {
		t.Fatalf("worker key:\n%s", data)
	}
	if !strings.Contains(string(data), `_join --home `+home+` --invite `+wire.InviteID(sshkey.Public(pending.Key()))) ||
		!strings.Contains(string(data), "expiry-time=") {
		t.Fatalf("invitation key:\n%s", data)
	}
	if !strings.Contains(string(data), `restrict,pty,command="/usr/local/bin/jara cp connect --home `+home+`" `+sshkey.Public(phone)) {
		t.Fatalf("phone key:\n%s", data)
	}
}

func TestInviteNeedsAnAddressAndARole(t *testing.T) {
	home := startServer(t)
	if _, err := Admin(home, AdminRequest{Command: "invite", Role: "worker"}); err == nil || !strings.Contains(err.Error(), "address") {
		t.Fatalf("invite without an address: %v", err)
	}
	if _, err := Admin(home, AdminRequest{Command: "config-set", Key: "address", Value: "cp.test:2222"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Admin(home, AdminRequest{Command: "invite", Role: "admin"}); err == nil {
		t.Fatal("invited an unknown role")
	}
	if _, err := Admin(home, AdminRequest{Command: "invite", Role: "worker", TTL: 7200}); err == nil {
		t.Fatal("invitation longer than an hour")
	}
}
