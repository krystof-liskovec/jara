package machine

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"krystof.liskovec/jara/internal/controlplane"
	"krystof.liskovec/jara/internal/wire"
)

// The agent of a session on the laptop sees the PC's clone and brings its
// uncommitted work, through its machine; a machine that does not run the
// workspace is told nothing.
func TestASessionsAgentTakesUpWorkFromAnotherClone(t *testing.T) {
	cpHome, _ := setup(t)
	laptop, onLaptop := laptopWithFolder(t, cpHome)
	pc := startMachine(t, cpHome, "client", "pc", "JARA_FAKE_ROLLOUTS=1")
	t.Setenv("JARA_MACHINE_HOME", pc.dir)
	clone := filepath.Join(t.TempDir(), "project")
	gitIn(t, filepath.Dir(clone), "clone", "-q", gitIn(t, onLaptop.Path, "remote", "get-url", "origin"), clone)
	if err := os.WriteFile(filepath.Join(clone, "draft.txt"), []byte("from the pc\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(pc.dir, AddOptions{Path: clone}); err != nil {
		t.Fatal(err)
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "open", Target: "project", On: "laptop", Prompt: "hello"})

	starts := fakeLogEntries(t, filepath.Join(laptop.home, "fake.log"), "codex-start")
	binary, env := jaraMCPServerOf(t, starts[len(starts)-1])
	server := exec.Command(binary, "_mcp")
	server.Env, server.Dir, server.Stderr = env, onLaptop.Path, os.Stderr
	in, out := must(server.StdinPipe()), must(server.StdoutPipe())
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); _ = server.Wait() })
	c := &mcpClient{t: t, in: in, out: bufio.NewReader(out)}
	if text := c.tool("workspace_status", map[string]any{}); !strings.Contains(text, "project-pc · pc · main · 1 file changed") || !strings.Contains(text, "both share: draft.txt") {
		t.Fatalf("status:\n%s", text)
	}
	if text := c.tool("bring", map[string]any{"from": "pc"}); !strings.Contains(text, "Brought project-pc's changes here, uncommitted: 1 file(s)") {
		t.Fatalf("bring:\n%s", text)
	}
	if got := readText(t, filepath.Join(onLaptop.Path, "draft.txt")); got != "from the pc\n" {
		t.Fatalf("draft.txt: %q", got)
	}

	for _, method := range []string{wire.MethodSiblings, wire.MethodSiblingChanges} {
		request := map[string]any{"action": method, "siblings": wire.SiblingsParams{Workspace: onLaptop.Workspace, Name: "pc"}}
		if raw, err := wire.AskSocket(socketPath(pc.dir), request, time.Minute); err == nil || !strings.Contains(err.Error(), "does not run this workspace") {
			t.Fatalf("%s from a machine without the workspace: %s %v", method, raw, err)
		}
	}
	admin(t, cpHome, controlplane.AdminRequest{Command: "stop", Target: "project"})
}
