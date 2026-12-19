package controlplane

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/term"

	"krystof.liskovec/jara/internal/claudelogin"
	"krystof.liskovec/jara/internal/wire"
)

// signInClaude runs Claude Code's sign-in in this terminal and returns its
// token, or "" when no Claude Code is at hand to run it.
func signInClaude(home string) (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", nil
	}
	claude, cleanup, err := claudeForSignIn(home)
	if err != nil || claude == "" {
		return "", err
	}
	defer cleanup()
	return claudelogin.SetupToken(context.Background(), claude, claudelogin.Env(false),
		claudelogin.Terminal{Out: os.Stdout, In: os.Stdin})
}

// claudeForSignIn is a Claude Code to run: one on PATH, else the newest
// package the control plane keeps for this platform, unpacked for the
// sign-in and removed by cleanup.
func claudeForSignIn(home string) (claude string, cleanup func(), err error) {
	if p, err := exec.LookPath("claude"); err == nil {
		return p, func() {}, nil
	}
	root := filepath.Join(home, "agents", "claude")
	entries, _ := os.ReadDir(root)
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return modTime(root, b.Name()) - modTime(root, a.Name()) })
	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		var artifacts []wire.AgentArtifact
		data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if err != nil || json.Unmarshal(data, &artifacts) != nil {
			continue
		}
		for _, a := range artifacts {
			if a.Arch != runtime.GOARCH || a.Entry == "" {
				continue
			}
			tmp, err := os.MkdirTemp("", "jara-claude-")
			if err != nil {
				return "", nil, err
			}
			bin := filepath.Join(tmp, "claude")
			if err = extractEntry(filepath.Join(dir, "linux-"+a.Arch+".tgz"), a.Entry, bin); err != nil {
				os.RemoveAll(tmp)
				return "", nil, fmt.Errorf("unpack Claude Code %s: %w", a.Version, err)
			}
			return bin, func() { os.RemoveAll(tmp) }, nil
		}
	}
	return "", func() {}, nil
}

func modTime(root, name string) int {
	info, err := os.Stat(filepath.Join(root, name))
	if err != nil {
		return 0
	}
	return int(info.ModTime().Unix())
}

// extractEntry writes the file entry of a gzip'd tarball to dst.
func extractEntry(tgz, entry, dst string) error {
	f, err := os.Open(tgz)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("no %s in the package", entry)
		}
		if err != nil {
			return err
		}
		if path.Clean(h.Name) != entry || h.Typeflag != tar.TypeReg {
			continue
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0700)
		if err != nil {
			return err
		}
		if _, err = io.Copy(out, tr); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	}
}

// validSetupToken reports whether token looks like one from claude
// setup-token.
func validSetupToken(token string) bool {
	return token != "" && !strings.ContainsAny(token, " \t\r\n")
}

// clientSetsClaudeToken: the one credential a client may set, the Claude
// Code token it signed in for with jara auth claude.
func clientSetsClaudeToken(r AdminRequest) bool {
	return r.Command == "credential-set" && r.Target == "claude" && r.Role == "setup-token" && validSetupToken(r.Value)
}
