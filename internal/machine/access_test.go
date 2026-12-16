package machine

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/access"
	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/wire"
)

// echoServer answers each line with itself, on a loopback port.
func echoServer(t *testing.T) int {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); _, _ = io.Copy(conn, conn) }()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}

func roundTrip(t *testing.T, conn net.Conn, line string) {
	t.Helper()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	got, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || strings.TrimSpace(got) != line {
		t.Fatalf("forwarded %q, got %q, %v", line, got, err)
	}
}

func TestShellsAndForwardsReachWorkersThroughTheControlPlane(t *testing.T) {
	cpHome, _ := setup(t)
	startWorker(t, cpHome, "build-1", "SHELL=/bin/sh")
	laptop := startMachine(t, cpHome, "client", "laptop")
	port := echoServer(t)

	// A client forwards a worker's port, through its daemon and the CP.
	conn, err := dialAccess(laptop.dir, wire.ForwardHeader{Type: wire.StreamForward, Worker: "build-1", Port: port})
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, conn, "from the laptop")
	conn.Close()

	// The owner does the same on the CP's host.
	conn, err = controlplane.DialAccess(cpHome, wire.ForwardHeader{Type: wire.StreamForward, Worker: "build-1", Port: port})
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, conn, "from the owner")
	conn.Close()

	// A shell runs commands on the worker.
	conn, err = dialAccess(laptop.dir, wire.ShellHeader{Type: wire.StreamShell, Worker: "build-1", Rows: 24, Cols: 80, Term: "dumb"})
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	if err = access.Resize(conn, 40, 120); err != nil {
		t.Fatal(err)
	}
	if err = access.Input(conn, []byte("stty size; echo shell-$((6*7)); exit\n")); err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(conn)
	if !strings.Contains(string(out), "shell-42") || !strings.Contains(string(out), "40 120") {
		t.Fatalf("the shell printed %q", out)
	}
	conn.Close()

	// Only workers serve them, and a closed port is refused up front.
	if _, err = dialAccess(laptop.dir, wire.ShellHeader{Type: wire.StreamShell, Worker: "laptop"}); err == nil ||
		!strings.Contains(err.Error(), "workers only") {
		t.Fatalf("a shell on a client: %v", err)
	}
	if _, err = dialAccess(laptop.dir, wire.ForwardHeader{Type: wire.StreamForward, Worker: "build-1", Port: 1}); err == nil ||
		!strings.Contains(err.Error(), "nothing answers on port 1") {
		t.Fatalf("a closed port: %v", err)
	}

	audited := map[string]int{}
	for _, e := range admin(t, cpHome, controlplane.AdminRequest{Command: "audit"}).Audit {
		audited[e.Action]++
	}
	if audited["forward.open"] != 3 || audited["shell.open"] != 1 {
		t.Fatalf("audit: %v", audited)
	}
}
