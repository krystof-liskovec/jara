package machine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// update installs what the control plane names, the agent versions and a
// release, then exits for the supervisor to start the new version;
// the control plane stopped this worker's sessions first.
func (s *sessions) update(ctx context.Context, p wire.UpdateParams) error {
	if os.Getenv(supervisedEnv) != "1" {
		return wire.Errorf(wire.ReasonNotPermitted, "this worker runs without its supervisor (jara worker run), so it cannot update itself")
	}
	binary := p.Version != "" && p.Version != buildinfo.Version()
	if binary && (!cpstore.VersionRE.MatchString(p.Version) || p.Name == "" || strings.ContainsAny(p.Name, "/\\")) {
		return &wire.Error{Code: wire.CodeInvalidParams, Message: "invalid release"}
	}
	if err := expectAgents(s.dir, p.Agents); err != nil {
		return err
	}
	if len(p.AgentArtifacts) > 0 {
		previous, changed, err := installAgents(ctx, s.dir, p.AgentArtifacts, s.fetchAgent)
		if err != nil {
			return err
		}
		if changed { // the restarted worker checks them, or goes back
			if err = writeAgents(agentsTrialPath(s.dir), previous); err != nil {
				return err
			}
		}
	}
	if binary {
		if err := s.installRelease(ctx, p); err != nil {
			return err
		}
		s.logger.Printf("installed %s; restarting into it", p.Version)
	} else {
		s.logger.Printf("installed the agents the control plane names; restarting")
	}
	go func() {
		time.Sleep(200 * time.Millisecond) // the answer reaches the control plane
		os.Exit(exitUpdated)
	}()
	return nil
}

// installRelease fetches the release's artifact, checks it and makes it
// the version the supervisor starts.
func (s *sessions) installRelease(ctx context.Context, p wire.UpdateParams) error {
	dir := filepath.Join(versionsDir(s.dir), p.Version)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	binary := filepath.Join(dir, "jara")
	if !sameFile(binary, p.Size, p.SHA256) { // installed before: not again
		if err := s.fetchRelease(p, binary); err != nil {
			return err
		}
	}
	checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	reported, err := exec.CommandContext(checkCtx, binary, "_version").Output()
	cancel()
	if got := strings.TrimSpace(string(reported)); err != nil || got != p.Version {
		return fmt.Errorf("the new binary reports version %q (%v), not %s", got, err, p.Version)
	}
	if err = writeVersion(s.dir, "previous", readVersion(s.dir, "current")); err != nil {
		return err
	}
	return writeVersion(s.dir, "current", p.Version)
}

// fetchRelease downloads the release's artifact to binary, compressed on
// the way when the control plane can, and checks it against the manifest.
func (s *sessions) fetchRelease(p wire.UpdateParams, binary string) error {
	session := s.cp.link.Load()
	if session == nil {
		return fmt.Errorf("not linked")
	}
	stream, err := session.Open(wire.ReleaseHeader{Type: wire.StreamRelease, Version: p.Version, Name: p.Name, Encoding: wire.EncodingZstd})
	if err != nil {
		return fmt.Errorf("fetch %s: %w", p.Name, err)
	}
	defer stream.Close()
	artifact, err := wire.ReleaseReader(stream)
	if err != nil {
		return fmt.Errorf("fetch %s: %w", p.Name, err)
	}
	defer artifact.Close()
	tmp := binary + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	sum := sha256.New()
	size, err := io.Copy(io.MultiWriter(out, sum), io.LimitReader(artifact, p.Size+1))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil && (size != p.Size || hex.EncodeToString(sum.Sum(nil)) != p.SHA256) {
		err = fmt.Errorf("%s does not match the release's manifest", p.Name)
	}
	if err == nil {
		err = os.Rename(tmp, binary)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// sameFile says whether the file at path has the size and SHA-256.
func sameFile(path string, size int64, sha string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() != size {
		return false
	}
	sum := sha256.New()
	_, err = io.Copy(sum, f)
	return err == nil && hex.EncodeToString(sum.Sum(nil)) == sha
}

// fetchAgent opens an agent package from the control plane.
func (s *sessions) fetchAgent(a wire.AgentArtifact) (io.ReadCloser, error) {
	session := s.cp.link.Load()
	if session == nil {
		return nil, fmt.Errorf("not linked")
	}
	return session.Open(wire.AgentHeader{Type: wire.StreamAgent, Agent: a.Agent, Version: a.Version, Arch: a.Arch})
}

// confirmVersion records that this version linked, so its supervisor keeps it.
func confirmVersion(dir string) {
	if os.Getenv(supervisedEnv) == "1" {
		_ = writeVersion(dir, "confirmed", buildinfo.Version())
	}
}
