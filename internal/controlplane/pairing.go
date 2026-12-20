package controlplane

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"flag"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/user"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/sshkey"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

// SSH-only pairing: `jara-cp invite --ssh-only` opens a pairing with a one-time
// code. While it is open, sshd's AuthorizedKeysCommand, given the key a
// client offers (%t %k), lets a key the control plane does not know in,
// forced to `jara cp pair`, which asks for the code. The right code stores
// the key as a connect-only key and opens the launcher; too many wrong
// ones close the pairing. A pairing lives only in the daemon, so a restart
// forgets it, and a new one replaces the last.

const (
	pairingAttempts   = 5  // wrong codes before the pairing closes
	pairingCandidates = 16 // unknown keys one pairing lets in to the prompt
	pairingAlphabet   = "23456789abcdefghjkmnpqrstuvwxyz"
	pairingID         = "ssh-only" // how `jara-cp invites` names the pairing
)

type pairing struct {
	name       string
	code       string // normalized: no dashes, lowercase
	created    time.Time
	expires    time.Time
	attempts   int
	candidates map[string]string // fingerprint: the key offered with it
}

// PairAnswer is what the daemon tells `jara cp pair`.
type PairAnswer struct {
	Name  string `json:"name,omitempty"`
	Error string `json:"error,omitempty"`
	Retry bool   `json:"retry,omitempty"` // the code was wrong; another may be tried
}

// openPairing opens an SSH-only pairing, replacing any open one.
func (s *Server) openPairing(ctx context.Context, r AdminRequest, a *AdminAnswer) error {
	name := r.Name
	if name == "" {
		name = "ssh"
	}
	if !cpstore.NameRE.MatchString(name) {
		return fmt.Errorf("a name uses lowercase letters, digits and dashes")
	}
	ttl := defaultInviteTTL
	if r.TTL > 0 {
		ttl = time.Duration(r.TTL) * time.Second
	}
	if ttl > maxInviteTTL {
		return fmt.Errorf("an invitation lasts at most %s", maxInviteTTL)
	}
	code := make([]byte, 8)
	for i := range code {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(pairingAlphabet))))
		if err != nil {
			return err
		}
		code[i] = pairingAlphabet[n.Int64()]
	}
	now := time.Now()
	p := &pairing{name: name, code: string(code), created: now, expires: now.Add(ttl), candidates: map[string]string{}}
	s.pairMu.Lock()
	s.pairing = p
	s.pairMu.Unlock()
	a.Code = string(code[:4]) + "-" + string(code[4:])
	a.Invite = p.invite()
	a.Value = s.sshTarget(ctx)
	return nil
}

func (p *pairing) invite() *cpstore.Invite {
	return &cpstore.Invite{ID: pairingID, Role: pairingID, Name: p.name, CreatedAt: p.created.Unix(), ExpiresAt: p.expires.Unix()}
}

// openPairingLocked returns the open pairing, or nil; s.pairMu is held.
func (s *Server) openPairingLocked() *pairing {
	if s.pairing != nil && time.Now().After(s.pairing.expires) {
		s.pairing = nil
	}
	return s.pairing
}

// pairingInvite lists the open pairing beside the invitations.
func (s *Server) pairingInvite() []cpstore.Invite {
	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	if p := s.openPairingLocked(); p != nil {
		return []cpstore.Invite{*p.invite()}
	}
	return nil
}

// cancelPairing closes the open pairing; false when none is open.
func (s *Server) cancelPairing() bool {
	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	open := s.openPairingLocked() != nil
	s.pairing = nil
	return open
}

// pairingLine is the authorized_keys line for an offered key while a
// pairing is open, or "" when the key is known (lines has it) or no pairing
// is open.
func (s *Server) pairingLine(offered, exe string, lines []string) string {
	key, err := sshkey.Normalize(offered)
	if err != nil {
		return ""
	}
	for _, line := range lines {
		if strings.Contains(" "+line, " "+key+" ") {
			return ""
		}
	}
	fingerprint, _ := sshkey.Fingerprint(key)
	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	p := s.openPairingLocked()
	if p == nil {
		return ""
	}
	if _, ok := p.candidates[fingerprint]; !ok {
		if len(p.candidates) >= pairingCandidates {
			return ""
		}
		p.candidates[fingerprint] = key
	}
	expiry := p.expires.Format("200601021504")
	return fmt.Sprintf("restrict,pty,expiry-time=\"%s\",command=\"%s cp pair --home %s --key %s\" %s jara-pairing\n", expiry, exe, s.home, fingerprint, key)
}

// redeemPairing checks a code typed with the key fingerprint names and, if
// it is right, stores that key as a connect-only key.
func (s *Server) redeemPairing(ctx context.Context, fingerprint, typed string) PairAnswer {
	s.pairMu.Lock()
	p := s.openPairingLocked()
	if p == nil {
		s.pairMu.Unlock()
		return PairAnswer{Error: "no SSH-only pairing is open: run `jara-cp invite --ssh-only` on the control plane"}
	}
	key := p.candidates[fingerprint]
	if key == "" {
		s.pairMu.Unlock()
		return PairAnswer{Error: "this key is not waiting to be paired: connect again"}
	}
	typed = strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(typed))
	if subtle.ConstantTimeCompare([]byte(typed), []byte(p.code)) != 1 {
		p.attempts++
		left := pairingAttempts - p.attempts
		if left <= 0 {
			s.pairing = nil
		}
		s.pairMu.Unlock()
		s.log.Printf("wrong SSH-only pairing code from %s", fingerprint)
		if left <= 0 {
			return PairAnswer{Error: "too many wrong codes: the pairing is closed; open a new one with `jara-cp invite --ssh-only`"}
		}
		return PairAnswer{Error: fmt.Sprintf("wrong code (%d more tries)", left), Retry: true}
	}
	s.pairing = nil
	s.pairMu.Unlock()
	if err := s.store.AddClientKey(ctx, cpstore.ClientKey{Fingerprint: fingerprint, PublicKey: key, Name: p.name, Kind: "connect-only"}, "pairing"); err != nil {
		return PairAnswer{Error: err.Error()}
	}
	s.log.Printf("paired the SSH-only key %s as %s", fingerprint, p.name)
	return PairAnswer{Name: p.name}
}

// servePair answers one code from `jara cp pair`.
func (s *Server) servePair(ctx context.Context, conn net.Conn, r request) {
	defer conn.Close()
	_ = wire.WriteJSONLine(conn, s.redeemPairing(ctx, r.Key, r.Code))
}

// sshTarget is how an SSH app reaches this control plane, user@host[:port],
// or "" when no address is set.
func (s *Server) sshTarget(ctx context.Context) string {
	address, _ := s.store.Meta(ctx, "address")
	addresses := splitList(address)
	if len(addresses) == 0 {
		return ""
	}
	sshUser, _ := s.store.Meta(ctx, "ssh-user")
	if sshUser == "" {
		if current, err := user.Current(); err == nil {
			sshUser = current.Username
		}
	}
	return sshUser + "@" + addresses[0]
}

// pairCommand is the forced command of a key offered while a pairing is
// open: it asks for the code, then opens the launcher.
func pairCommand(args []string) error {
	f := flag.NewFlagSet("cp pair", flag.ContinueOnError)
	home := f.String("home", Home(), "")
	key := f.String("key", "", "")
	if err := f.Parse(args); err != nil || *key == "" {
		return fmt.Errorf("jara cp pair runs only as a pairing key's forced command")
	}
	out := termout.Stdout()
	out.Info("This key is new to the control plane. To pair it, type the code")
	out.Info("`jara-cp invite --ssh-only` printed. Press Enter alone to leave.")
	in := bufio.NewReader(os.Stdin)
	for {
		fmt.Print("Code: ")
		line, err := in.ReadString('\n')
		code := strings.TrimSpace(line)
		if code == "" {
			if err != nil {
				fmt.Println()
			}
			return termout.Fail("Not paired")
		}
		answer, err := askPair(*home, *key, code)
		if err != nil {
			return err
		}
		if answer.Error == "" {
			out.Success("Paired as %s: this key now opens the launcher", answer.Name)
			return connectCommand(*home, nil)
		}
		if !answer.Retry {
			return termout.Fail(answer.Error)
		}
		out.Warn("%s", answer.Error)
	}
}

func askPair(home, key, code string) (PairAnswer, error) {
	var answer PairAnswer
	conn, err := dial(home, request{Op: "pair", Key: key, Code: code})
	if err != nil {
		return answer, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	line, err := wire.ReadLine(conn)
	if err != nil {
		return answer, fmt.Errorf("the control plane did not answer: %w", err)
	}
	return answer, json.Unmarshal(line, &answer)
}
