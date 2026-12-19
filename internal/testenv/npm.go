package testenv

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// NPM is a fake npm registry with Codex and Claude Code laid out as the
// real ones are: a main package naming one package per platform, whose
// executable is a shell script that reports its version and otherwise
// runs Agent (a fake agent CLI).
type NPM struct {
	URL   string
	Agent string
	mu    sync.Mutex
	// latest is each main package's latest version.
	latest map[string]string
	// Broken versions install but exit at once; Missing ones npm lacks.
	broken, missing map[string]bool
	tarballs        int
}

var npmTriples = map[string]string{"x64": "x86_64-unknown-linux-musl", "arm64": "aarch64-unknown-linux-musl"}

// StartNPM serves a fake registry until the test ends.
func StartNPM(t testing.TB, agent string) *NPM {
	n := &NPM{Agent: agent, latest: map[string]string{}, broken: map[string]bool{}, missing: map[string]bool{}}
	server := httptest.NewServer(http.HandlerFunc(n.serve))
	t.Cleanup(server.Close)
	n.URL = server.URL
	return n
}

// SetLatest makes version the latest of an agent (codex or claude).
func (n *NPM) SetLatest(agent, version string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.latest[agent] = version
}

// Break makes a version's executable exit at once; Remove makes npm lack it.
func (n *NPM) Break(version string)  { n.mu.Lock(); n.broken[version] = true; n.mu.Unlock() }
func (n *NPM) Remove(version string) { n.mu.Lock(); n.missing[version] = true; n.mu.Unlock() }

// Tarballs counts the package downloads.
func (n *NPM) Tarballs() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.tarballs
}

func (n *NPM) serve(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if rest, ok := strings.CutPrefix(r.URL.Path, "/-/"); ok { // -/AGENT/VERSION/ARCH
		parts := strings.Split(rest, "/")
		if len(parts) != 3 {
			http.NotFound(w, r)
			return
		}
		n.tarballs++
		_, _ = w.Write(n.tarball(parts[0], parts[1], parts[2]))
		return
	}
	at := strings.LastIndex(r.URL.Path, "/")
	name, version := strings.TrimPrefix(r.URL.Path[:at], "/"), r.URL.Path[at+1:]
	var agent, main string
	switch {
	case strings.HasPrefix(name, "@openai/codex"):
		agent, main = "codex", "@openai/codex"
	case strings.HasPrefix(name, "@anthropic-ai/claude-code"):
		agent, main = "claude", "@anthropic-ai/claude-code"
	default:
		http.NotFound(w, r)
		return
	}
	if version == "latest" {
		version = n.latest[agent]
	}
	base, arch := version, ""
	if agent == "codex" {
		base, arch, _ = strings.Cut(version, "-linux-")
	} else if a, ok := strings.CutPrefix(name, main+"-linux-"); ok {
		arch = a
	}
	if base == "" || n.missing[base] {
		http.Error(w, `{"error":"version not found"}`, http.StatusNotFound)
		return
	}
	var answer any
	if arch == "" { // the main package
		optional := map[string]string{}
		for _, a := range []string{"x64", "arm64"} {
			if agent == "codex" {
				optional[main+"-linux-"+a] = "npm:" + main + "@" + base + "-linux-" + a
			} else {
				optional[main+"-linux-"+a] = base
			}
		}
		answer = map[string]any{"name": main, "version": base, "optionalDependencies": optional}
	} else {
		data := n.tarball(agent, base, arch)
		sum := sha512.Sum512(data)
		answer = map[string]any{"name": name, "version": version, "dist": map[string]string{
			"tarball":   fmt.Sprintf("%s/-/%s/%s/%s", n.URL, agent, base, arch),
			"integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:]),
		}}
	}
	_ = json.NewEncoder(w).Encode(answer)
}

func (n *NPM) tarball(agent, version, arch string) []byte {
	report := "codex-cli " + version
	if agent == "claude" {
		report = version + " (Claude Code)"
	}
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = --version ]; then echo %q; exit 0; fi\n%sexec %q \"$@\"\n",
		report, map[bool]string{true: "exit 7\n"}[n.broken[version]], n.Agent)
	files := map[string]string{"package/package.json": `{"name":"fake"}`}
	if agent == "codex" {
		vendor := "package/vendor/" + npmTriples[arch]
		files[vendor+"/codex-package.json"] = `{"layoutVersion":1,"entrypoint":"bin/codex"}`
		files[vendor+"/bin/codex"] = script
	} else {
		files["package/claude"] = script
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, name := range slices.Sorted(maps.Keys(files)) { // the same bytes every time
		body := files[name]
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}
