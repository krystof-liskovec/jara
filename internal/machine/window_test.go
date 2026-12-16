package machine

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
)

func TestAClientAndAPhoneWatchTheSameTurn(t *testing.T) {
	cpHome, dir := setup(t)
	startWorker(t, cpHome, "build-1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})

	// The client's link runs in this process, as in its Jara daemon.
	if _, err := Join(context.Background(), dir, inviteCode(t, cpHome, "client", "laptop"), "", false); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { _ = Run(ctx, dir, log.New(io.Discard, "", 0)) }()
	waitFor(t, "the client is linked", func() bool { return linked(t, cpHome, "laptop") })

	list, err := Workspaces(dir)
	if err != nil || len(list) != 1 || list[0].Name != "demo" || list[0].Machine != "" {
		t.Fatalf("workspaces: %+v %v", list, err)
	}
	laptop, err := Window(dir, "demo", true) // starts it on build-1
	if err != nil {
		t.Fatal(err)
	}
	defer laptop.Close()
	waitFor(t, "demo runs on build-1", func() bool {
		list, _ := Workspaces(dir)
		return len(list) == 1 && list[0].Machine == "build-1"
	})
	phone, err := controlplane.Window(cpHome, "demo", false)
	if err != nil {
		t.Fatal(err)
	}
	defer phone.Close()
	_ = phone.SetDeadline(time.Now().Add(15 * time.Second))
	phoneLines := bufio.NewScanner(phone)
	phoneLines.Buffer(make([]byte, 64<<10), 8<<20)
	if !phoneLines.Scan() || !strings.Contains(phoneLines.Text(), "jara/ready") {
		t.Fatalf("phone window: %q %v", phoneLines.Text(), phoneLines.Err())
	}

	windowTurn(t, laptop, startThread(t, laptop), "seen from the phone", false)
	for phoneLines.Scan() {
		var m struct {
			Method string `json:"method"`
			Params struct {
				Item struct {
					Text string `json:"text"`
				} `json:"item"`
			} `json:"params"`
		}
		_ = json.Unmarshal(phoneLines.Bytes(), &m)
		if m.Method == "item/completed" && m.Params.Item.Text == "codex: seen from the phone" {
			return
		}
	}
	t.Fatalf("the phone did not see the turn: %v", phoneLines.Err())
}

// startThread initializes a fresh window's session and starts a
// conversation, returning its id. It reads the window's jara/ready first.
func startThread(t *testing.T, conn interface {
	io.ReadWriter
	SetDeadline(time.Time) error
}) string {
	t.Helper()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	var line []byte
	read := func() map[string]any {
		line = line[:0]
		b := make([]byte, 1)
		for {
			if _, err := conn.Read(b); err != nil {
				t.Fatalf("window closed: %v", err)
			}
			if b[0] == '\n' {
				break
			}
			line = append(line, b[0])
		}
		var m map[string]any
		_ = json.Unmarshal(line, &m)
		return m
	}
	send := func(m any) {
		data, _ := json.Marshal(m)
		if _, err := conn.Write(append(data, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	if ready := read(); ready["method"] != "jara/ready" {
		t.Fatalf("first message: %v", ready)
	}
	send(map[string]any{"id": "i", "method": "initialize", "params": map[string]any{}})
	for m := read(); m["id"] != "i"; m = read() {
	}
	send(map[string]any{"method": "initialized"})
	send(map[string]any{"id": "t", "method": "thread/start", "params": map[string]any{}})
	for {
		m := read()
		if m["id"] == "t" {
			thread, _ := m["result"].(map[string]any)["thread"].(map[string]any)["id"].(string)
			return thread
		}
	}
}

// TestThePhoneChatsThroughTheControlPlane runs Jara's real chat interface
// as a phone key does: jara cp connect on the control plane.
func TestThePhoneChatsThroughTheControlPlane(t *testing.T) {
	cpHome, _ := setup(t)
	w := startWorker(t, cpHome, "build-1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	cmd := exec.Command(jaraBinary, "cp", "connect", "--home", cpHome, "demo")
	cmd.Env = append(os.Environ(), "JARA_CHAT_PLAIN=1", "HOME="+t.TempDir(), "JARA_DATA="+t.TempDir())
	var out syncBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	write, err := cmd.StdinPipe() // the terminal stays open after /detach
	if err != nil {
		t.Fatal(err)
	}
	defer write.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	waitFor(t, "the interface is ready", func() bool {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Session != ""
	})
	time.Sleep(time.Second) // let the interface settle before typing
	_, _ = io.WriteString(write, "hello from the phone\n")
	deadline := time.Now().Add(15 * time.Second)
	// The plain interface prints the agent's text from streamed deltas,
	// which the fake agent does not send; the control plane has the text.
	for !strings.Contains(out.String(), "[completed]") {
		if time.Now().After(deadline) {
			fake, _ := os.ReadFile(filepath.Join(w.home, "fake.log"))
			t.Fatalf("the answer is not shown:\n%s\nfake agent:\n%s", out.String(), fake)
		}
		time.Sleep(50 * time.Millisecond)
	}
	waitFor(t, "the answer reaches the control plane", func() bool {
		_, events := transcript(t, cpHome)
		return len(events) == 4 && strings.Contains(string(events[2].Data), "codex: hello from the phone")
	})
	_, _ = io.WriteString(write, "/detach\n")
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("the interface did not leave on /detach:\n%s", out.String())
	}
	if ws := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]; ws.Lease.State != "running" {
		t.Fatalf("detaching stopped the session: %+v", ws.Lease)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
}
