package machine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/tui"
	"krystof.liskovec/jara/internal/wire"
)

// A client runs the agent versions every machine of its control plane
// runs: the daemon keeps what the control plane offers in
// agents/offer.json, and Jara installs those packages when it starts. The
// owner's own Codex and Claude Code on PATH stay as they are; when one is
// newer than the control plane's, Jara asks whether to update everything
// to it.

func agentOfferPath(dir string) string { return filepath.Join(agentsDir(dir), "offer.json") }

func saveAgentOffer(dir string, p wire.AgentsAvailableParams) {
	if len(p.Versions) == 0 && len(p.Artifacts) == 0 {
		_ = os.Remove(agentOfferPath(dir))
		return
	}
	if data, err := json.Marshal(p); err == nil && os.MkdirAll(agentsDir(dir), 0700) == nil {
		_ = fsutil.WritePrivateFile(agentOfferPath(dir), data)
	}
}

func agentOffer(dir string) wire.AgentsAvailableParams {
	var p wire.AgentsAvailableParams
	data, err := os.ReadFile(agentOfferPath(dir))
	if err == nil {
		_ = json.Unmarshal(data, &p)
	}
	return p
}

// serveLocalAgent sends a client's interface an agent package through the
// link.
func serveLocalAgent(conn net.Conn, session *wire.Session, a wire.AgentArtifact) {
	if session == nil {
		_ = wire.WriteJSONLine(conn, map[string]any{"ok": false, "error": "this client is not linked to the control plane now"})
		return
	}
	stream, err := session.Open(wire.AgentHeader{Type: wire.StreamAgent, Agent: a.Agent, Version: a.Version, Arch: a.Arch})
	if err != nil {
		_ = wire.WriteJSONLine(conn, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	defer stream.Close()
	if wire.WriteJSONLine(conn, map[string]any{"ok": true}) == nil {
		_, _ = io.Copy(conn, stream)
	}
}

// fetchThroughDaemon opens an agent package through this client's daemon.
func fetchThroughDaemon(dir string) func(wire.AgentArtifact) (io.ReadCloser, error) {
	return func(a wire.AgentArtifact) (io.ReadCloser, error) {
		conn, err := dialLocal(dir, localRequest{Action: wire.StreamAgent, Agent: &a})
		if err != nil {
			return nil, err
		}
		_ = conn.SetDeadline(time.Now().Add(30 * time.Minute))
		line, err := wire.ReadLine(conn)
		var status struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err == nil {
			err = json.Unmarshal(line, &status)
		}
		if err == nil && !status.OK {
			err = errors.New(status.Error)
		}
		if err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	}
}

// syncClientAgents installs the agent packages the control plane offers
// that this client does not have yet. Sessions that run keep their
// agents; the next ones start on these.
func syncClientAgents(dir string, out io.Writer) error {
	offer := agentOffer(dir)
	selected := readSelectedAgents(dir)
	var missing []wire.AgentArtifact
	for _, a := range offer.Artifacts {
		launcher := filepath.Join(agentsDir(dir), a.Agent+"-"+a.Version, a.Agent)
		if selected[a.Agent] != launcher || !fileExists(launcher) {
			missing = append(missing, a)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	for _, a := range missing {
		fmt.Fprintf(out, "Fetching %s %s from the control plane (%d MB)…\n", agentLabel(a.Agent), a.Version, (a.Size+(1<<20)-1)>>20)
	}
	_, _, err := installAgents(context.Background(), dir, missing, fetchThroughDaemon(dir))
	return err
}

// ownAgentVersions reports the owner's own agent CLIs on PATH, which
// Jara's sessions do not run.
func ownAgentVersions(dir string) map[string]string {
	out := map[string]string{}
	for agent := range agentEnv {
		path, err := exec.LookPath(agent)
		if err != nil {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(path); err == nil && strings.HasPrefix(resolved, agentsDir(dir)+string(filepath.Separator)) {
			continue
		}
		if v := agentVersion(path); wire.AgentVersionRE.MatchString(v) {
			out[agent] = v
		}
	}
	return out
}

// offerNewerAgents asks, at the start of jara on a client, whether to move
// every machine to the owner's own agent version where it is newer than the
// control plane's; "no" holds that version back for a day. The control
// plane fetches it before it answers.
func offerNewerAgents(dir string, in io.Reader, out io.Writer, now time.Time) error {
	offer := agentOffer(dir)
	newer := map[string]string{}
	for agent, own := range ownAgentVersions(dir) {
		current := offer.Versions[agent]
		snooze := snoozePath(dir, "agent-"+agent+"-"+own)
		if info, err := os.Stat(snooze); err == nil && now.Sub(info.ModTime()) < updateSnooze {
			continue
		}
		if current != "" && wire.OlderVersion(current, own) {
			newer[agent] = own
		}
	}
	reader := bufio.NewReader(in)
	for _, agent := range slices.Sorted(mapKeys(newer)) {
		p := termout.New(out)
		p.Info("Your own %s is %s, newer than the %s Jara runs everywhere.", agentLabel(agent), newer[agent], offer.Versions[agent])
		p.Ask("Update the control plane, its workers and this client to %s? [Y/n]", newer[agent])
		answer, err := reader.ReadString('\n')
		if err != nil && answer == "" {
			fmt.Fprintln(out)
			return nil
		}
		if answer = strings.ToLower(strings.TrimSpace(answer)); answer != "" && answer != "y" && answer != "yes" {
			_ = fsutil.WritePrivateFile(snoozePath(dir, "agent-"+agent+"-"+newer[agent]), nil)
			delete(newer, agent)
		}
	}
	if len(newer) == 0 {
		return nil
	}
	fmt.Fprintln(out, "The control plane fetches it from npm; this takes a minute or two…")
	result, err := askControlPlane[wire.AgentsUpdateResult](dir, localRequest{Action: wire.MethodAgentsUpdate, Versions: newer})
	if err != nil {
		return err
	}
	tellAgentChanges(out, result.Message)
	saveAgentOffer(dir, wire.AgentsAvailableParams{Versions: result.Versions, Artifacts: result.Artifacts})
	return nil
}

// askControlPlane passes a request to the control plane through this
// client's daemon.
func askControlPlane[T any](dir string, r localRequest) (T, error) {
	var out T
	raw, err := wire.AskSocket(socketPath(dir), r, 30*time.Minute)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

func agentLabel(agent string) string {
	switch agent {
	case "codex":
		return "Codex"
	case "claude":
		return "Claude Code"
	}
	return agent
}

// UpdateAgents is /update and jara update on a client: the control plane
// looks for newer agent versions now, and this client fetches them.
func UpdateAgents(dir string, out io.Writer) error {
	fmt.Fprintln(out, "Asking the control plane for newer Codex and Claude Code versions…")
	result, err := askControlPlane[wire.AgentsUpdateResult](dir, localRequest{Action: wire.MethodAgentsUpdate})
	if err != nil {
		return err
	}
	tellAgentChanges(out, result.Message)
	saveAgentOffer(dir, wire.AgentsAvailableParams{Versions: result.Versions, Artifacts: result.Artifacts})
	return syncClientAgents(dir, out)
}

// tellAgentChanges prints the control plane's note of each agent it moved
// to another version, one a line.
func tellAgentChanges(out io.Writer, message string) {
	p := termout.New(out)
	for _, line := range strings.Split(message, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			p.Success("%s", line)
		}
	}
}

// The control plane tells its clients before it stops to upgrade itself;
// a window opened meanwhile waits for it.
const upgradeWait = 3 * time.Minute

func upgradingPath(dir string) string { return filepath.Join(dir, "cp-upgrading") }

func markUpgrading(dir string) { _ = fsutil.WritePrivateFile(upgradingPath(dir), nil) }

func clearUpgrading(dir string) { _ = os.Remove(upgradingPath(dir)) }

func upgrading(dir string, now time.Time) bool {
	info, err := os.Stat(upgradingPath(dir))
	return err == nil && now.Sub(info.ModTime()) < upgradeWait
}

// updateWait says whether a window should wait for an update, and what for.
func updateWait(dir string, now time.Time) (bool, string) {
	st, err := askControlPlane[wire.UpdateStatus](dir, localRequest{Action: wire.MethodUpdateStatus})
	if err != nil {
		if upgrading(dir, now) {
			return true, "The control plane is upgrading itself"
		}
		return false, ""
	}
	if st.Busy() {
		return true, fmt.Sprintf("Updating %s to %s", strings.Join(st.Installing, ", "), st.Label)
	}
	return false, ""
}

// waitForUpdate shows a waiting screen while an update restarts the
// control plane or its workers; Esc stops waiting and opens the window.
func waitForUpdate(dir string) error {
	wait, message := updateWait(dir, time.Now())
	if !wait {
		return nil
	}
	err := tui.Wait("update", message+": please wait", 2*time.Second, func() (bool, string, error) {
		wait, status := updateWait(dir, time.Now())
		return !wait, status, nil
	}, tui.Options{})
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
