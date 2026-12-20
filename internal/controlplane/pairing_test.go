package controlplane

import (
	"io"
	"strings"
	"testing"

	"krystof.liskovec/jara/internal/sshkey"
	"krystof.liskovec/jara/internal/wire"
)

// offeredKeys asks for the authorized_keys lines as sshd does when a client
// offers key.
func offeredKeys(t *testing.T, home, key string) string {
	t.Helper()
	conn, err := dial(home, request{Op: "keys", Offered: key})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = wire.WriteJSONLine(conn, "/usr/local/bin/jara")
	data, _ := io.ReadAll(conn)
	return string(data)
}

func openSSHOnlyPairing(t *testing.T, home string) string {
	t.Helper()
	a, err := Admin(home, AdminRequest{Command: "invite", Role: pairingID, Name: "pixel"})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Code) != 9 || a.Code[4] != '-' || a.Invite == nil || a.Invite.Name != "pixel" {
		t.Fatalf("pairing: %+v", a)
	}
	return a.Code
}

func TestSSHOnlyPairingLetsANewKeyInOnlyWhileOpen(t *testing.T) {
	home := startServer(t)
	phone, _ := sshkey.Generate()
	key := sshkey.Public(phone)
	fingerprint, _ := sshkey.Fingerprint(key)
	if data := offeredKeys(t, home, key); strings.Contains(data, key) {
		t.Fatalf("a new key got in with no pairing open:\n%s", data)
	}
	code := openSSHOnlyPairing(t, home)
	data := offeredKeys(t, home, key)
	want := `restrict,pty,expiry-time=`
	if !strings.Contains(data, want) || !strings.Contains(data, `command="/usr/local/bin/jara cp pair --home `+home+` --key `+fingerprint+`" `+key+" jara-pairing") {
		t.Fatalf("pairing line:\n%s", data)
	}
	a, err := Admin(home, AdminRequest{Command: "invites"})
	if err != nil || len(a.Invites) != 1 || a.Invites[0].ID != "ssh-only" {
		t.Fatalf("invites: %+v %v", a, err)
	}

	answer, err := askPair(home, fingerprint, "wrong")
	if err != nil || !answer.Retry || answer.Error == "" {
		t.Fatalf("wrong code: %+v %v", answer, err)
	}
	if answer, err = askPair(home, fingerprint, strings.ToUpper(strings.ReplaceAll(code, "-", " "))); err != nil || answer.Error != "" || answer.Name != "pixel" {
		t.Fatalf("right code: %+v %v", answer, err)
	}
	data = offeredKeys(t, home, key)
	if !strings.Contains(data, `restrict,pty,command="/usr/local/bin/jara cp connect --home `+home+`" `+key+" jara-ssh-only:pixel") || strings.Contains(data, "jara-pairing") {
		t.Fatalf("after pairing:\n%s", data)
	}
	if answer, _ = askPair(home, fingerprint, code); answer.Error == "" || answer.Retry {
		t.Fatalf("the code worked twice: %+v", answer)
	}
	other, _ := sshkey.Generate()
	if data = offeredKeys(t, home, sshkey.Public(other)); strings.Contains(data, "jara-pairing") {
		t.Fatalf("the pairing stayed open:\n%s", data)
	}
}

func TestSSHOnlyPairingClosesAfterWrongCodes(t *testing.T) {
	home := startServer(t)
	phone, _ := sshkey.Generate()
	key := sshkey.Public(phone)
	fingerprint, _ := sshkey.Fingerprint(key)
	code := openSSHOnlyPairing(t, home)
	offeredKeys(t, home, key)
	stranger, _ := sshkey.Generate()
	strangerPrint, _ := sshkey.Fingerprint(sshkey.Public(stranger))
	if answer, _ := askPair(home, strangerPrint, code); answer.Error == "" || answer.Retry {
		t.Fatalf("a key that was never offered paired: %+v", answer)
	}
	for i := range pairingAttempts {
		answer, _ := askPair(home, fingerprint, "zzzz-zzzz")
		if answer.Retry != (i < pairingAttempts-1) {
			t.Fatalf("try %d: %+v", i, answer)
		}
	}
	if answer, _ := askPair(home, fingerprint, code); answer.Error == "" {
		t.Fatal("the right code worked after the pairing closed")
	}
	if data := offeredKeys(t, home, key); strings.Contains(data, key) {
		t.Fatalf("the key still gets in:\n%s", data)
	}
}

func TestSSHOnlyPairingCancelAndKnownKeys(t *testing.T) {
	home := startServer(t)
	owner, _ := sshkey.Generate()
	if _, err := Admin(home, AdminRequest{Command: "key-add", Key: sshkey.Public(owner), Name: "laptop"}); err != nil {
		t.Fatal(err)
	}
	openSSHOnlyPairing(t, home)
	if data := offeredKeys(t, home, sshkey.Public(owner)); strings.Contains(data, "jara-pairing") {
		t.Fatalf("a known key was offered the pairing:\n%s", data)
	}
	if _, err := Admin(home, AdminRequest{Command: "invite-cancel", Target: "ssh-only"}); err != nil {
		t.Fatal(err)
	}
	phone, _ := sshkey.Generate()
	if data := offeredKeys(t, home, sshkey.Public(phone)); strings.Contains(data, "jara-pairing") {
		t.Fatalf("a cancelled pairing let a key in:\n%s", data)
	}
	if _, err := Admin(home, AdminRequest{Command: "invite-cancel", Target: "ssh-only"}); err == nil {
		t.Fatal("cancelled a pairing twice")
	}
}

func TestReadKeyArgTakesTextOrAFile(t *testing.T) {
	phone, _ := sshkey.Generate()
	key, name, err := readKeyArg(sshkey.Public(phone) + " pixel")
	if err != nil || name != "pixel" || !strings.HasPrefix(key, "ssh-ed25519 ") {
		t.Fatalf("text: %q %q %v", key, name, err)
	}
	if _, _, err = readKeyArg("/no/such/key.pub"); err == nil {
		t.Fatal("read a missing file")
	}
}
