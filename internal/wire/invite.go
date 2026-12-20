package wire

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/sshkey"
)

// InvitePrefix starts every v2 invite code; v1 network codes start "jara1.".
const InvitePrefix = "jara2."

const inviteKeyLabel = "jara-invite-v2"

// Invite is what `jara-cp invite` prints and `jara join` takes. The secret
// derives the SSH key the control plane authorizes, until Expires, only for
// `jara _join`; the code also pins the control plane's host keys.
type Invite struct {
	Secret    []byte   `json:"s"`
	Addresses []string `json:"a"` // host:port, in order of preference
	User      string   `json:"u"`
	HostKeys  []string `json:"k"`
	Role      string   `json:"r"`
	Name      string   `json:"n,omitempty"`
	Labels    []string `json:"l,omitempty"`
	Expires   int64    `json:"e"`
}

// Encode renders the code.
func (i Invite) Encode() string {
	data, _ := json.Marshal(i)
	return InvitePrefix + base64.RawURLEncoding.EncodeToString(data)
}

// DecodeInvite parses and checks a code.
func DecodeInvite(text string) (Invite, error) {
	var i Invite
	raw, ok := strings.CutPrefix(strings.TrimSpace(text), InvitePrefix)
	if !ok {
		return i, fmt.Errorf("this is not a Jara invite code (it starts with %s)", InvitePrefix)
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(data, &i) != nil {
		return i, fmt.Errorf("the invite code is damaged; copy it again")
	}
	if len(i.Secret) < 16 || len(i.Addresses) == 0 || i.User == "" || len(i.HostKeys) == 0 || (i.Role != "worker" && i.Role != "client") {
		return i, fmt.Errorf("the invite code is incomplete")
	}
	for _, address := range i.Addresses {
		if _, _, err := SplitAddress(address); err != nil {
			return i, fmt.Errorf("the invite code has an invalid address: %w", err)
		}
	}
	for _, key := range i.HostKeys {
		if _, err := sshkey.Normalize(key); err != nil {
			return i, fmt.Errorf("the invite code has an invalid host key")
		}
	}
	return i, nil
}

// Expired reports whether the code can no longer be used.
func (i Invite) Expired(now time.Time) bool { return now.Unix() >= i.Expires }

// Key is the invitation's SSH key pair.
func (i Invite) Key() ed25519.PrivateKey { return sshkey.Derive(inviteKeyLabel, i.Secret) }

// InviteID names an invitation by its public key.
func InviteID(publicKey string) string {
	sum := sha256.Sum256([]byte(publicKey))
	return hex.EncodeToString(sum[:8])
}

// SplitAddress splits host:port; the port defaults to 22.
func SplitAddress(address string) (string, int, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		if strings.Contains(err.Error(), "missing port") {
			return address, 22, nil
		}
		return "", 0, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 || host == "" {
		return "", 0, fmt.Errorf("invalid address %q", address)
	}
	return host, port, nil
}

// KnownHosts renders known_hosts lines pinning keys for every address.
func KnownHosts(addresses, keys []string) string {
	var b strings.Builder
	for _, address := range addresses {
		host, port, err := SplitAddress(address)
		if err != nil {
			continue
		}
		pattern := host
		if port != 22 {
			pattern = "[" + host + "]:" + strconv.Itoa(port)
		}
		for _, key := range keys {
			b.WriteString(pattern + " " + key + "\n")
		}
	}
	return b.String()
}

// ReadLine reads one line byte by byte, so nothing after it is consumed.
func ReadLine(r io.Reader) ([]byte, error) { return readLine(r) }

// WriteJSONLine writes v as one line.
func WriteJSONLine(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(bytes.TrimSpace(data), '\n'))
	return err
}
