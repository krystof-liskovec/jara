package machine

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/cpstore"
)

// transcript reads a conversation's events from the control plane.
func transcript(t *testing.T, cpHome string) (cpstore.Conversation, []cpstore.Event) {
	t.Helper()
	list := admin(t, cpHome, controlplane.AdminRequest{Command: "conversations"}).Conversations
	if len(list) != 1 {
		return cpstore.Conversation{}, nil
	}
	a := admin(t, cpHome, controlplane.AdminRequest{Command: "events", Target: list[0].ID})
	return list[0], a.Events
}

func kinds(events []cpstore.Event) string {
	var out []string
	for _, e := range events {
		out = append(out, e.Kind)
	}
	return strings.Join(out, ",")
}

// localTurn runs a turn straight on the worker's session daemon socket, as a
// window on the worker itself would, while the control plane is away.
func localTurn(t *testing.T, w *worker, workspace, thread, prompt string) {
	t.Helper()
	conn, err := net.Dial("unix", filepath.Join(w.data, "chat", workspace+".sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	windowTurn(t, conn, thread, prompt, true)
}

// windowTurn runs a turn on a window connection, in conversation thread.
// greeted says whether jara/ready is still to be read.
func windowTurn(t *testing.T, conn net.Conn, thread, prompt string, greeted bool) {
	t.Helper()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	lines := bufio.NewScanner(conn)
	lines.Buffer(make([]byte, 64<<10), 8<<20)
	next := func() map[string]any {
		if !lines.Scan() {
			t.Fatalf("the session closed: %v", lines.Err())
		}
		var m map[string]any
		_ = json.Unmarshal(lines.Bytes(), &m)
		return m
	}
	send := func(m any) {
		data, _ := json.Marshal(m)
		if _, err := conn.Write(append(data, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	if greeted {
		if ready := next(); ready["method"] != "jara/ready" {
			t.Fatalf("first message: %v", ready)
		}
	}
	send(map[string]any{"id": "r", "method": "thread/resume", "params": map[string]any{"threadId": thread}})
	for m := next(); m["id"] != "r"; m = next() {
	}
	send(map[string]any{"id": "u", "method": "turn/start", "params": map[string]any{"threadId": thread,
		"input": []any{map[string]any{"type": "text", "text": prompt}}}})
	for m := next(); m["method"] != "turn/completed"; m = next() {
	}
}

func TestTurnsReachTheControlPlaneAndSurviveTheLink(t *testing.T) {
	cpHome, _ := setup(t)
	w := startWorker(t, cpHome, "build-1")
	admin(t, cpHome, controlplane.AdminRequest{Command: "workspace-add", Name: "demo", Origin: originRepo(t)})
	a := admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "demo", Prompt: "hello there"})
	workspace := a.Workspaces[0].ID
	waitFor(t, "the turn reaches the control plane", func() bool {
		_, events := transcript(t, cpHome)
		return kinds(events) == "user.message,turn.started,item.completed,turn.completed"
	})
	c, events := transcript(t, cpHome)
	if c.Title != "hello there" || c.Workspace != workspace || events[0].Epoch != 1 {
		t.Fatalf("conversation: %+v, first event %+v", c, events[0])
	}

	// The control plane goes away; a turn on the worker is journaled and
	// arrives once the link is back.
	_ = os.WriteFile(filepath.Join(cpHome, "down"), nil, 0600)
	_ = exec.Command("pkill", "-f", "_link --home "+cpHome).Run()
	waitFor(t, "the link drops", func() bool { return !linked(t, cpHome, "build-1") })
	localTurn(t, w, workspace, c.ID, "while you were away")
	_ = os.Remove(filepath.Join(cpHome, "down"))
	waitFor(t, "the journaled turn arrives", func() bool {
		_, events := transcript(t, cpHome)
		return len(events) == 8
	})
	_, events = transcript(t, cpHome)
	for i, e := range events {
		if e.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d", i, e.Seq)
		}
	}

	// With the worker gone the conversation is still readable.
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "demo"})
	w.kill()
	var printed strings.Builder
	cmd := exec.Command(jaraBinary, "cp", "conversations", "show", c.ID)
	cmd.Env = append(os.Environ(), "JARA_CP_HOME="+cpHome)
	cmd.Stdout = &printed
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"> hello there", "codex: hello there", "> while you were away", "codex: while you were away"} {
		if !strings.Contains(printed.String(), want) {
			t.Fatalf("transcript lacks %q:\n%s", want, printed.String())
		}
	}
}
