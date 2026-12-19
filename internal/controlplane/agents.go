package controlplane

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/wire"
)

// The agent catalog: the agent CLI packages the control plane fetched from
// npm, for the platforms its machines run on.
//
//	agents/<agent>/<version>/linux-<arch>.tgz   the npm package
//	agents/<agent>/<version>/manifest.json      []wire.AgentArtifact
//
// Codex and Claude Code publish their native binaries as one npm package
// per platform (@openai/codex@0.179.0-linux-x64,
// @anthropic-ai/claude-code-linux-arm64@2.1.353), named in the main
// package's optionalDependencies, so machines need neither npm nor Node.

// npmRegistry is where agent packages come from; tests replace it.
var npmRegistry = func() string {
	if r := os.Getenv("JARA_NPM_REGISTRY"); r != "" {
		return strings.TrimRight(r, "/")
	}
	return "https://registry.npmjs.org"
}

// maxAgentPackage bounds one package's download.
const maxAgentPackage = 2 << 30

var npmArch = map[string]string{"amd64": "x64", "arm64": "arm64"}

func (s *Server) agentDir(agent, version string) string {
	return filepath.Join(s.home, "agents", agent, version)
}

// agentArtifacts lists the packages fetched for an agent version.
func (s *Server) agentArtifacts(agent, version string) []wire.AgentArtifact {
	if !wire.AgentVersionRE.MatchString(version) || wire.AgentPackages[agent] == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(s.agentDir(agent, version), "manifest.json"))
	var out []wire.AgentArtifact
	if err == nil {
		_ = json.Unmarshal(data, &out)
	}
	return out
}

func (s *Server) agentArtifact(agent, version, arch string) (wire.AgentArtifact, bool) {
	for _, a := range s.agentArtifacts(agent, version) {
		if a.Arch == arch {
			return a, true
		}
	}
	return wire.AgentArtifact{}, false
}

// fetchAgent fetches the packages of an agent version for the platforms
// that lack one. Callers hold agentMu.
func (s *Server) fetchAgent(ctx context.Context, agent, version string, arches []string) (bool, error) {
	pkg := wire.AgentPackages[agent]
	if pkg == "" || !wire.AgentVersionRE.MatchString(version) {
		return false, fmt.Errorf("invalid agent %s %s", agent, version)
	}
	have := s.agentArtifacts(agent, version)
	fetched := false
	for _, arch := range arches {
		if slices.ContainsFunc(have, func(a wire.AgentArtifact) bool { return a.Arch == arch }) {
			continue
		}
		s.log.Printf("fetching %s %s for linux/%s from npm", agent, version, arch)
		a, err := s.fetchAgentPackage(ctx, agent, pkg, version, arch)
		if err != nil {
			return fetched, fmt.Errorf("%s %s for linux/%s: %w", agent, version, arch, err)
		}
		have = append(have, a)
		data, _ := json.MarshalIndent(have, "", "  ")
		if err = fsutil.WritePrivateFile(filepath.Join(s.agentDir(agent, version), "manifest.json"), append(data, '\n')); err != nil {
			return fetched, err
		}
		fetched = true
	}
	return fetched, nil
}

func (s *Server) fetchAgentPackage(ctx context.Context, agent, pkg, version, arch string) (wire.AgentArtifact, error) {
	name, spec, err := platformPackage(ctx, pkg, version, arch)
	if err != nil {
		return wire.AgentArtifact{}, err
	}
	var dist struct {
		Dist struct {
			Tarball   string `json:"tarball"`
			Integrity string `json:"integrity"`
		} `json:"dist"`
	}
	if err = npmGet(ctx, name, spec, &dist); err != nil {
		return wire.AgentArtifact{}, err
	}
	if dist.Dist.Tarball == "" || !strings.HasPrefix(dist.Dist.Integrity, "sha512-") {
		return wire.AgentArtifact{}, fmt.Errorf("npm names no tarball with a sha512 integrity for %s@%s", name, spec)
	}
	dst := filepath.Join(s.agentDir(agent, version), "linux-"+arch+".tgz")
	a := wire.AgentArtifact{Agent: agent, Version: version, Arch: arch}
	if a.SHA256, a.Size, a.Entry, err = downloadPackage(ctx, dist.Dist.Tarball, dist.Dist.Integrity, dst, agent); err != nil {
		return wire.AgentArtifact{}, err
	}
	return a, nil
}

// platformPackage names the npm package, and its version, holding the
// agent's binary for linux/arch.
func platformPackage(ctx context.Context, pkg, version, arch string) (string, string, error) {
	var manifest struct {
		Optional map[string]string `json:"optionalDependencies"`
	}
	if err := npmGet(ctx, pkg, version, &manifest); err != nil {
		return "", "", err
	}
	key := pkg + "-linux-" + npmArch[arch]
	spec, ok := manifest.Optional[key]
	if !ok {
		return "", "", fmt.Errorf("%s@%s has no package for linux/%s (%s)", pkg, version, arch, key)
	}
	if alias, found := strings.CutPrefix(spec, "npm:"); found { // npm:@openai/codex@0.179.0-linux-x64
		at := strings.LastIndex(alias, "@")
		if at <= 0 {
			return "", "", fmt.Errorf("unreadable package alias %q", spec)
		}
		return alias[:at], alias[at+1:], nil
	}
	return key, spec, nil
}

// npmGet reads a package version's manifest from the registry.
func npmGet(ctx context.Context, name, version string, v any) error {
	u := npmRegistry() + "/" + strings.Replace(url.PathEscape(name), "%40", "@", 1) + "/" + url.PathEscape(version)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("npm has no %s@%s", name, version)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("npm answered %s for %s@%s", resp.Status, name, version)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(v)
}

// npmLatest is the version npm's latest tag names.
func npmLatest(ctx context.Context, pkg string) (string, error) {
	var manifest struct {
		Version string `json:"version"`
	}
	if err := npmGet(ctx, pkg, "latest", &manifest); err != nil {
		return "", err
	}
	if !wire.AgentVersionRE.MatchString(manifest.Version) {
		return "", fmt.Errorf("npm's latest %s is %q", pkg, manifest.Version)
	}
	return manifest.Version, nil
}

// downloadPackage saves the tarball at u to dst when it matches the
// integrity npm published, and finds the agent's executable in it.
func downloadPackage(ctx context.Context, u, integrity, dst, agent string) (sum string, size int64, entry string, err error) {
	want, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(integrity, "sha512-"))
	if err != nil {
		return "", 0, "", fmt.Errorf("unreadable integrity %q", integrity)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", 0, "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", 0, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, "", fmt.Errorf("download %s: %s", u, resp.Status)
	}
	if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return "", 0, "", err
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return "", 0, "", err
	}
	defer os.Remove(tmp)
	s256, s512 := sha256.New(), sha512.New()
	counted := &countingWriter{}
	body := io.TeeReader(io.LimitReader(resp.Body, maxAgentPackage), io.MultiWriter(out, s256, s512, counted))
	entry, err = packageEntry(body, agent)
	if err == nil {
		_, err = io.Copy(io.Discard, body) // the rest, for the digests
	}
	if syncErr := out.Sync(); err == nil {
		err = syncErr
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil && !hashEqual(s512, want) {
		err = errors.New("the download does not match npm's integrity")
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		return "", 0, "", err
	}
	return hex.EncodeToString(s256.Sum(nil)), counted.n, entry, nil
}

type countingWriter struct{ n int64 }

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n += int64(len(p))
	return len(p), nil
}

func hashEqual(h hash.Hash, want []byte) bool { return bytes.Equal(h.Sum(nil), want) }

// packageEntry reads a package tarball and names the agent's executable:
// the entrypoint of Codex's vendor manifest
// (package/vendor/<target>/codex-package.json), or package/<agent>.
func packageEntry(r io.Reader, agent string) (string, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return "", err
	}
	tr := tar.NewReader(zr)
	files := map[string]bool{}
	var vendorEntry string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		name := path.Clean(h.Name)
		if h.Typeflag != tar.TypeReg {
			continue
		}
		files[name] = true
		if path.Base(name) == "codex-package.json" && strings.HasPrefix(name, "package/vendor/") && h.Size < 1<<20 {
			var layout struct {
				Entrypoint string `json:"entrypoint"`
			}
			data, _ := io.ReadAll(tr)
			if json.Unmarshal(data, &layout) == nil && layout.Entrypoint != "" && !strings.Contains(layout.Entrypoint, "..") {
				vendorEntry = path.Join(path.Dir(name), layout.Entrypoint)
			}
		}
	}
	_, _ = io.Copy(io.Discard, zr)
	for _, candidate := range []string{vendorEntry, "package/" + agent} {
		if candidate != "" && files[candidate] {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("the package holds no %s executable", agent)
}

// serveAgent sends a machine one agent package.
func (s *Server) serveAgent(_ context.Context, l *link, in *wire.Incoming) {
	var h wire.AgentHeader
	if err := in.Decode(&h); err != nil {
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "invalid agent header"))
		return
	}
	if _, ok := s.agentArtifact(h.Agent, h.Version, h.Arch); !ok {
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "the control plane has no %s %s for linux/%s", h.Agent, h.Version, h.Arch))
		return
	}
	f, err := os.Open(filepath.Join(s.agentDir(h.Agent, h.Version), "linux-"+h.Arch+".tgz"))
	if err != nil {
		in.Refuse(wire.Errorf(wire.ReasonUnavailable, "open the package: %v", err))
		return
	}
	defer f.Close()
	if in.Accept() != nil {
		in.Close()
		return
	}
	if _, err = io.Copy(in, f); err != nil {
		s.log.Printf("%s: send %s %s: %v", l.machine.Name, h.Agent, h.Version, err)
	}
	in.Close()
}

// pruneAgents removes the versions of agent other than keep.
func (s *Server) pruneAgents(agent string, keep ...string) {
	entries, _ := os.ReadDir(filepath.Join(s.home, "agents", agent))
	for _, e := range entries {
		if e.IsDir() && !slices.Contains(keep, e.Name()) {
			_ = os.RemoveAll(filepath.Join(s.home, "agents", agent, e.Name()))
		}
	}
}
