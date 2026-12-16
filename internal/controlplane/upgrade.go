package controlplane

import (
	"context"
	"crypto/rand"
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
			return fmt.Errorf("this control plane runs without its supervisor (jara cp run), so it cannot upgrade itself")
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
		go func() {
			time.Sleep(200 * time.Millisecond) // the answer reaches the owner
			s.upgrading.Store(true)
			s.shutdown()
		}()
		return nil
	}
	return fmt.Errorf("unknown command %q", r.Command)
}

// publishSelf publishes the release this control plane runs, when it was
// installed by an upgrade and is not published yet, so the workers follow.
func (s *Server) publishSelf(ctx context.Context) {
	version := buildinfo.Version()
	if readVersion(s.home, "current") != version {
		return
	}
	releases, err := s.store.Releases(ctx)
	if err != nil {
		return
	}
	for _, r := range releases {
		if _, ok := r.ArtifactFor("linux", runtime.GOARCH); ok && r.Version == version {
			return
		}
	}
	err = s.releaseAdmin(ctx, AdminRequest{Command: "release-publish", Target: version,
		Value: filepath.Join(versionsDir(s.home), version, "jara")}, &AdminAnswer{})
	if err != nil {
		s.log.Printf("publish release %s: %v", version, err)
	}
}

// upgradeCommand is jara cp upgrade VERSION BINARY: it checks the binary
// and the store's migrations on a copy, installs it and has the supervisor
// switch to it.
func upgradeCommand(home string, args []string, out io.Writer) error {
	if len(args) != 2 {
		return fmt.Errorf("use jara cp upgrade VERSION BINARY")
	}
	version, binary := args[0], args[1]
	if !cpstore.VersionRE.MatchString(version) {
		return fmt.Errorf("invalid version %q", version)
	}
	running, err := Admin(home, AdminRequest{Command: "version"})
	if err != nil {
		return err
	}
	if running.Value == version {
		fmt.Fprintf(out, "The control plane already runs %s.\n", version)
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
		return fmt.Errorf("version %s cannot use this store, so nothing changed: %v\n%s", version, err, result)
	}
	fmt.Fprintf(out, "Version %s migrated a copy of the store.\n", version)
	installed := filepath.Join(versionsDir(home), version, "jara")
	if _, _, err = copyArtifact(binary, installed); err != nil {
		return err
	}
	if err = os.Chmod(installed, 0700); err != nil {
		return err
	}
	if _, err = Admin(home, AdminRequest{Command: "upgrade", Target: version}); err != nil {
		return err
	}
	fmt.Fprintf(out, "Upgrading from %s to %s…\n", running.Value, version)
	deadline := time.Now().Add(upgradeHealthy + 30*time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(time.Second)
		a, err := Admin(home, AdminRequest{Command: "version"})
		if err != nil {
			continue
		}
		switch {
		case a.Value == version:
			fmt.Fprintf(out, "The control plane runs %s; workers update to it one at a time (jara cp releases).\n", version)
			return nil
		case readVersion(home, "current") != version:
			return fmt.Errorf("version %s did not come up; the control plane went back to %s on the store as it was", version, a.Value)
		}
	}
	return fmt.Errorf("the control plane did not answer after the upgrade; see its log")
}

// checkCommand is jara cp _check DIR, run by the new version on a copy.
func checkCommand(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("use jara cp _check DIR")
	}
	return cpstore.Check(args[0])
}
