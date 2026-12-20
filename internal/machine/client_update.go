package machine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

// A client updates itself: the control plane names the newest release for
// its platform (in the welcome, and with release.available), the daemon
// keeps it in release.json, and the owner installs it with
// jara update or when Jara offers it at start.

func releasePath(dir string) string { return filepath.Join(dir, "release.json") }

func saveRelease(dir string, p *wire.UpdateParams) {
	if p == nil {
		_ = os.Remove(releasePath(dir))
		return
	}
	if data, err := json.Marshal(p); err == nil {
		_ = fsutil.WritePrivateFile(releasePath(dir), data)
	}
}

// AvailableUpdate is the release the control plane last named for this
// client, when it differs from the running version.
func AvailableUpdate(dir string) (wire.UpdateParams, bool) {
	var p wire.UpdateParams
	data, err := os.ReadFile(releasePath(dir))
	if err != nil || json.Unmarshal(data, &p) != nil || p.Version == "" || p.Version == buildinfo.Version() {
		return wire.UpdateParams{}, false
	}
	return p, true
}

// serveLocalRelease sends a client's interface a release artifact through
// the link.
func serveLocalRelease(conn net.Conn, session *wire.Session, r localRequest) {
	if session == nil {
		_ = wire.WriteJSONLine(conn, map[string]any{"ok": false, "error": "this client is not linked to the control plane now"})
		return
	}
	// Compressed on the link; the interface gets the artifact as it is.
	stream, err := session.Open(wire.ReleaseHeader{Type: wire.StreamRelease, Version: r.Version, Name: r.Workspace, Encoding: wire.EncodingZstd})
	var artifact io.ReadCloser
	if err == nil {
		defer stream.Close()
		artifact, err = wire.ReleaseReader(stream)
	}
	if err != nil {
		_ = wire.WriteJSONLine(conn, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	defer artifact.Close()
	if wire.WriteJSONLine(conn, map[string]any{"ok": true}) == nil {
		_, _ = io.Copy(conn, artifact)
	}
}

// InstallUpdate fetches the release through this client's daemon and puts
// it in place of the running binary, returning its version. The daemon
// keeps running the old one until it is reloaded.
func InstallUpdate(dir string) (string, error) {
	executable, err := os.Executable()
	if err == nil {
		executable, err = filepath.EvalSymlinks(executable)
	}
	if err != nil {
		return "", err
	}
	return installUpdate(dir, executable)
}

func installUpdate(dir, executable string) (string, error) {
	p, ok := AvailableUpdate(dir)
	if !ok {
		return "", nil
	}
	if !cpstore.VersionRE.MatchString(p.Version) {
		return "", fmt.Errorf("invalid release %q", p.Version)
	}
	conn, err := dialLocal(dir, localRequest{Action: wire.StreamRelease, Version: p.Version, Workspace: p.Name})
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Minute))
	line, err := wire.ReadLine(conn)
	var status struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err == nil {
		err = json.Unmarshal(line, &status)
	}
	if err == nil && !status.OK {
		err = errors.New(status.Error)
	}
	if err != nil {
		return "", fmt.Errorf("fetch Jara %s: %w", p.Version, err)
	}
	temp, err := os.CreateTemp(filepath.Dir(executable), ".jara-update-*")
	if err != nil {
		return "", fmt.Errorf("cannot write beside %s: %w", executable, err)
	}
	defer os.Remove(temp.Name())
	sum := sha256.New()
	size, err := io.Copy(io.MultiWriter(temp, sum), io.LimitReader(conn, p.Size+1))
	if err == nil {
		err = temp.Chmod(0755)
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err == nil && (size != p.Size || hex.EncodeToString(sum.Sum(nil)) != p.SHA256) {
		err = fmt.Errorf("the download does not match the release's manifest")
	}
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	reported, err := exec.CommandContext(ctx, temp.Name(), "_version").Output()
	cancel()
	if got := strings.TrimSpace(string(reported)); err != nil || got != p.Version {
		return "", fmt.Errorf("the new binary reports version %q (%v), not %s", got, err, p.Version)
	}
	if err = os.Rename(temp.Name(), executable); err != nil {
		return "", fmt.Errorf("replace %s: %w", executable, err)
	}
	return p.Version, nil
}

// ReloadDaemon restarts this client's Jara daemon on the installed binary
// once its sessions are idle; cmd/jara sets it.
var ReloadDaemon = func() error { return nil }

// UpdateClient installs the offered release and reloads the daemon.
func UpdateClient(dir string, out io.Writer) error {
	c, err := Load(dir)
	if err != nil {
		return err
	}
	if c.Role != "client" {
		return termout.Fail("This machine is a worker; the control plane updates it", "Follow its updates with `jara-cp release` on the control plane's host")
	}
	version, err := InstallUpdate(dir)
	if err != nil {
		return err
	}
	if version == "" {
		termout.New(out).Success("Jara %s is the newest release the control plane offers", buildinfo.Version())
		return nil
	}
	termout.New(out).Success("Installed Jara %s", version)
	return ReloadDaemon()
}
