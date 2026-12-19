package machine

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/wire"
)

// The agent CLI versions the control plane distributes are installed in the
// machine folder, beside any the image, host or owner provide:
//
//	agents/<agent>-<version>/pkg/       the package from the control plane
//	agents/<agent>-<version>/<agent>    the launcher sessions run
//	agents/selected.json                the launcher of each agent
//
// A machine sets JARA_CODEX_BIN and JARA_CLAUDE_BIN to the selected
// launchers for each session it starts (AgentEnviron), so a new session and
// what it starts run those, while a running session keeps the launchers it
// started with: a version is removed only once no live session uses it.
var agentEnv = map[string]string{"codex": "JARA_CODEX_BIN", "claude": "JARA_CLAUDE_BIN"}

func agentsDir(dir string) string { return filepath.Join(dir, "agents") }

func selectedAgentsPath(dir string) string { return filepath.Join(agentsDir(dir), "selected.json") }

func readSelectedAgents(dir string) map[string]string {
	selected := map[string]string{}
	data, err := os.ReadFile(selectedAgentsPath(dir))
	if err == nil {
		_ = json.Unmarshal(data, &selected)
	}
	return selected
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
			out[agent] = cachedAgentVersion(path)
		}
	}
	return out
}

// installedAgents lists the agents with a CLI sessions can run.
func installedAgents() []string {
	var out []string
	for agent := range agentEnv {
		if _, ok := agentBinary(agent); ok {
			out = append(out, agent)
		}
	}
	return out
}

// versionCache keeps what each agent CLI said its version is, by its
// resolved path, while that file stays the same, for versionTTL (a shim
// may run another version without changing): asking runs it, and a link
// that comes back again and again would ask each time.
var versionCache = struct {
	sync.Mutex
	byPath map[string]cachedVersion
}{byPath: map[string]cachedVersion{}}

type cachedVersion struct {
	size    int64
	mod     time.Time
	at      time.Time
	version string
}

const versionTTL = 10 * time.Minute

func cachedAgentVersion(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return agentVersion(path)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return agentVersion(path)
	}
	versionCache.Lock()
	cached, ok := versionCache.byPath[resolved]
	versionCache.Unlock()
	if ok && cached.size == info.Size() && cached.mod.Equal(info.ModTime()) && time.Since(cached.at) < versionTTL {
		return cached.version
	}
	version := agentVersion(path)
	if version != "unknown" {
		versionCache.Lock()
		versionCache.byPath[resolved] = cachedVersion{size: info.Size(), mod: info.ModTime(), at: time.Now(), version: version}
		versionCache.Unlock()
	}
	return version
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

// installAgents installs the agent packages that are not installed yet,
// fetching each with fetch, checks that each new one runs, and selects
// them for new sessions. Nothing is selected unless every package installed
// and passed its check. It returns the selection before, and whether it
// changed.
func installAgents(ctx context.Context, dir string, artifacts []wire.AgentArtifact,
	fetch func(wire.AgentArtifact) (io.ReadCloser, error)) (map[string]string, bool, error) {
	unlock, err := lockAgents(dir)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	selected := readSelectedAgents(dir)
	next := maps.Clone(selected)
	for _, a := range artifacts {
		if wire.AgentPackages[a.Agent] == "" || !wire.AgentVersionRE.MatchString(a.Version) {
			return selected, false, fmt.Errorf("invalid agent package %s %s", a.Agent, a.Version)
		}
		launcher, err := installAgent(ctx, dir, a, fetch)
		if err != nil {
			return selected, false, err
		}
		next[a.Agent] = launcher
	}
	if maps.Equal(selected, next) {
		return selected, false, nil
	}
	for agent, launcher := range next {
		if launcher == selected[agent] {
			continue
		}
		if err := verifyAgent(agent, launcher); err != nil {
			return selected, false, fmt.Errorf("%s %s failed its check (%w); new sessions keep the version before",
				agentLabel(agent), LauncherVersion(launcher), err)
		}
	}
	if err := writeAgents(selectedAgentsPath(dir), next); err != nil {
		return selected, false, err
	}
	removeUnusedAgents(dir, selected, next)
	return selected, true, nil
}

// lockAgents keeps one install at a time on the machine: a client's daemon
// and its jara both install.
func lockAgents(dir string) (func(), error) {
	if err := os.MkdirAll(agentsDir(dir), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(agentsDir(dir), ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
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

// installAgent installs one agent package, unless it is installed, and
// returns its launcher.
func installAgent(_ context.Context, dir string, a wire.AgentArtifact, fetch func(wire.AgentArtifact) (io.ReadCloser, error)) (string, error) {
	prefix := filepath.Join(agentsDir(dir), a.Agent+"-"+a.Version)
	launcher := filepath.Join(prefix, a.Agent)
	if fileExists(launcher) && agentVersion(launcher) == a.Version {
		return launcher, nil
	}
	entry := path.Clean(a.Entry)
	if a.Entry == "" || path.IsAbs(entry) || entry == ".." || strings.HasPrefix(entry, "../") {
		return "", fmt.Errorf("invalid entry %q in the %s package", a.Entry, a.Agent)
	}
	_ = os.RemoveAll(prefix)
	failed := func(err error) (string, error) {
		_ = os.RemoveAll(prefix)
		return "", fmt.Errorf("install %s %s: %w", a.Agent, a.Version, err)
	}
	body, err := fetch(a)
	if err != nil {
		return failed(err)
	}
	defer body.Close()
	sum := sha256.New()
	counted := io.TeeReader(io.LimitReader(body, a.Size+1), sum)
	n, err := unpackPackage(counted, filepath.Join(prefix, "pkg"))
	if err != nil {
		return failed(err)
	}
	if n != a.Size || hex.EncodeToString(sum.Sum(nil)) != a.SHA256 {
		return failed(fmt.Errorf("the package does not match the control plane's manifest"))
	}
	target := filepath.Join(prefix, "pkg", filepath.FromSlash(entry))
	if info, err := os.Stat(target); err != nil || !info.Mode().IsRegular() {
		return failed(fmt.Errorf("the package holds no %s", a.Entry))
	}
	if err = os.WriteFile(launcher, []byte(launcherScript(a.Agent, a.Version, target)), 0700); err != nil {
		return failed(err)
	}
	if got := agentVersion(launcher); got != a.Version {
		return failed(fmt.Errorf("it reports version %s", got))
	}
	return launcher, nil
}

// unpackPackage extracts a gzip'd npm tarball's files and folders into dir,
// returning how many compressed bytes it read.
func unpackPackage(r io.Reader, dir string) (int64, error) {
	counter := &countingReader{r: r}
	zr, err := gzip.NewReader(counter)
	if err != nil {
		return 0, err
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, err
		}
		name := path.Clean(h.Name)
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return 0, fmt.Errorf("the package names %q", h.Name)
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(target, 0700)
		case tar.TypeReg:
			err = writePackageFile(target, tr, os.FileMode(h.Mode)&0755|0600)
		}
		if err != nil {
			return 0, err
		}
	}
	_, _ = io.Copy(io.Discard, zr)
	_, err = io.Copy(io.Discard, counter) // the rest, for the digest
	return counter.n, err
}

func writePackageFile(target string, r io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// launcherScript runs an agent's executable the way Jara's sessions need
// it: Claude Code without its own updater (the control plane updates it),
// Codex with network in its sandbox in opt-in Docker-in-Docker workspaces.
func launcherScript(agent, version, target string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#!/bin/sh\n# Installed by Jara: %s %s from the control plane.\n", agent, version)
	switch agent {
	case "claude":
		b.WriteString("DISABLE_AUTOUPDATER=1\nexport DISABLE_AUTOUPDATER\n")
	case "codex":
		b.WriteString("if [ \"${JARA_DOCKER:-0}\" = 1 ]; then\n  set -- -c sandbox_workspace_write.network_access=true \"$@\"\nfi\n")
	}
	fmt.Fprintf(&b, "exec %s \"$@\"\n", shellQuote(target))
	return b.String()
}

// removeUnusedAgents deletes installed versions neither selected now nor
// before (which a rollback might want), nor run by a live session.
func removeUnusedAgents(dir string, before, now map[string]string) {
	keep := map[string]bool{}
	for _, launcher := range before {
		keep[filepath.Dir(launcher)] = true
	}
	for _, launcher := range now {
		keep[filepath.Dir(launcher)] = true
	}
	if AgentsInUse != nil {
		for _, launcher := range AgentsInUse() {
			keep[filepath.Dir(launcher)] = true
		}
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
