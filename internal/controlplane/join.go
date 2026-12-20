package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/sshkey"
	"krystof.liskovec/jara/internal/wire"
)

var errConnRefused = syscall.ECONNREFUSED

// JoinAnswer is what `jara _join` tells a joining machine.
type JoinAnswer struct {
	MachineID string `json:"machine_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Role      string `json:"role,omitempty"`
	Error     string `json:"error,omitempty"`
}

// serveJoin redeems an invitation for the machine on conn.
func (s *Server) serveJoin(ctx context.Context, conn net.Conn, inviteID string) {
	defer conn.Close()
	answer := func(a JoinAnswer) { _ = wire.WriteJSONLine(conn, a) }
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	line, err := wire.ReadLine(conn)
	var request cpstore.JoinRequest
	if err != nil || json.Unmarshal(line, &request) != nil {
		answer(JoinAnswer{Error: "invalid join request"})
		return
	}
	key, err := sshkey.Normalize(request.PublicKey)
	if err != nil || !strings.HasPrefix(key, "ssh-ed25519 ") {
		answer(JoinAnswer{Error: "the machine's key must be an Ed25519 public key"})
		return
	}
	request.PublicKey = key
	fingerprint, _ := sshkey.Fingerprint(key)
	m, err := s.store.Join(ctx, inviteID, request, fingerprint)
	if err != nil {
		s.log.Printf("join with invitation %s refused: %v", inviteID, err)
		answer(JoinAnswer{Error: err.Error()})
		return
	}
	s.log.Printf("%s joined as a %s", m.Name, m.Role)
	answer(JoinAnswer{MachineID: m.ID, Name: m.Name, Role: m.Role})
}

// serveKeys writes the authorized_keys lines sshd should accept, then closes.
// With the key a client offers, it may add the line that lets it pair.
func (s *Server) serveKeys(ctx context.Context, conn net.Conn, offered string) {
	defer conn.Close()
	var exe string
	line, err := wire.ReadLine(conn)
	if err != nil || json.Unmarshal(line, &exe) != nil || !safePath(exe) {
		return
	}
	lines, err := s.authorizedKeys(ctx, exe)
	if err != nil {
		s.log.Printf("authorized keys: %v", err)
		return
	}
	if offered != "" {
		if line := s.pairingLine(offered, exe, lines); line != "" {
			lines = append(lines, line)
		}
	}
	_, _ = conn.Write([]byte(strings.Join(lines, "")))
}

// authorizedKeys renders the keys this control plane accepts: machines may
// only run `jara _link`, invitations only `jara _join` until they expire,
// SSH-only keys only `jara cp connect` (the form every release answers); owner keys
// log in normally.
func (s *Server) authorizedKeys(ctx context.Context, exe string) ([]string, error) {
	var lines []string
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range machines {
		if m.RevokedAt == 0 {
			lines = append(lines, fmt.Sprintf("restrict,command=\"%s _link --home %s --machine %s\" %s jara-%s:%s\n", exe, s.home, m.ID, m.PublicKey, m.Role, m.Name))
		}
	}
	invites, err := s.store.Invites(ctx)
	if err != nil {
		return nil, err
	}
	for _, i := range invites {
		expiry := time.Unix(i.ExpiresAt, 0).Format("200601021504")
		lines = append(lines, fmt.Sprintf("restrict,expiry-time=\"%s\",command=\"%s _join --home %s --invite %s\" %s jara-invite\n", expiry, exe, s.home, i.ID, i.PublicKey))
	}
	keys, err := s.store.ClientKeys(ctx)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		if k.Kind == "owner" {
			lines = append(lines, fmt.Sprintf("%s jara-owner:%s\n", k.PublicKey, k.Name))
		} else {
			lines = append(lines, fmt.Sprintf("restrict,pty,command=\"%s cp connect --home %s\" %s jara-ssh-only:%s\n", exe, s.home, k.PublicKey, k.Name))
		}
	}
	return lines, nil
}

// safePath reports whether p can go into an authorized_keys command as is.
func safePath(p string) bool {
	return filepath.IsAbs(p) && !strings.ContainsAny(p, "\"\\\n\t ")
}

// hostKeys returns the public host keys sshd presents.
func hostKeys() ([]string, error) {
	patterns := []string{"/etc/ssh/ssh_host_*_key.pub"}
	if custom := os.Getenv("JARA_HOST_KEY_FILES"); custom != "" {
		patterns = strings.Split(custom, ":")
	}
	var keys []string
	for _, pattern := range patterns {
		files, _ := filepath.Glob(pattern)
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			if key, err := sshkey.Normalize(string(data)); err == nil {
				keys = append(keys, key)
			}
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return nil, fmt.Errorf("no SSH host keys found (%s); set JARA_HOST_KEY_FILES", strings.Join(patterns, ", "))
	}
	return keys, nil
}
