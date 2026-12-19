package controlplane

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"

	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// releaseAdmin publishes and lists releases: release-publish copies the
// binary at r.Value as release r.Target's artifact for linux and the
// architecture r.Key (default: this machine's).
func (s *Server) releaseAdmin(ctx context.Context, r AdminRequest, a *AdminAnswer) error {
	switch r.Command {
	case "releases":
		releases, err := s.store.Releases(ctx)
		a.Releases = releases
		if err == nil {
			a.Updates, err = s.store.Updates(ctx)
		}
		if pins, pinErr := s.agentPins(ctx); pinErr == nil {
			var parts []string
			for _, agent := range slices.Sorted(mapKeys(pins)) {
				parts = append(parts, agent+" "+pins[agent])
			}
			a.Value = strings.Join(parts, ", ")
		}
		return err
	case "release-publish":
		arch := r.Key
		if arch == "" {
			arch = runtime.GOARCH
		}
		if arch != "amd64" && arch != "arm64" {
			return fmt.Errorf("unsupported architecture %q: amd64 or arm64", arch)
		}
		if !cpstore.VersionRE.MatchString(r.Target) {
			return fmt.Errorf("invalid version %q", r.Target)
		}
		if arch == runtime.GOARCH && runtime.GOOS == "linux" {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			out, err := exec.CommandContext(ctx, r.Value, "_version").Output()
			cancel()
			if err != nil || strings.TrimSpace(string(out)) != r.Target {
				return fmt.Errorf("%s does not report version %s (%q, %v); build it with -ldflags \"-X krystof.liskovec/jara/internal/buildinfo.release=%s\"",
					r.Value, r.Target, strings.TrimSpace(string(out)), err, r.Target)
			}
		}
		artifact := cpstore.Artifact{Name: "jara-linux-" + arch, OS: "linux", Arch: arch}
		var err error
		// A version jara cp upgrade installed is linked, not copied.
		installed := strings.HasPrefix(filepath.Clean(r.Value), versionsDir(s.home)+string(filepath.Separator))
		if artifact.SHA256, artifact.Size, err = copyArtifact(r.Value, filepath.Join(s.store.ReleaseDir(r.Target), artifact.Name), installed); err != nil {
			return err
		}
		if err = s.store.AddArtifact(ctx, r.Target, artifact, "owner"); err != nil {
			return err
		}
		s.log.Printf("release %s published for linux/%s", r.Target, arch)
		s.announce(ctx, artifact)
		s.pruneReleases(ctx)
		return nil
	case "release-retry":
		p, err := s.updatePlan(ctx)
		if err != nil || p.label == "" {
			return errors.Join(err, errors.New("no release published and no agent versions pinned"))
		}
		n, err := s.store.RetryUpdates(ctx, p.label)
		a.Value = fmt.Sprintf("Retrying %s on %d worker(s) whose update failed.", p.label, n)
		return err
	case "release-force":
		var err error
		a.Value, err = s.forceUpdate(ctx, r.Target)
		return err
	}
	return fmt.Errorf("unknown command %q", r.Command)
}

// releaseFor names the newest release, and its artifact for a platform.
func (s *Server) releaseFor(ctx context.Context, os, arch string) wire.Release {
	out := wire.Release{Version: buildinfo.Version(), MinLinkVersion: wire.MinLinkVersion}
	if pins, err := s.agentPins(ctx); err == nil && len(pins) > 0 {
		out.Agents = pins
		out.AgentArtifacts = s.agentArtifactsFor(pins, arch)
	}
	releases, err := s.store.Releases(ctx)
	if err != nil || len(releases) == 0 {
		return out
	}
	out.Version = releases[0].Version
	if a, ok := releases[0].ArtifactFor(os, arch); ok {
		out.Artifact = &wire.UpdateParams{Version: releases[0].Version, Name: a.Name, SHA256: a.SHA256, Size: a.Size}
	}
	return out
}

// announce tells the linked clients of the platform about a new artifact of
// the newest release; workers are updated by the rollout instead.
func (s *Server) announce(ctx context.Context, a cpstore.Artifact) {
	releases, err := s.store.Releases(ctx)
	if err != nil || len(releases) == 0 {
		return
	}
	if _, ok := releases[0].ArtifactFor(a.OS, a.Arch); !ok {
		return // published for an older release
	}
	for _, l := range s.linkedClients() {
		m, err := s.store.Machine(ctx, l.machine.ID)
		if err != nil || m.OS != a.OS || m.Arch != a.Arch {
			continue
		}
		if control := l.control.Load(); control != nil {
			_ = control.Notify(wire.MethodReleaseAvailable, wire.UpdateParams{Version: releases[0].Version, Name: a.Name, SHA256: a.SHA256, Size: a.Size})
		}
	}
}

// copyArtifact copies src to dst, returning its SHA-256 and size. With
// link it hard-links src instead when it can: only for a file the control
// plane installed itself, which nothing changes in place.
func copyArtifact(src, dst string, link bool) (string, int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer in.Close()
	if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return "", 0, err
	}
	tmp := dst + ".tmp"
	_ = os.Remove(tmp)
	sum := sha256.New()
	var size int64
	if link && os.Link(src, tmp) == nil {
		size, err = io.Copy(sum, in)
	} else {
		var out *os.File
		if out, err = os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600); err != nil {
			return "", 0, err
		}
		size, err = io.Copy(io.MultiWriter(out, sum), in)
		if err == nil {
			err = out.Sync()
		}
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}
	return hex.EncodeToString(sum.Sum(nil)), size, nil
}

// serveRelease sends a machine one artifact of a release.
func (s *Server) serveRelease(ctx context.Context, l *link, in *wire.Incoming) {
	var h wire.ReleaseHeader
	if err := in.Decode(&h); err != nil || !cpstore.VersionRE.MatchString(h.Version) {
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "invalid release header"))
		return
	}
	releases, err := s.store.Releases(ctx)
	if err != nil {
		in.Refuse(wire.Errorf(wire.ReasonUnavailable, "read the releases: %v", err))
		return
	}
	for _, r := range releases {
		if r.Version != h.Version {
			continue
		}
		for _, a := range r.Artifacts {
			if a.Name != h.Name {
				continue
			}
			path := filepath.Join(s.store.ReleaseDir(r.Version), a.Name)
			if h.Encoding == wire.EncodingZstd {
				if compressed, err := compressedArtifact(path); err == nil {
					path = compressed
				} else {
					s.log.Printf("compress release %s %s: %v", h.Version, a.Name, err)
				}
			}
			f, err := os.Open(path)
			if err != nil {
				in.Refuse(wire.Errorf(wire.ReasonUnavailable, "open the artifact: %v", err))
				return
			}
			defer f.Close()
			if in.Accept() != nil {
				in.Close()
				return
			}
			if _, err = io.Copy(in, f); err != nil {
				s.log.Printf("%s: send release %s: %v", l.machine.Name, h.Version, err)
			}
			in.Close()
			return
		}
	}
	in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "release %s has no artifact %s", h.Version, h.Name))
}

// compressMu serializes compressing artifacts.
var compressMu sync.Mutex

// compressedArtifact returns the zstd-compressed copy of the artifact at
// path, beside it, compressing it on first use: a Jara binary shrinks to
// about a third.
func compressedArtifact(path string) (string, error) {
	compressed := path + ".zst"
	compressMu.Lock()
	defer compressMu.Unlock()
	if _, err := os.Stat(compressed); err == nil {
		return compressed, nil
	}
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer in.Close()
	tmp := compressed + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	encoder, err := zstd.NewWriter(out, zstd.WithEncoderLevel(zstd.SpeedBestCompression), zstd.WithEncoderConcurrency(1))
	if err == nil {
		_, err = io.Copy(encoder, in)
		if closeErr := encoder.Close(); err == nil {
			err = closeErr
		}
	}
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp, compressed)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return compressed, nil
}

// keepReleases is how many of the newest releases the control plane keeps:
// the one machines update to, and the one before it.
const keepReleases = 2

// pruneReleases removes the releases older than the newest keepReleases,
// except the one this control plane runs.
func (s *Server) pruneReleases(ctx context.Context) {
	releases, err := s.store.Releases(ctx) // newest first
	if err != nil {
		return
	}
	for i, r := range releases {
		if i < keepReleases || r.Version == buildinfo.Version() {
			continue
		}
		if err = s.store.DeleteRelease(ctx, r.Version); err != nil {
			s.log.Printf("remove release %s: %v", r.Version, err)
			continue
		}
		s.log.Printf("removed the old release %s", r.Version)
	}
}
