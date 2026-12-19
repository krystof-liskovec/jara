package controlplane

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/wire"
)

// preReceive keeps a push inside the workspace's namespace, which
// receive-pack gets from serveGit.
const preReceive = `#!/bin/sh
while read old new ref; do
	case "$ref" in
	"$JARA_REF_PREFIX"*) ;;
	*) echo "jara: $ref is outside $JARA_REF_PREFIX" >&2; exit 1 ;;
	esac
done
`

// mirror returns the workspace's bare mirror, creating it on first use.
func (s *Server) mirror(workspace string) (string, error) {
	if !cpstore.ConversationIDOK(workspace) {
		return "", fmt.Errorf("invalid workspace %q", workspace)
	}
	dir := filepath.Join(s.home, "mirrors", workspace+".git")
	hook := filepath.Join(dir, "hooks", "pre-receive")
	if _, err := os.Stat(hook); err == nil {
		return dir, nil
	}
	s.mirrorMu.Lock()
	defer s.mirrorMu.Unlock()
	if _, err := os.Stat(hook); err == nil {
		return dir, nil
	}
	tmp := dir + ".new"
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return "", err
	}
	for _, args := range [][]string{
		{"init", "-q", "--bare", tmp},
		{"-C", tmp, "config", "receive.denyNonFastForwards", "false"},
		{"-C", tmp, "config", "gc.auto", "0"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("create the mirror of %s: %v: %s", workspace, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, "hooks", "pre-receive"), []byte(preReceive), 0700); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// serveGit runs upload-pack or receive-pack on the workspace's mirror for
// the machine holding its lease at the header's epoch.
func (s *Server) serveGit(ctx context.Context, l *link, in *wire.Incoming) {
	var h wire.GitHeader
	if err := in.Decode(&h); err != nil {
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "invalid git header"))
		return
	}
	lease, err := s.store.Lease(ctx, h.Workspace)
	if err != nil || !lease.Active() || lease.Machine != l.machine.ID {
		in.Refuse(wire.Errorf(wire.ReasonNotPermitted, "%s does not hold %s", l.machine.Name, h.Workspace))
		return
	}
	if h.Epoch != lease.Epoch {
		in.Refuse(wire.Errorf(wire.ReasonStaleEpoch, "epoch %d of %s is not the current %d", h.Epoch, h.Workspace, lease.Epoch))
		return
	}
	dir, err := s.mirror(h.Workspace)
	if err != nil {
		in.Refuse(wire.Errorf(wire.ReasonUnavailable, "%v", err))
		return
	}
	if in.Accept() != nil {
		in.Close()
		return
	}
	defer in.Close()
	command := "upload-pack"
	if h.Type == wire.StreamGitReceive {
		command = "receive-pack"
	}
	lock := s.mirrorLock(h.Workspace) // garbage collection waits
	lock.RLock()
	defer lock.RUnlock()
	cmd := exec.CommandContext(ctx, "git", command, dir)
	cmd.Env = append(os.Environ(), "JARA_REF_PREFIX="+wire.CheckpointRefs(h.Workspace), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin, cmd.Stdout = in, in
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	if err = cmd.Run(); err != nil {
		s.log.Printf("%s: git %s on %s: %v %s", l.machine.Name, command, h.Workspace, err, stderr.String())
	}
}

// limitedBuffer keeps the start of a command's error output.
type limitedBuffer struct{ data []byte }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := 4096 - len(b.data); room > 0 {
		b.data = append(b.data, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return string(b.data) }

// gitOutput runs git in dir and returns its trimmed output.
func gitOutput(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}
