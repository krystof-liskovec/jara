package machine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/fsutil"
)

// A worker runs under a supervisor (jara worker run), which starts the
// release installed in the machine directory, or itself:
//
//	versions/<version>/jara   an installed release
//	versions/current          the version to run ("" or missing: itself)
//	versions/previous         the version to go back to
//	versions/confirmed        the last version that linked to the CP
//
// Other installed versions are removed when the supervisor starts a worker.
//
// A worker that installed an update exits with exitUpdated; the supervisor
// starts the new version. One whose machine joined again (jara join
// --replace) exits with exitRejoined once it handed its sessions over; the
// supervisor starts it on the new join. One that exits before it ever
// linked is rolled back to the previous version.
const (
	exitUpdated   = 75
	exitRejoined  = 76 // the machine joined again: start on the new join
	supervisedEnv = "JARA_SUPERVISED"
)

func versionsDir(dir string) string { return filepath.Join(dir, "versions") }

func readVersion(dir, name string) string {
	data, _ := os.ReadFile(filepath.Join(versionsDir(dir), name))
	return strings.TrimSpace(string(data))
}

func writeVersion(dir, name, version string) error {
	return fsutil.WritePrivateFile(filepath.Join(versionsDir(dir), name), []byte(version+"\n"))
}

// Supervise runs the worker until ctx ends, then stops it with SIGTERM,
// which drains it.
func Supervise(ctx context.Context, dir string, logger *log.Logger) error {
	runtime.LockOSThread() // the child's death signal follows this thread
	defer runtime.UnlockOSThread()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	adoptSelf(dir, logger)
	backoff := time.Second
	for {
		pruneVersions(dir, logger) // no worker runs now
		version := readVersion(dir, "current")
		binary := self
		if version != "" {
			binary = filepath.Join(versionsDir(dir), version, "jara")
		}
		trial := version != "" && readVersion(dir, "confirmed") != version
		cmd := exec.Command(binary, "worker", "run", "--serve")
		cmd.Env = append(os.Environ(), supervisedEnv+"=1")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
		started := time.Now()
		if err = cmd.Start(); err == nil {
			stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Signal(syscall.SIGTERM) })
			err = cmd.Wait()
			stop()
		}
		if ctx.Err() != nil {
			return nil
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == exitUpdated {
			logger.Printf("restarting into %s", readVersion(dir, "current"))
			continue
		}
		c, loadErr := Load(dir)
		if errors.Is(loadErr, ErrNotJoined) {
			return err // revoked, or left: nothing to keep running
		}
		if loadErr == nil && c.Role != "worker" {
			logger.Printf("this machine joined again as %s, a %s: no worker to run", c.Name, c.Role)
			return nil
		}
		if errors.As(err, &exit) && exit.ExitCode() == exitRejoined {
			logger.Printf("this machine joined again as %s; linking as it", c.Name)
			continue
		}
		if trial && readVersion(dir, "confirmed") != version {
			previous := readVersion(dir, "previous")
			logger.Printf("version %s stopped before it linked (%v); going back to %s", version, err, orSelf(previous))
			if takeUpdateFailure(dir) == "" {
				recordUpdateFailure(dir, fmt.Sprintf("version %s stopped before it linked (%v)", version, err))
			}
			if err = writeVersion(dir, "current", previous); err != nil {
				return err
			}
			continue
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		logger.Printf("the worker stopped (%v); restarting in %s", err, backoff)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

// adoptSelf makes the supervisor run its own binary when that changed since
// it last started (a new image, or a new binary under systemd), instead of
// a release the control plane installed before; the control plane updates
// it again if it publishes another.
func adoptSelf(dir string, logger *log.Logger) {
	self := buildinfo.Version()
	if readVersion(dir, "self") == self {
		return
	}
	if installed := readVersion(dir, "current"); installed != "" {
		logger.Printf("running this binary (%s) instead of the release installed before (%s)", self, installed)
	}
	_ = os.MkdirAll(versionsDir(dir), 0700)
	_ = writeVersion(dir, "current", "")
	_ = writeVersion(dir, "self", self)
}

// pruneVersions removes the installed releases that current, previous and
// confirmed do not name; each update installs one, and these are the ones
// the supervisor may start. It runs while no worker does.
func pruneVersions(dir string, logger *log.Logger) {
	keep := []string{readVersion(dir, "current"), readVersion(dir, "previous"), readVersion(dir, "confirmed")}
	entries, _ := os.ReadDir(versionsDir(dir))
	for _, e := range entries {
		if !e.IsDir() || !cpstore.VersionRE.MatchString(e.Name()) || slices.Contains(keep, e.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(versionsDir(dir), e.Name())); err != nil {
			logger.Printf("remove the old version %s: %v", e.Name(), err)
			continue
		}
		logger.Printf("removed the old version %s", e.Name())
	}
}

func orSelf(version string) string {
	if version == "" {
		return "the installed binary"
	}
	return version
}
