package controlplane

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/fsutil"
)

// The control plane runs under a supervisor (jara-cp run), which starts
// jara cp serve from the release installed in its directory, or itself:
//
//	versions/<version>/jara   an installed release
//	versions/current          the version to run ("" or missing: itself)
//	versions/previous         the version to go back to
//	versions/pending          the version jara-cp upgrade asked for
//	backups/<time>-<version>/ the store as it was before an upgrade
//
// Of the installed releases it keeps those current, previous and pending
// name, and of the backups the newest keepBackups.
//
// To upgrade, the server records versions/pending and exits with
// exitUpgrade. The supervisor backs up the store, starts the new version and
// waits for it to answer with that version; a version that stops or does not
// answer in time is replaced by the previous one on the backed-up store.
const (
	exitUpgrade   = 75
	supervisedEnv = "JARA_CP_SUPERVISED"
)

// upgradeHealthy is how long a new version has to answer.
var upgradeHealthy = time.Minute

// ErrUpgrade ends Serve so that its supervisor starts the pending version.
var ErrUpgrade = errors.New("stopping for an upgrade")

func versionsDir(home string) string { return filepath.Join(home, "versions") }

func readVersion(home, name string) string {
	data, _ := os.ReadFile(filepath.Join(versionsDir(home), name))
	return strings.TrimSpace(string(data))
}

func writeVersion(home, name, version string) error {
	return fsutil.WritePrivateFile(filepath.Join(versionsDir(home), name), []byte(version+"\n"))
}

func storeFiles(dir string) []string {
	return []string{filepath.Join(dir, "cp.db"), filepath.Join(dir, "cp.db-wal"), filepath.Join(dir, "cp.db-shm")}
}

// copyStore copies the store's files from one directory to another,
// removing those the source does not have.
func copyStore(from, to string) error {
	if err := os.MkdirAll(to, 0700); err != nil {
		return err
	}
	for i, src := range storeFiles(from) {
		dst := storeFiles(to)[i]
		in, err := os.Open(src)
		if errors.Is(err, os.ErrNotExist) {
			if err = os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		out, err := os.OpenFile(dst+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err == nil {
			_, err = io.Copy(out, in)
			if syncErr := out.Sync(); err == nil {
				err = syncErr
			}
			if closeErr := out.Close(); err == nil {
				err = closeErr
			}
		}
		in.Close()
		if err == nil {
			err = os.Rename(dst+".tmp", dst)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// backUpStore copies the stopped server's store to backup, first moving
// its write-ahead log into the database, so the backup is one compact file;
// when that fails, the log is copied with it.
func backUpStore(home, backup string, logger *log.Logger) error {
	if err := cpstore.CheckpointWAL(home); err != nil {
		logger.Printf("fold the store's write-ahead log in before the backup: %v", err)
	}
	return copyStore(home, backup)
}

// Supervise runs the control plane until ctx ends.
func Supervise(ctx context.Context, home string, logger *log.Logger) error {
	runtime.LockOSThread() // the child's death signal follows this thread
	defer runtime.UnlockOSThread()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	logger.Printf("starting the control plane %s in %s", buildinfo.Version(), home)
	if err = adoptSelf(home, logger); err != nil {
		return err
	}
	backup := "" // the store before the version on trial
	backoff := time.Second
	for {
		if backup == "" { // not on trial: nothing in use is old
			pruneHome(home, logger)
		}
		version := readVersion(home, "current")
		binary := self
		if version != "" {
			binary = filepath.Join(versionsDir(home), version, "jara")
		}
		cmd := exec.Command(binary, "cp", "serve")
		cmd.Env = append(os.Environ(), supervisedEnv+"=1", "JARA_CP_HOME="+home)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
		started := time.Now()
		healthy := make(chan bool, 1)
		healthy <- false
		if err = cmd.Start(); err == nil {
			stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Signal(syscall.SIGTERM) })
			exited := make(chan struct{})
			if backup != "" {
				<-healthy
				go func() { healthy <- awaitVersion(ctx, home, version, cmd, exited) }()
			}
			err = cmd.Wait()
			close(exited)
			stop()
		}
		if ctx.Err() != nil {
			return nil
		}
		trial := backup != ""
		confirmed := false
		if trial {
			confirmed = <-healthy
			backup = ""
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == exitUpgrade {
			if backup, err = prepareUpgrade(home, version, logger); err != nil {
				logger.Printf("upgrade: %v; staying on %s", err, orSelf(version))
			}
			continue
		}
		if trial && !confirmed {
			previous := readVersion(home, "previous")
			logger.Printf("version %s did not come up (%v); going back to %s on the store as it was", orSelf(version), err, orSelf(previous))
			if err = rollBack(home, previous, filepath.Dir(storeFiles(home)[0]), lastBackup(home)); err != nil {
				return fmt.Errorf("roll the upgrade back: %w", err)
			}
			continue
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		logger.Printf("the control plane stopped (%v); restarting in %s", err, backoff)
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
// a release jara-cp upgrade installed before; the store is backed up first.
func adoptSelf(home string, logger *log.Logger) error {
	self := buildinfo.Version()
	before := readVersion(home, "self")
	if before == self {
		return nil
	}
	if before != "" {
		if info, err := os.Stat(storeFiles(home)[0]); err == nil {
			backup := filepath.Join(home, "backups", time.Now().UTC().Format("20060102-150405")+"-"+before)
			logger.Printf("this binary changed from %s to %s: backing up the store (%d MB) first", before, self, info.Size()>>20)
			if err = backUpStore(home, backup, logger); err != nil {
				return fmt.Errorf("back up the store before running %s: %w", self, err)
			}
			logger.Printf("the store is backed up in %s", backup)
		}
		if installed := readVersion(home, "current"); installed != "" {
			logger.Printf("running this binary (%s) instead of the release installed before (%s)", self, installed)
		}
	}
	if err := os.MkdirAll(versionsDir(home), 0700); err != nil {
		return err
	}
	if err := writeVersion(home, "current", ""); err != nil {
		return err
	}
	return writeVersion(home, "self", self)
}

// prepareUpgrade backs up the stopped server's store and makes the pending
// version current, returning the backup.
func prepareUpgrade(home, from string, logger *log.Logger) (string, error) {
	target := readVersion(home, "pending")
	_ = os.Remove(filepath.Join(versionsDir(home), "pending"))
	if target == "" || target == from {
		return "", fmt.Errorf("no upgrade pending")
	}
	if _, err := os.Stat(filepath.Join(versionsDir(home), target, "jara")); err != nil {
		return "", err
	}
	backup := filepath.Join(home, "backups", time.Now().UTC().Format("20060102-150405")+"-"+orSelf(from))
	if from == "" {
		backup = filepath.Join(home, "backups", time.Now().UTC().Format("20060102-150405")+"-installed")
	}
	if err := backUpStore(home, backup, logger); err != nil {
		return "", fmt.Errorf("back up the store: %w", err)
	}
	if err := writeVersion(home, "previous", from); err != nil {
		return "", err
	}
	if err := writeVersion(home, "current", target); err != nil {
		return "", err
	}
	if err := fsutil.WritePrivateFile(filepath.Join(versionsDir(home), "backup"), []byte(backup+"\n")); err != nil {
		return "", err
	}
	logger.Printf("upgrading from %s to %s; the store is backed up in %s", orSelf(from), target, backup)
	return backup, nil
}

func lastBackup(home string) string {
	data, _ := os.ReadFile(filepath.Join(versionsDir(home), "backup"))
	return strings.TrimSpace(string(data))
}

func rollBack(home, previous, storeDir, backup string) error {
	if backup == "" {
		return fmt.Errorf("no backup recorded")
	}
	if err := copyStore(backup, storeDir); err != nil {
		return err
	}
	return writeVersion(home, "current", previous)
}

// awaitVersion waits for the server to answer with version, stopping it
// when it does not in time.
func awaitVersion(ctx context.Context, home, version string, cmd *exec.Cmd, exited <-chan struct{}) bool {
	deadline := time.After(upgradeHealthy)
	for {
		if a, err := Admin(home, AdminRequest{Command: "version"}); err == nil && a.Value == version {
			return true
		}
		select {
		case <-exited:
			return false
		case <-ctx.Done():
			return false
		case <-deadline:
			_ = cmd.Process.Signal(syscall.SIGTERM)
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func orSelf(version string) string {
	if version == "" {
		return "the installed binary"
	}
	return version
}
