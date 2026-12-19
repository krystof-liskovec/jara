package jara

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/machine"
)

// A session runs the agent CLIs it started with until it ends: the machine
// installs newer versions beside them (agents.install) and selects them for
// new sessions only. The session records its launchers in its state, so the
// machine keeps them installed, and watches the machine's selection; when a
// newer version is ready it tells its windows (jara/ready, and jara/agents
// when it changes), which show it with /restart in their controls row.
//
// /restart (jara/restart) restarts the session on the same machine with the
// same conversation: the daemon ends, telling its windows to reconnect, and
// starts its successor, which runs the selected versions. A session no
// window is attached to restarts by itself once idle, so unwatched machines
// converge. A conversation moves to another machine only by starting a
// session there, which also runs that machine's selected versions, so an
// older agent never resumes session files a newer one wrote.

const (
	chatAgentsMethod  = "jara/agents"
	chatRestartMethod = "jara/restart"
)

// chatAgentWatchInterval is how often a session looks at the machine's
// selection: a stat, and a read only when the file changed.
var chatAgentWatchInterval = 5 * time.Second

// errChatDaemonRestart ends a session that is to start again at once.
var errChatDaemonRestart = errors.New("the session restarts")

// chatAgentWatch is a session's view of its agents and the machine's newer
// ones. Only the daemon's main loop uses it.
type chatAgentWatch struct {
	running map[string]string // agent → launcher the session started with
	path    string
	mod     time.Time
	size    int64
	checked time.Time
	newer   map[string]string // agent → version ready, other than the running one
}

func newChatAgentWatch(running map[string]string) *chatAgentWatch {
	w := &chatAgentWatch{running: running, path: machine.SelectedAgentsPath(), newer: map[string]string{}}
	w.refresh(time.Now(), true)
	return w
}

// poll looks at the selection when it is due, and reports whether the
// newer versions changed.
func (w *chatAgentWatch) poll(now time.Time) bool {
	if now.Sub(w.checked) < chatAgentWatchInterval {
		return false
	}
	return w.refresh(now, false)
}

func (w *chatAgentWatch) refresh(now time.Time, force bool) bool {
	w.checked = now
	var mod time.Time
	var size int64
	if info, err := os.Stat(w.path); err == nil {
		mod, size = info.ModTime(), info.Size()
	}
	if !force && mod.Equal(w.mod) && size == w.size {
		return false
	}
	w.mod, w.size = mod, size
	newer := newerChatAgents(w.running, machine.SelectedAgents())
	if maps.Equal(newer, w.newer) {
		return false
	}
	w.newer = newer
	return true
}

// newerChatAgents lists the selected versions a session started on other
// launchers runs instead.
func newerChatAgents(running, selected map[string]string) map[string]string {
	out := map[string]string{}
	for agent, launcher := range selected {
		if launcher == running[agent] {
			continue
		}
		if version := machine.LauncherVersion(launcher); version != "" {
			out[agent] = version
		}
	}
	return out
}

// runningVersions are the versions the session runs, where known.
func (w *chatAgentWatch) runningVersions() map[string]string {
	out := map[string]string{}
	for agent, launcher := range w.running {
		if version := machine.LauncherVersion(launcher); version != "" {
			out[agent] = version
		}
	}
	return out
}

func (w *chatAgentWatch) notification() []byte {
	line, _ := json.Marshal(map[string]any{"method": chatAgentsMethod, "params": map[string]any{
		"agents": w.runningVersions(), "newer": w.newer}})
	return line
}

// chatRestartAsk is a window's jara/restart.
type chatRestartAsk struct {
	client *chatDaemonClient
	id     json.RawMessage
}

// answerChatRestart answers a window's jara/restart: refused with why, or
// accepted.
func answerChatRestart(ask chatRestartAsk, refusal string) {
	response := map[string]any{"id": ask.id, "result": map[string]bool{"restarting": true}}
	if refusal != "" {
		response = map[string]any{"id": ask.id, "error": map[string]any{"code": -32000, "message": refusal}}
	}
	if line, err := json.Marshal(response); err == nil {
		_ = ask.client.write(line)
	}
}

// chatRestartRefusal says why the session cannot restart now, or "".
func chatRestartRefusal(activeTurn bool, schedules *chatScheduleManager, crunch *chatCrunchManager, compactor *chatIdleCompactor) string {
	switch {
	case activeTurn || schedules.running() || compactor.running():
		return "A turn is running: wait for it to finish or /cancel it, then /restart."
	case crunch.hasPending():
		return "A /crunch task is running: /crunch stop it first, then /restart."
	}
	return ""
}

// restartsUnattended says whether an idle session with no window attached
// restarts by itself onto newer agents: nothing runs or is about to.
func restartsUnattended(schedules *chatScheduleManager, now time.Time, workspace string) bool {
	if len(schedules.queuedPrompts()) > 0 || schedules.dueBy(now.Add(time.Minute)) {
		return false
	}
	return !workspaceTasksRunning(workspace)
}

// dueBy says whether a scheduled prompt runs by at.
func (m *chatScheduleManager) dueBy(at time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, job := range m.jobs {
		if job.Status == "running" || job.Status == "pending" && !job.RunAt.After(at) {
			return true
		}
	}
	return false
}

// workspaceTasksRunning says whether delegated tasks of the workspace run;
// they end with the session.
func workspaceTasksRunning(workspace string) bool {
	tasks, _ := listTasks(workspace)
	for _, task := range tasks {
		if task.Status == taskRunning {
			return true
		}
	}
	return false
}

// A restart marker covers the moment between a session ending and its
// successor registering: the machine reports the session idle meanwhile,
// and windows and stops wait for the successor.
func chatRestartMarker(paths chatDaemonPaths) string { return paths.start + ".restart" }

func markChatRestart(paths chatDaemonPaths) {
	_ = os.WriteFile(chatRestartMarker(paths), nil, 0600)
}

// chatRestarting says whether the workspace's session is restarting now.
func chatRestarting(id string) bool {
	paths, err := chatDaemonPathSet(id)
	if err != nil {
		return false
	}
	info, err := os.Stat(chatRestartMarker(paths))
	return err == nil && time.Since(info.ModTime()) < chatDaemonStartupTimeout+time.Minute
}

// waitChatRestart waits while the workspace's session restarts.
func waitChatRestart(id string, deadline time.Time) {
	for chatRestarting(id) && !chatDaemonRunning(id) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
}

// restartChatDaemon starts the session's successor once it ended: the same
// request, on the conversation it had open, with the agents the machine
// selected now (startChatDaemonProcess).
func restartChatDaemon(q Request) error {
	paths, err := chatDaemonPathSet(q.ID)
	if err != nil {
		return err
	}
	defer os.Remove(chatRestartMarker(paths))
	var previous chatDaemonState
	if data, readErr := os.ReadFile(paths.state); readErr == nil && json.Unmarshal(data, &previous) == nil && previous.Conversation != "" {
		q.Conversation = previous.Conversation
	}
	q.Continue, q.New, q.Headless = "", false, true
	conn, err := startSessionDaemon(q)
	if err != nil {
		return fmt.Errorf("restart the session: %w", err)
	}
	return conn.Close()
}

// AgentLaunchersInUse lists the agent launchers this machine's live
// sessions run (machine.AgentsInUse).
func AgentLaunchersInUse() []string {
	paths, err := chatDaemonPathSet("x")
	if err != nil {
		return nil
	}
	pids, _ := filepath.Glob(filepath.Join(filepath.Dir(paths.pid), "*.pid"))
	var out []string
	for _, pidFile := range pids {
		id := strings.TrimSuffix(filepath.Base(pidFile), ".pid")
		if state, ok := readChatDaemonState(id); ok {
			for _, launcher := range state.AgentLaunchers {
				if !slices.Contains(out, launcher) {
					out = append(out, launcher)
				}
			}
		}
	}
	return out
}
