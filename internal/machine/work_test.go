package machine

import (
	"bufio"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
)

func TestAScheduledPromptRunsAfterItsWorkerDies(t *testing.T) {
	cpHome, _ := setup(t)
	one := startWorker(t, cpHome, "build-1", "JARA_FAKE_ROLLOUTS=1")
	startWorker(t, cpHome, "build-2", "JARA_FAKE_ROLLOUTS=1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	ws := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", On: "build-1", Prompt: "first"}).Workspaces[0]
	waitFor(t, "the first turn is stored", func() bool {
		_, events := transcript(t, cpHome)
		return len(events) == 4
	})
	conversation, _ := transcript(t, cpHome)

	// A window on build-1 schedules a prompt for later.
	conn, err := net.Dial("unix", filepath.Join(one.data, "chat", ws.ID+".sock"))
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	lines := bufio.NewScanner(conn)
	lines.Buffer(make([]byte, 64<<10), 8<<20)
	send := func(m any) {
		data, _ := json.Marshal(m)
		_, _ = conn.Write(append(data, '\n'))
	}
	waitID := func(id string) map[string]any {
		for lines.Scan() {
			var m map[string]any
			if json.Unmarshal(lines.Bytes(), &m) == nil && m["id"] == id {
				return m
			}
		}
		t.Fatalf("no answer to %s: %v", id, lines.Err())
		return nil
	}
	send(map[string]any{"id": "r", "method": "thread/resume", "params": map[string]any{"threadId": conversation.ID}})
	if answer := waitID("r"); answer["error"] != nil {
		t.Fatalf("resume: %v", answer["error"])
	}
	send(map[string]any{"id": "s", "method": "jara/schedule/create", "params": map[string]any{"threadId": conversation.ID,
		"prompt": "later please", "runAt": time.Now().Add(8 * time.Second)}})
	if answer := waitID("s"); answer["error"] != nil {
		t.Fatalf("schedule: %v", answer["error"])
	}
	conn.Close()
	waitFor(t, "the control plane knows the prompt waits", func() bool {
		return admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0].Pending == 1
	})

	one.kill()
	killSessionDaemons(one.data)
	waitFor(t, "the waiting work moves to build-2", func() bool {
		w := admin(t, cpHome, controlplane.AdminRequest{Command: "workspaces"}).Workspaces[0]
		return w.Machine == "build-2" && w.Lease.State == "running"
	})
	waitFor(t, "the scheduled prompt runs on build-2", func() bool {
		_, events := transcript(t, cpHome)
		for _, e := range events {
			if e.Epoch == 2 && strings.Contains(string(e.Data), "codex: later please") {
				return true
			}
		}
		return false
	})
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
}
