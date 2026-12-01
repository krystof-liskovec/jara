package jara

import (
	"fmt"
	"os/exec"
	"path/filepath"
)

// localSessionActions run without a remote; the rest need one.
var localSessionActions = map[string]bool{"open": true, "new": true, "resume": true, "sessions": true}

// localOpen is a session request for a folder no remote is attached to.
type localOpen struct {
	action, agent    string
	root, rel        string
	codexArgs        []string
	latest, worktree bool
}

// workspaceUsesRemote reports whether a session in root goes through a
// remote: one was named, or the folder was attached to one before. A folder
// otherwise runs on this device, even when remotes are configured.
func workspaceUsesRemote(c Config, root, remoteFlag string, runRemote bool) bool {
	if remoteFlag != "" || runRemote {
		return true
	}
	_, attached := c.Bindings[root]
	return attached
}

// openLocalWorkspace runs a session on this device, with no remote involved.
func openLocalWorkspace(c Config, o localOpen) error {
	if o.worktree {
		return fmt.Errorf("--worktree needs a remote; attach this folder with jara --remote NAME")
	}
	agent, err := resolveClientAgent(c, o.root, "", o.action, o.agent)
	if err != nil {
		return err
	}
	q := Request{Runtime: agent, AgentExplicit: o.agent != "", CodexArgs: o.codexArgs, Subdir: filepath.ToSlash(o.rel)}
	q.New = o.action == "new"
	q.Resume = o.action == "resume" || o.action == "sessions"
	q.ResumeLatest = o.action == "resume" && o.latest
	if !localRunnerAvailable() {
		// Jara runs every provider, Claude Code included, over Codex's
		// app-server, which this device lacks: a remote host has it.
		return fmt.Errorf("Jara needs the Codex CLI on this device (Claude Code runs through it too); install codex, or attach a remote with jara --remote NAME")
	}
	return openLocalRunner(localRunnerOpen{root: o.root}, q)
}

// localSetup is `jara setup` for this device alone: Jara needs nothing but
// the agent CLIs and their own sign-in.
func localSetup() error {
	found := false
	for _, agent := range []struct{ binary, name, login string }{
		{"codex", "Codex", "codex login"},
		{"claude", "Claude Code", "claude (then /login)"},
	} {
		if _, err := exec.LookPath(agent.binary); err != nil {
			fmt.Printf("- %s: not installed\n", agent.name)
			continue
		}
		found = true
		fmt.Printf("- %s: installed; sign in with %s if you have not yet\n", agent.name, agent.login)
	}
	if !found {
		return fmt.Errorf("install the Codex or Claude Code CLI, then run jara in a project folder")
	}
	if _, err := exec.LookPath("codex"); err != nil {
		fmt.Println("Jara runs every provider, Claude Code included, through the Codex CLI: install codex too, or work through a remote host.")
	}
	fmt.Println("Ready: run jara in a project folder. Add a remote later with jara setup for device handoffs and phone access.")
	return nil
}
