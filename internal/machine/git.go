package machine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"

	"krystof.liskovec/jara/internal/checkpoint"
	"krystof.liskovec/jara/internal/wire"
)

// serveLocalGit carries a git transport from `jara _git-stream` to the
// workspace's mirror on the control plane. The first line answers whether
// the stream opened: {"ok":true} or {"error":"…"}.
func serveLocalGit(conn net.Conn, session *wire.Session, r localRequest) {
	answer := func(err error) bool {
		status := map[string]any{"ok": err == nil}
		if err != nil {
			status["error"] = err.Error()
		}
		return wire.WriteJSONLine(conn, status) == nil && err == nil
	}
	if session == nil {
		answer(errors.New("this machine is not linked to the control plane now"))
		return
	}
	stream, err := session.Open(wire.GitHeader{Type: r.Action, Workspace: r.Workspace, Epoch: r.Epoch})
	if !answer(err) {
		return
	}
	defer stream.Close()
	go func() {
		_, _ = io.Copy(stream, conn)
		_ = stream.Close() // half-closes: the CP's git still answers
	}()
	_, _ = io.Copy(conn, stream)
}

// GitStream is `jara _git-stream git-upload-pack|git-receive-pack WORKSPACE
// EPOCH`, the ext:: transport git runs to reach a workspace's mirror.
func GitStream(args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("use jara _git-stream SERVICE WORKSPACE EPOCH")
	}
	action := map[string]string{"git-upload-pack": wire.StreamGitUpload, "git-receive-pack": wire.StreamGitReceive}[args[0]]
	epoch, err := strconv.ParseInt(args[2], 10, 64)
	if action == "" || err != nil {
		return fmt.Errorf("invalid git stream %q", strings.Join(args, " "))
	}
	conn, err := dialLocal(Dir(), localRequest{Action: action, Workspace: args[1], Epoch: epoch})
	if err != nil {
		return err
	}
	defer conn.Close()
	line, err := wire.ReadLine(conn)
	if err != nil {
		return fmt.Errorf("the link did not answer: %w", err)
	}
	var status struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(line, &status) != nil || !status.OK {
		return fmt.Errorf("reach the mirror of %s: %s", args[1], status.Error)
	}
	go func() {
		_, _ = io.Copy(conn, os.Stdin)
		if c, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = c.CloseWrite()
		}
	}()
	_, err = io.Copy(os.Stdout, conn)
	return err
}

// executable is the jara binary git runs as the transport; tests set it.
var executable = os.Executable

// mirrorURL is the ext:: URL of a workspace's mirror for the lease at epoch.
func mirrorURL(workspace string, epoch int64) (string, error) {
	exe, err := executable()
	if err != nil {
		return "", err
	}
	escape := strings.NewReplacer("%", "%%", " ", "% ")
	return fmt.Sprintf("ext::%s _git-stream %%S %s %d", escape.Replace(exe), workspace, epoch), nil
}

// pushCheckpoint pushes commit from repo to ref in the workspace's mirror.
func pushCheckpoint(repo checkpoint.Repo, workspace string, epoch int64, commit, ref string) error {
	url, err := mirrorURL(workspace, epoch)
	if err != nil {
		return err
	}
	_, err = repo.Git("-c", "protocol.ext.allow=always", "push", "--quiet", "--no-verify", url, commit+":"+ref)
	return err
}

// fetchCheckpoint fetches ref from the workspace's mirror.
func fetchCheckpoint(repo checkpoint.Repo, workspace string, epoch int64, ref string) error {
	url, err := mirrorURL(workspace, epoch)
	if err != nil {
		return err
	}
	_, err = repo.Git("-c", "protocol.ext.allow=always", "fetch", "--quiet", "--no-tags", url, ref)
	return err
}
