package jara

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testHostKey(t *testing.T) string {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return authorizedKey(public)
}

// fakeNetworkSSH stands in for ssh to every host: it answers the network
// RPCs by their tokens and records each call as "HOST OP" in dir/calls, and
// what was sent to it in dir/OP-HOST.json.
func fakeNetworkSSH(t *testing.T, answers map[string]string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("stand-in ssh needs a POSIX shell")
	}
	dir := t.TempDir()
	var cases strings.Builder
	for op, answer := range answers {
		q := Request{Op: op}
		if op == "network-joined" {
			q.ID = "i1"
		}
		cases.WriteString("*" + rpcToken(q) + "*) op=" + op + "; answer=" + quote(answer) + " ;;\n")
	}
	script := "#!/bin/sh\nD=" + quote(dir) + "\n" +
		"host=; seen=; for a; do if [ -n \"$seen\" ] && [ -z \"$host\" ]; then host=$a; fi; [ \"$a\" = -- ] && seen=1; done\n" +
		"case \"$*\" in\n" + cases.String() + "*) echo \"unexpected ssh $*\" >&2; exit 1 ;;\nesac\n" +
		"cat > \"$D/$op-$host.json\"\necho \"$host $op\" >> \"$D/calls\"\nprintf '%s' \"$answer\"\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func TestInviteSendsTheNetworkAndAuthorizesTheNewDeviceOnTheOtherHosts(t *testing.T) {
	t.Setenv("JARA_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	hostKey, deviceKey := testHostKey(t), testHostKey(t)
	dir := fakeNetworkSSH(t, map[string]string{
		"peer-host-keys":    `{"keys":["` + hostKey + `"]}`,
		"network-invite":    `{"id":"i1"}`,
		"network-joined":    `{"device":"phone","key":"` + deviceKey + `"}`,
		"network-authorize": `null`,
	})
	c := Config{Default: "work", Order: []string{"work", "lab"}, Remotes: map[string]Remote{
		"work": {Host: "work-alias", User: "agent", PeerHost: "work.tailnet:2222"},
		"lab":  {Host: "lab-alias", User: "agent", PeerHost: "lab.tailnet", Standby: true},
	}}
	out, err := captureStdout(t, func() error { return inviteDevice(c, "", "", time.Minute) })
	if err != nil {
		t.Fatalf("invite: %v\n%s", err, out)
	}
	if !strings.Contains(out, "jara join ") || !strings.Contains(out, "phone joined.") || !strings.Contains(out, "It can now log in to lab.") {
		t.Fatalf("output:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(dir, "network-invite-work-alias.json"))
	if err != nil {
		t.Fatal(err)
	}
	var invite networkInvite
	if err = json.Unmarshal(data, &invite); err != nil {
		t.Fatal(err)
	}
	if len(invite.Registry) != 2 || invite.Registry[0].Name != "work" || invite.Registry[0].Host != "work.tailnet" ||
		invite.Registry[0].Port != 2222 || invite.Registry[1].Name != "lab" || !invite.Registry[1].Standby ||
		invite.Registry[1].HostKeys[0] != hostKey || !peerKeyRE.MatchString(invite.Key) {
		t.Fatalf("invite sent %s", data)
	}
	// The host the device joined through already lets it in; only the
	// others are asked to.
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	if strings.Contains(string(calls), "work-alias network-authorize") {
		t.Fatalf("authorized on the joining host again:\n%s", calls)
	}
	authorized, err := os.ReadFile(filepath.Join(dir, "network-authorize-lab-alias.json"))
	if err != nil || string(authorized) != `{"phone":"`+deviceKey+`"}` {
		t.Fatalf("authorized on lab: %s, %v", authorized, err)
	}
}

func TestInviteRefusesAnAddressOtherDevicesCannotReach(t *testing.T) {
	c := Config{Default: "work", Remotes: map[string]Remote{"work": {Host: "work-alias", PeerHost: "127.0.0.1"}}}
	if _, err := captureStdout(t, func() error { return inviteDevice(c, "", "", time.Minute) }); err == nil || !strings.Contains(err.Error(), "--address") {
		t.Fatalf("invite through loopback: %v", err)
	}
	if err := inviteDevice(Config{}, "", "", time.Minute); err == nil || !strings.Contains(err.Error(), "add a remote host first") {
		t.Fatalf("invite without remotes: %v", err)
	}
}

func TestJoinAddsTheNetworksHostsPinnedToTheirKeys(t *testing.T) {
	t.Setenv("JARA_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("JARA_DATA", t.TempDir())
	hostKey := testHostKey(t)
	fakeNetworkSSH(t, map[string]string{"peer-host-keys": `{"keys":["` + hostKey + `"]}`})
	mine := Remote{Host: "my-work", User: "me"}
	c := Config{Default: "work", Remotes: map[string]Remote{"work": mine}}
	registry := []networkHost{
		{Name: "work", Host: "work.tailnet", HostKeys: []string{hostKey}}, // clashes with yours
		{Name: "lab", Host: "lab.tailnet", Port: 2222, User: "agent", HostKeys: []string{hostKey}, Standby: true},
		{Name: "evil", Host: "*", HostKeys: []string{hostKey}}, // a known_hosts pattern
		{Name: "keyless", Host: "keyless.tailnet"},
	}
	out, err := captureStdout(t, func() error { return installNetwork(c, registry, "/keys/jara_ed25519", "laptop") })
	if err != nil {
		t.Fatalf("join: %v\n%s", err, out)
	}
	saved, err := readConfig()
	if err != nil {
		t.Fatal(err)
	}
	known := filepath.Join(os.Getenv("JARA_DATA"), "known_hosts")
	want := Remote{Host: "lab.tailnet", Port: 2222, User: "agent", Identity: "/keys/jara_ed25519", KnownHosts: known, Standby: true}
	if saved.Remotes["work"] != mine || saved.Remotes["lab"] != want || len(saved.Remotes) != 2 || saved.Default != "work" {
		t.Fatalf("remotes after join: default %q, %+v", saved.Default, saved.Remotes)
	}
	data, err := os.ReadFile(known)
	if err != nil || string(data) != "[lab.tailnet]:2222 "+hostKey+"\n" {
		t.Fatalf("known_hosts = %q, %v", data, err)
	}
	for _, line := range []string{"Keeping your remote work", "added lab.", "lab: ready."} {
		if !strings.Contains(out, line) {
			t.Fatalf("output lacks %q:\n%s", line, out)
		}
	}
}

func TestRedeemingACodePinsTheHostAndExplainsARefusal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stand-in ssh needs a POSIX shell")
	}
	dir := t.TempDir()
	hostKey := testHostKey(t)
	script := "#!/bin/sh\nD=" + quote(dir) + "\nprintf '%s\\n' \"$@\" > \"$D/args\"\ncat > \"$D/request\"\n" +
		"for a; do case \"$a\" in UserKnownHostsFile=*) cp \"${a#UserKnownHostsFile=}\" \"$D/known\" ;; esac; done\n" +
		"if [ -e \"$D/refuse\" ]; then echo 'agent@lab.tailnet: Permission denied (publickey).' >&2; exit 255; fi\n" +
		"printf '%s' '{\"device\":\"laptop\",\"registry\":[{\"name\":\"lab\",\"host\":\"lab.tailnet\",\"host_keys\":[\"" + hostKey + "\"]}]}'\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	token := joinToken{Name: "lab", Host: "lab.tailnet", Port: 2222, User: "agent", HostKeys: []string{hostKey}, Secret: make([]byte, 24)}
	answer, err := redeemJoinToken(token, "laptop", "ssh-ed25519 AAAAdevice")
	if err != nil || answer.Device != "laptop" || len(answer.Registry) != 1 || answer.Registry[0].Name != "lab" {
		t.Fatalf("answer %+v, %v", answer, err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	for _, want := range []string{"StrictHostKeyChecking=yes", "IdentitiesOnly=yes", "-p\n2222\n", "-l\nagent\n", "--\nlab.tailnet\njara _join\n"} {
		if !strings.Contains(string(args), want) {
			t.Fatalf("ssh args lack %q:\n%s", want, args)
		}
	}
	if known, _ := os.ReadFile(filepath.Join(dir, "known")); string(known) != "[lab.tailnet]:2222 "+hostKey+"\n" {
		t.Fatalf("pinned host keys %q", known)
	}
	if request, _ := os.ReadFile(filepath.Join(dir, "request")); string(request) != `{"device":"laptop","key":"ssh-ed25519 AAAAdevice"}` {
		t.Fatalf("join request %s", request)
	}
	if err = os.WriteFile(filepath.Join(dir, "refuse"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = redeemJoinToken(token, "laptop", "ssh-ed25519 AAAAdevice"); err == nil || !strings.Contains(err.Error(), "refused the code") {
		t.Fatalf("refused code: %v", err)
	}
}
