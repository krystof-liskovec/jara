package machine

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/wire"
)

// The agent CLI versions the control plane pins are installed in the
// machine folder with npm, beside the ones the image or host provides:
//
//	agents/<agent>-<version>/           the npm prefix
//	agents/<agent>-<version>/<agent>    the launcher sessions run
//	agents/selected.json                the launcher of each pinned agent
//
// A worker sets JARA_CODEX_BIN and JARA_CLAUDE_BIN to the selected
// launchers, so its sessions and what they start run those.
var agentEnv = map[string]string{"codex": "JARA_CODEX_BIN", "claude": "JARA_CLAUDE_BIN"}

func agentsDir(dir string) string { return filepath.Join(dir, "agents") }

func selectedAgentsPath(dir string) string { return filepath.Join(agentsDir(dir), "selected.json") }

// agentsTrialPath marks agents installed by an update that the restarted
// worker has not checked yet; it holds the selection to go back to.
func agentsTrialPath(dir string) string { return filepath.Join(agentsDir(dir), "trial.json") }

func readSelectedAgents(dir string) map[string]string {
	selected := map[string]string{}
	data, err := os.ReadFile(selectedAgentsPath(dir))
	if err == nil {
		_ = json.Unmarshal(data, &selected)
	}
	return selected
}

// useSelectedAgents points this process, and so everything it starts, at
// the pinned agents installed here.
func useSelectedAgents(dir string) {
	for agent, launcher := range readSelectedAgents(dir) {
		if env := agentEnv[agent]; env != "" && fileExists(launcher) {
			_ = os.Setenv(env, launcher)
		}
	}
}

// agentBinary is the agent CLI sessions run: the configured one, or the
// one on PATH.
func agentBinary(agent string) (string, bool) {
	if path := os.Getenv(agentEnv[agent]); path != "" {
		return path, true
	}
	path, err := exec.LookPath(agent)
	return path, err == nil
}

// agentVersions reports the agent CLIs sessions run, and their versions.
func agentVersions() map[string]string {
	out := map[string]string{}
	for agent := range agentEnv {
		if path, ok := agentBinary(agent); ok {
			out[agent] = agentVersion(path)
		}
	}
	return out
}

// agentVersion asks an agent CLI for its version: the first word with two
// dots in what --version prints ("codex-cli 0.180.0", "2.1.350 (Claude
// Code)"), or "unknown".
func agentVersion(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	text, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return "unknown"
	}
	fields := strings.Fields(string(text))
	for _, f := range fields {
		if strings.Count(f, ".") >= 2 {
			return f
		}
	}
	if len(fields) > 0 {
		return fields[len(fields)-1]
	}
	return "unknown"
}

// installAgents installs the pinned agent versions that are not installed
// yet and selects them. Nothing is selected unless every pin installed.
func installAgents(ctx context.Context, dir string, pins map[string]string) error {
	selected := readSelectedAgents(dir)
	next := map[string]string{}
	for agent, launcher := range selected {
		next[agent] = launcher
	}
	for _, agent := range slices.Sorted(mapKeys(pins)) {
		version, pkg := pins[agent], wire.AgentPackages[agent]
		if pkg == "" || !wire.AgentVersionRE.MatchString(version) {
			return fmt.Errorf("invalid agent pin %s %s", agent, version)
		}
		prefix := filepath.Join(agentsDir(dir), agent+"-"+version)
		launcher := filepath.Join(prefix, agent)
		if !fileExists(launcher) || agentVersion(launcher) != version {
			if err := installAgent(ctx, prefix, launcher, agent, pkg, version); err != nil {
				return err
			}
		}
		next[agent] = launcher
	}
	if maps.Equal(selected, next) {
		return nil
	}
	if err := writeAgents(agentsTrialPath(dir), selected); err != nil {
		return err
	}
	if err := writeAgents(selectedAgentsPath(dir), next); err != nil {
		return err
	}
	removeUnusedAgents(dir, selected, next)
	return nil
}

func writeAgents(path string, agents map[string]string) error {
	data, err := json.MarshalIndent(agents, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return fsutil.WritePrivateFile(path, append(data, '\n'))
}

// checkTrialAgents checks agents an update installed, going back to the
// ones selected before when they fail.
func checkTrialAgents(dir string) {
	data, err := os.ReadFile(agentsTrialPath(dir))
	if err != nil {
		return
	}
	defer os.Remove(agentsTrialPath(dir))
	if err = selfCheck(dir); err == nil {
		return
	}
	previous := map[string]string{}
	_ = json.Unmarshal(data, &previous)
	recordUpdateFailure(dir, fmt.Sprintf("the pinned agents failed their check (%v); went back to the ones before", err))
	if writeAgents(selectedAgentsPath(dir), previous) != nil {
		return
	}
	for agent, env := range agentEnv { // back to the image's own CLI
		if previous[agent] == "" && strings.HasPrefix(os.Getenv(env), agentsDir(dir)+string(filepath.Separator)) {
			_ = os.Unsetenv(env)
		}
	}
	useSelectedAgents(dir)
}

func installAgent(ctx context.Context, prefix, launcher, agent, pkg, version string) error {
	npm, node, err := npmTools()
	if err != nil {
		return err
	}
	_ = os.RemoveAll(prefix)
	if err = os.MkdirAll(prefix, 0700); err != nil {
		return err
	}
	installCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(installCtx, npm, "install", "--prefix", prefix, "--no-audit", "--no-fund",
		"--omit=dev", "--loglevel=error", pkg+"@"+version)
	cmd.Dir = prefix
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(prefix)
		return fmt.Errorf("npm install %s@%s: %v: %s", pkg, version, err, lastLine(string(out)))
	}
	target, err := packageBin(prefix, pkg, agent)
	if err != nil {
		_ = os.RemoveAll(prefix)
		return err
	}
	if err = os.WriteFile(launcher, []byte(launcherScript(agent, pkg, version, node, target)), 0700); err != nil {
		return err
	}
	if got := agentVersion(launcher); got != version {
		_ = os.RemoveAll(prefix)
		return fmt.Errorf("%s@%s installed, but reports version %s", pkg, version, got)
	}
	return nil
}

// npmTools finds npm and the node it runs with. The image's own Node comes
// first: project toolchains (mise shims) may stand in front of it on PATH.
func npmTools() (npm, node string, err error) {
	npm = os.Getenv("JARA_NPM")
	if npm == "" {
		if fileExists("/usr/local/bin/npm") {
			npm = "/usr/local/bin/npm"
		} else if npm, err = exec.LookPath("npm"); err != nil {
			return "", "", fmt.Errorf("npm is not installed on this worker, so it cannot install pinned agent versions")
		}
	}
	node = filepath.Join(filepath.Dir(npm), "node")
	if !fileExists(node) {
		if node, err = exec.LookPath("node"); err != nil {
			node = ""
		}
	}
	return npm, node, nil
}

// packageBin is the file the package's bin entry for agent names.
func packageBin(prefix, pkg, agent string) (string, error) {
	root := filepath.Join(prefix, "node_modules", filepath.FromSlash(pkg))
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return "", fmt.Errorf("%s: %w", pkg, err)
	}
	var manifest struct {
		Bin json.RawMessage `json:"bin"`
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("%s's package.json: %w", pkg, err)
	}
	var single string
	bins := map[string]string{}
	if json.Unmarshal(manifest.Bin, &single) != nil {
		_ = json.Unmarshal(manifest.Bin, &bins)
		single = bins[agent]
	}
	if single == "" || filepath.IsAbs(single) || strings.Contains(filepath.Clean(single), "..") {
		return "", fmt.Errorf("%s names no %s command", pkg, agent)
	}
	return filepath.Join(root, filepath.FromSlash(single)), nil
}

// launcherScript runs a JavaScript entry point with the image's Node, so a
// project's toolchain cannot replace it, and anything else directly.
func launcherScript(agent, pkg, version, node, target string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#!/bin/sh\n# Installed by Jara for the control plane's pin %s@%s.\n", pkg, version)
	if agent == "claude" {
		b.WriteString("DISABLE_AUTOUPDATER=1\nexport DISABLE_AUTOUPDATER\n")
	}
	switch strings.ToLower(filepath.Ext(target)) {
	case ".js", ".mjs", ".cjs":
		if node != "" {
			fmt.Fprintf(&b, "exec %s %s \"$@\"\n", shellQuote(node), shellQuote(target))
			return b.String()
		}
	}
	fmt.Fprintf(&b, "exec %s \"$@\"\n", shellQuote(target))
	return b.String()
}

// removeUnusedAgents deletes installed versions neither selected now nor
// before, which a rollback might want.
func removeUnusedAgents(dir string, before, now map[string]string) {
	keep := map[string]bool{}
	for _, launcher := range before {
		keep[filepath.Dir(launcher)] = true
	}
	for _, launcher := range now {
		keep[filepath.Dir(launcher)] = true
	}
	entries, _ := os.ReadDir(agentsDir(dir))
	for _, e := range entries {
		if path := filepath.Join(agentsDir(dir), e.Name()); e.IsDir() && !keep[path] {
			_ = os.RemoveAll(path)
		}
	}
}

func mapKeys(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}
