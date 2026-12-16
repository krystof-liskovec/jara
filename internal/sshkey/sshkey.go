// Package sshkey makes and renders the Ed25519 SSH keys Jara hands out:
// machine keys, and invitation keys derived from a code's secret, written in
// OpenSSH's formats so the system ssh and sshd can use them.
package sshkey

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"regexp"
	"strings"
)

// PublicKeyRE matches a public key as "type base64", without a comment.
var PublicKeyRE = regexp.MustCompile(`^(ssh-ed25519|ecdsa-sha2-nistp(256|384|521)|ssh-rsa|sk-ssh-ed25519@openssh\.com|sk-ecdsa-sha2-nistp256@openssh\.com) [A-Za-z0-9+/]+={0,2}$`)

// Derive returns the key pair both sides of an invitation compute from its
// secret. label separates key families, so a secret never yields the same
// key for two purposes.
func Derive(label string, secret []byte) ed25519.PrivateKey {
	seed := sha256.Sum256(append([]byte(label+"\x00"), secret...))
	return ed25519.NewKeyFromSeed(seed[:])
}

// Generate returns a new random key pair.
func Generate() (ed25519.PrivateKey, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	return key, err
}

func sshString(b *bytes.Buffer, data []byte) {
	_ = binary.Write(b, binary.BigEndian, uint32(len(data)))
	b.Write(data)
}

func publicBlob(public ed25519.PublicKey) []byte {
	var blob bytes.Buffer
	sshString(&blob, []byte("ssh-ed25519"))
	sshString(&blob, public)
	return blob.Bytes()
}

// Public renders a key's public half as "ssh-ed25519 base64".
func Public(key ed25519.PrivateKey) string {
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(publicBlob(key.Public().(ed25519.PublicKey)))
}

// Normalize checks a public key line and returns it as "type base64",
// dropping any comment.
func Normalize(line string) (string, error) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "", fmt.Errorf("not an SSH public key")
	}
	key := fields[0] + " " + fields[1]
	if !PublicKeyRE.MatchString(key) {
		return "", fmt.Errorf("not an SSH public key")
	}
	if _, err := base64.StdEncoding.DecodeString(fields[1]); err != nil {
		return "", fmt.Errorf("not an SSH public key")
	}
	return key, nil
}

// Fingerprint returns OpenSSH's SHA256 fingerprint of a public key line.
func Fingerprint(line string) (string, error) {
	key, err := Normalize(line)
	if err != nil {
		return "", err
	}
	blob, _ := base64.StdEncoding.DecodeString(strings.Fields(key)[1])
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]), nil
}

// PrivatePEM encodes an unencrypted key in OpenSSH's private key format.
func PrivatePEM(key ed25519.PrivateKey, comment string) []byte {
	public := key.Public().(ed25519.PublicKey)
	var check [4]byte
	_, _ = rand.Read(check[:])
	var private bytes.Buffer
	private.Write(check[:]) // check bytes, twice
	private.Write(check[:])
	sshString(&private, []byte("ssh-ed25519"))
	sshString(&private, public)
	sshString(&private, key)
	sshString(&private, []byte(comment))
	for pad := byte(1); private.Len()%8 != 0; pad++ {
		private.WriteByte(pad)
	}
	var out bytes.Buffer
	out.WriteString("openssh-key-v1\x00")
	sshString(&out, []byte("none"))
	sshString(&out, []byte("none"))
	sshString(&out, nil)
	_ = binary.Write(&out, binary.BigEndian, uint32(1))
	sshString(&out, publicBlob(public))
	sshString(&out, private.Bytes())
	return pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: out.Bytes()})
}

// ParsePrivatePEM reads a key PrivatePEM wrote.
func ParsePrivatePEM(data []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "OPENSSH PRIVATE KEY" {
		return nil, fmt.Errorf("not an OpenSSH private key")
	}
	r := bytes.NewReader(block.Bytes)
	magic := make([]byte, len("openssh-key-v1\x00"))
	if _, err := r.Read(magic); err != nil || string(magic) != "openssh-key-v1\x00" {
		return nil, fmt.Errorf("not an OpenSSH private key")
	}
	read := func() ([]byte, error) {
		var n uint32
		if err := binary.Read(r, binary.BigEndian, &n); err != nil || int(n) > r.Len() {
			return nil, fmt.Errorf("truncated private key")
		}
		b := make([]byte, n)
		_, err := r.Read(b)
		return b, err
	}
	for range 3 { // cipher, kdf, kdf options
		if v, err := read(); err != nil || (len(v) > 0 && string(v) != "none") {
			return nil, fmt.Errorf("encrypted private keys are not supported")
		}
	}
	var count uint32
	if err := binary.Read(r, binary.BigEndian, &count); err != nil || count != 1 {
		return nil, fmt.Errorf("unexpected private key")
	}
	if _, err := read(); err != nil {
		return nil, err
	}
	private, err := read()
	if err != nil || len(private) < 8 {
		return nil, fmt.Errorf("truncated private key")
	}
	r = bytes.NewReader(private[8:])
	kind, _ := read()
	_, _ = read() // public half
	secret, err := read()
	if err != nil || string(kind) != "ssh-ed25519" || len(secret) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("only Ed25519 private keys are supported")
	}
	return ed25519.PrivateKey(secret), nil
}
