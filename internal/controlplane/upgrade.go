package controlplane

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

// upgradeAdmin serves version, store-copy (a consistent copy of the store
// in r.Value, under the control plane's directory) and upgrade (to the
// release installed as versions/<r.Target>/jara).
func (s *Server) upgradeAdmin(ctx context.Context, r AdminRequest, a *AdminAnswer) error {
	switch r.Command {
	case "version":
		a.Value = buildinfo.Version()
		return nil
	case "store-copy":
		dir := filepath.Clean(r.Value)
		if !strings.HasPrefix(dir, filepath.Join(s.home, "checks")+string(filepath.Separator)) {
			return fmt.Errorf("a store copy goes under %s", filepath.Join(s.home, "checks"))
		}
		return s.store.CopyTo(ctx, dir)
	case "upgrade":
		if os.Getenv(supervisedEnv) != "1" {
			return fmt.Errorf("this control plane runs without its supervisor (jara-cp run), so it cannot upgrade itself")
		}
		if !cpstore.VersionRE.MatchString(r.Target) || r.Target == buildinfo.Version() {
			return fmt.Errorf("invalid version %q", r.Target)
		}
		if _, err := os.Stat(filepath.Join(versionsDir(s.home), r.Target, "jara")); err != nil {
			return fmt.Errorf("version %s is not installed: %w", r.Target, err)
		}
		if err := writeVersion(s.home, "pending", r.Target); err != nil {
			return err
		}
		s.log.Printf("stopping to upgrade to %s", r.Target)
		// Windows opened meanwhile wait for the new version.
		_ = os.WriteFile(filepath.Join(s.home, "upgrading"), nil, 0600)
		for _, l := range s.linkedClients() {
			if control := l.control.Load(); control != nil {
				_ = control.Notify(wire.MethodCPUpgrading, nil)
			}
		}
		go func() {
			time.Sleep(200 * time.Millisecond) // the answer reaches the owner
			s.upgrading.Store(true)
			s.shutdown()
		}()
		return nil
	}
	return fmt.Errorf("unknown command %q", r.Command)
}

// ArtifactsEnv names the directory holding this version's Jara binaries
// for every platform (jara-linux-amd64, jara-linux-arm64), which the
// control plane publishes for its machines; default: its own directory.
const ArtifactsEnv = "JARA_CP_ARTIFACTS"

// publishSelf publishes the version this control plane runs, when it is not
// published yet, so the workers follow it and clients are offered it: its
// own binary, and the binaries for the other platforms beside it. A build
// without a version (dev) is not published.
func (s *Server) publishSelf(ctx context.Context) {
	version := buildinfo.Version()
	if version == "dev" {
		return
	}
	releases, err := s.store.Releases(ctx)
	if err != nil {
		return
	}
	published := map[string]bool{}
	for _, r := range releases {
		for _, a := range r.Artifacts {
			if r.Version == version && a.OS == "linux" {
				published[a.Arch] = true
			}
		}
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	dir := os.Getenv(ArtifactsEnv)
	if dir == "" {
		dir = filepath.Dir(self)
	}
	for arch, binary := range selfArtifacts(self, dir, runtime.GOARCH) {
		if published[arch] {
			continue
		}
		err = s.releaseAdmin(ctx, AdminRequest{Command: "release-publish", Target: version, Value: binary, Key: arch}, &AdminAnswer{})
		if err != nil {
			s.log.Printf("publish release %s for linux/%s: %v", version, arch, err)
		}
	}
}

// upgradeCommand is jara-cp upgrade VERSION BINARY: it checks the binary
// and the store's migrations on a copy, installs it and has the supervisor
// switch to it.
func upgradeCommand(home string, args []string, out io.Writer) error {
	if len(args) != 2 {
		return termout.Usage("jara-cp upgrade VERSION BINARY")
	}
	version, binary := args[0], args[1]
	if !cpstore.VersionRE.MatchString(version) {
		return fmt.Errorf("invalid version %q", version)
	}
	running, err := Admin(home, AdminRequest{Command: "version"})
	if err != nil {
		return err
	}
	p := termout.New(out)
	if running.Value == version {
		p.Success("The control plane already runs %s", version)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	reported, err := exec.CommandContext(ctx, binary, "_version").Output()
	cancel()
	if got := strings.TrimSpace(string(reported)); err != nil || got != version {
		return fmt.Errorf("%s reports version %q (%v), not %s", binary, got, err, version)
	}
	raw := make([]byte, 6)
	_, _ = rand.Read(raw)
	check := filepath.Join(home, "checks", hex.EncodeToString(raw))
	defer os.RemoveAll(check)
	if _, err = Admin(home, AdminRequest{Command: "store-copy", Value: check}); err != nil {
		return fmt.Errorf("copy the store: %w", err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 5*time.Minute)
	result, err := exec.CommandContext(ctx, binary, "cp", "_check", check).CombinedOutput()
	cancel()
	if err != nil {
		var hints []string
		if text := strings.TrimSpace(string(result)); text != "" {
			hints = strings.Split(text, "\n")
		}
		return termout.Wrap(err, "Version "+version+" cannot use this store, so nothing changed", hints...)
	}
	p.Success("Version %s migrated a copy of the store", version)
	installed := filepath.Join(versionsDir(home), version, "jara")
	if _, _, err = copyArtifact(binary, installed, false); err != nil {
		return err
	}
	if err = os.Chmod(installed, 0700); err != nil {
		return err
	}
	if _, err = Admin(home, AdminRequest{Command: "upgrade", Target: version}); err != nil {
		return err
	}
	p.Info("Upgrading from %s to %s…", running.Value, version)
	deadline := time.Now().Add(upgradeHealthy + 30*time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(time.Second)
		a, err := Admin(home, AdminRequest{Command: "version"})
		if err != nil {
			continue
		}
		switch {
		case a.Value == version:
			p.Success("The control plane runs %s", version)
			p.Hint("Workers update to it one at a time; follow them with `jara-cp release`.")
			return nil
		case readVersion(home, "current") != version:
			return termout.Fail("Version "+version+" did not come up; the control plane went back to "+a.Value+" on the store as it was",
				"Its log says why: `docker logs jara-cp`, or `journalctl -u jara-cp`")
		}
	}
	return termout.Fail("The control plane did not answer after the upgrade",
		"Its log says why: `docker logs jara-cp`, or `journalctl -u jara-cp`")
}

// checkCommand is jara cp _check DIR, run by the new version on a copy.
func checkCommand(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("use jara cp _check DIR")
	}
	return cpstore.Check(args[0])
}

// selfArtifacts are the binaries of the running version by architecture:
// those in dir when this platform's there is the running binary, which
// otherwise (after jara-cp upgrade it runs from versions/, with the image's
// old binaries in dir) is the only one.
func selfArtifacts(self, dir, goarch string) map[string]string {
	out := map[string]string{goarch: self}
	if !sameContent(self, filepath.Join(dir, "jara-linux-"+goarch)) {
		return out
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if binary := filepath.Join(dir, "jara-linux-"+arch); fileExists(binary) {
			out[arch] = binary
		}
	}
	return out
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// sameContent says whether the files at a and b hold the same bytes.
func sameContent(a, b string) bool {
	sum := func(path string) string {
		f, err := os.Open(path)
		if err != nil {
			return ""
		}
		defer f.Close()
		h := sha256.New()
		if _, err = io.Copy(h, f); err != nil {
			return ""
		}
		return hex.EncodeToString(h.Sum(nil))
	}
	x := sum(a)
	return x != "" && x == sum(b)
}
