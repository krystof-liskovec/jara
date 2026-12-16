package machine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"krystof.liskovec/jara/deploy"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/protocol"
)

// An update records the agents the worker had (versions/expected.json); the
// new version checks them before it links (selfCheck). When the check fails,
// or the version stops before it links, versions/failure says why, and the
// version the supervisor goes back to tells the control plane in its hello.

func expectedAgentsPath(dir string) string { return filepath.Join(versionsDir(dir), "expected.json") }
func updateFailurePath(dir string) string  { return filepath.Join(versionsDir(dir), "failure") }

// expectAgents records the agents a worker has before it updates, and
// those it is to have pinned.
func expectAgents(dir string, pins map[string]string) error {
	var agents []string
	for agent := range agentVersions() {
		agents = append(agents, agent)
	}
	for agent := range pins {
		if !slices.Contains(agents, agent) {
			agents = append(agents, agent)
		}
	}
	slices.Sort(agents)
	data, err := json.Marshal(agents)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(versionsDir(dir), 0700); err != nil {
		return err
	}
	return fsutil.WritePrivateFile(expectedAgentsPath(dir), data)
}

func recordUpdateFailure(dir, why string) {
	_ = os.MkdirAll(versionsDir(dir), 0700)
	_ = fsutil.WritePrivateFile(updateFailurePath(dir), []byte(why+"\n"))
}

// takeUpdateFailure reads the reason of the last rolled-back update.
func takeUpdateFailure(dir string) string {
	data, _ := os.ReadFile(updateFailurePath(dir))
	return strings.TrimSpace(string(data))
}

func clearUpdateFailure(dir string) { _ = os.Remove(updateFailurePath(dir)) }

// onTrial says whether this process is a version its supervisor started
// that has not linked yet.
func onTrial(dir string) bool {
	current := readVersion(dir, "current")
	return os.Getenv(supervisedEnv) == "1" && current != "" && readVersion(dir, "confirmed") != current
}

// selfCheck makes sure a new version can run sessions: every agent the
// worker had still starts, and when Codex is among them, a request goes
// through the agent router to Codex and back.
func selfCheck(dir string) error {
	data, err := os.ReadFile(expectedAgentsPath(dir))
	if err != nil {
		return nil // updated by hand: nothing to compare with
	}
	var expected []string
	_ = json.Unmarshal(data, &expected)
	for _, agent := range expected {
		path, ok := agentBinary(agent)
		if !ok {
			return fmt.Errorf("%s is no longer found", agent)
		}
		if version := agentVersion(path); version == "unknown" {
			return fmt.Errorf("%s (%s) does not start", agent, path)
		}
	}
	if slices.Contains(expected, "codex") {
		if err = routerRoundTrip(); err != nil {
			return fmt.Errorf("a request through the agent router to Codex: %w", err)
		}
	}
	return nil
}

// routerRoundTrip starts the agent router this binary runs sessions with
// and has Codex answer initialize; that needs no login.
func routerRoundTrip() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	codex := []string{protocol.CodexExecutable(), "app-server"}
	cmd := exec.CommandContext(ctx, self, append([]string{"_agent-server", "--"}, codex...)...)
	cmd.Dir = os.TempDir()
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() { in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	request := `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"jara-self-check","version":"1"}}}` + "\n"
	if _, err = in.Write([]byte(request)); err != nil {
		return err
	}
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for scanner.Scan() {
		var reply struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(scanner.Bytes(), &reply) != nil || string(reply.ID) != "1" {
			continue
		}
		if reply.Error != nil {
			return fmt.Errorf("%s", reply.Error.Message)
		}
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("no answer within 30s")
	}
	return fmt.Errorf("the router ended without an answer")
}

// workerImage reports, for a worker running in Jara's image, the image's
// recipe and the one this binary belongs with: an image change shows as a
// difference (deploy.WorkerImageRevision).
func workerImage(c Config) map[string]any {
	stamp := os.Getenv("JARA_WORKER_IMAGE_FILE")
	if stamp == "" {
		stamp = "/etc/jara/worker-image"
	}
	data, err := os.ReadFile(stamp)
	if c.Role != "worker" || err != nil {
		return nil
	}
	return map[string]any{"worker_image": strings.TrimSpace(string(data)), "worker_image_wanted": deploy.WorkerImageRevision()}
}
