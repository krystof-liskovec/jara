package machine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/sshkey"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

// JoinAnswer mirrors the control plane's answer to `jara _join`.
type JoinAnswer struct {
	MachineID string `json:"machine_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Role      string `json:"role,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Joined is what Join did: the configuration it wrote and, with --replace,
// the machine this one was before and whether its control plane heard that
// it left.
type Joined struct {
	Config
	Previous   *Config // the join it replaced
	LeaveError error   // why the previous control plane did not hear it
	// HandedOver says the running link (a client's daemon, a worker) handed
	// the previous join's sessions over first; HandoverTimedOut that it was
	// still at it.
	HandedOver, HandoverTimedOut bool
	// Moved are the client's folders it took to the new control plane,
	// Rehomed the ones at home on the new machine when it joined the same
	// one again; Skipped stay on the previous one (name: why).
	Moved, Rehomed []string
	Skipped        map[string]string
}

// Join redeems an invite code: it logs in with the code's key, which may
// only run `jara _join`, sends this machine's name and a new public key, and
// writes the configuration the link needs. Every join has its own key: the
// control plane keeps a revoked machine's key, so an old one cannot join it
// again. Replacing a join tells the control plane left that this machine
// left, once the new join is saved (until then the old one stays as it was)
// and the running link handed the old join's sessions over.
func Join(ctx context.Context, dir, code, name string, replace bool) (Joined, error) {
	return join(ctx, dir, code, name, replace, func(string) {})
}

// join is Join, saying what it waits for.
func join(ctx context.Context, dir, code, name string, replace bool, say func(string)) (Joined, error) {
	invite, err := wire.DecodeInvite(code)
	if err != nil {
		return Joined{}, termout.Fail(err.Error(), newCode)
	}
	if invite.Expired(time.Now()) {
		return Joined{}, termout.Fail("The invite code expired", newCode)
	}
	var previous *Config
	if existing, err := Load(dir); err == nil && !replace {
		return Joined{}, termout.Fail(fmt.Sprintf("This machine already joined a control plane as %s, a %s", existing.Name, existing.Role),
			"Join another one instead with `jara join CODE --replace`")
	} else if err == nil {
		previous = &existing
	} else if !errors.Is(err, ErrNotJoined) && !replace {
		return Joined{}, err
	}
	if name == "" {
		name = defaultName()
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return Joined{}, err
	}
	key, err := sshkey.Generate()
	if err != nil {
		return Joined{}, err
	}
	public := sshkey.Public(key)
	scratch, err := os.MkdirTemp("", "jara-join-")
	if err != nil {
		return Joined{}, err
	}
	defer os.RemoveAll(scratch)
	inviteKey, known := filepath.Join(scratch, "key"), filepath.Join(scratch, "known_hosts")
	if err = os.WriteFile(inviteKey, sshkey.PrivatePEM(invite.Key(), "jara-invite"), 0600); err != nil {
		return Joined{}, err
	}
	if err = os.WriteFile(known, []byte(wire.KnownHosts(invite.Addresses, invite.HostKeys)), 0600); err != nil {
		return Joined{}, err
	}
	request, _ := json.Marshal(cpstore.JoinRequest{Name: name, PublicKey: public, OS: runtime.GOOS, Arch: runtime.GOARCH})
	var answer JoinAnswer
	var failures []string
	for _, address := range invite.Addresses {
		answer, err = redeem(ctx, address, invite.User, inviteKey, known, request)
		if err == nil {
			break
		}
		failures = append(failures, err.Error())
		if answer.Error != "" { // the control plane answered: another address would answer the same
			break
		}
	}
	if err != nil {
		hints := failures
		if answer.Error != "" || strings.Contains(strings.Join(failures, " "), "refused the code") {
			hints = append(hints, "", newCode)
		}
		return Joined{}, termout.Fail("Could not join the control plane", hints...)
	}
	c := Config{MachineID: answer.MachineID, Name: answer.Name, Role: answer.Role,
		Addresses: invite.Addresses, User: invite.User, HostKeys: invite.HostKeys}
	joined := Joined{Config: c, Previous: previous}
	// The previous join as it was, to leave from once the new one is in its
	// place.
	previousDir := filepath.Join(scratch, "previous")
	if previous != nil {
		if err = snapshotJoin(dir, previousDir, *previous); err != nil {
			joined.LeaveError = err
			previous = nil
		}
	}
	if err = fsutil.WritePrivateFile(keyPath(dir), sshkey.PrivatePEM(key, "jara-machine")); err != nil {
		return Joined{}, err
	}
	if err = os.WriteFile(knownHostsPath(dir), []byte(wire.KnownHosts(c.Addresses, c.HostKeys)), 0600); err != nil {
		return Joined{}, err
	}
	if err = save(dir, c); err != nil {
		return Joined{}, err
	}
	if previous != nil {
		waited, gaveUp := awaitHandover(ctx, dir, previous.MachineID, say)
		joined.HandedOver, joined.HandoverTimedOut = waited && !gaveUp, gaveUp
		if previous.Role == "client" {
			var moved moveResult
			moved, joined.LeaveError = moveAndLeave(ctx, dir, previousDir, *previous, c.MachineID)
			joined.Moved, joined.Rehomed, joined.Skipped = moved.Moved, moved.Rehomed, moved.Skipped
			if len(moved.Moved) > 0 {
				nudgeImport(dir)
			}
		} else {
			joined.LeaveError = revokeSelf(ctx, previousDir, *previous)
		}
	}
	return joined, nil
}

// snapshotJoin copies the join c in dir, its key, known hosts and
// configuration, to another folder.
func snapshotJoin(dir, to string, c Config) error {
	key, err := os.ReadFile(keyPath(dir))
	if err != nil {
		return err
	}
	if err = os.MkdirAll(to, 0700); err != nil {
		return err
	}
	if err = fsutil.WritePrivateFile(keyPath(to), key); err != nil {
		return err
	}
	if err = fsutil.WritePrivateFile(knownHostsPath(to), []byte(wire.KnownHosts(c.Addresses, c.HostKeys))); err != nil {
		return err
	}
	return save(to, c)
}

// newCode is where a new invite code comes from.
const newCode = "Get a new code on the control plane's host: `jara-cp invite --client` (or `--worker`)"

func redeem(ctx context.Context, address, user, key, known string, request []byte) (JoinAnswer, error) {
	var answer JoinAnswer
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", append(sshArgs(address, user, key, known), "jara _join")...)
	cmd.Stdin = bytes.NewReader(append(request, '\n'))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	if json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &answer) == nil {
		if answer.Error != "" {
			return answer, fmt.Errorf("the control plane refused: %s", answer.Error)
		}
		if answer.MachineID != "" && cpstore.ValidRole(answer.Role) {
			return answer, nil
		}
	}
	detail := strings.TrimSpace(stderr.String())
	if strings.Contains(detail, "Permission denied") {
		detail = "the control plane refused the code: it was used, cancelled or expired"
	} else if detail == "" && runErr != nil {
		detail = runErr.Error()
	} else if detail == "" {
		detail = "unexpected answer " + strconv.Quote(stdout.String())
	}
	return answer, fmt.Errorf("%s: %s", address, detail)
}

// sshArgs are the options of every connection to the control plane: only
// the given key, the host keys pinned, no agent, no forwarding, no config,
// compressed. No SSH keepalives: the link's own pings find a dead link
// (wire.Client), and a join has a deadline.
func sshArgs(address, user, key, known string) []string {
	host, port, _ := wire.SplitAddress(address)
	return []string{"-F", "none", "-T", "-i", key,
		"-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes", "-o", "UserKnownHostsFile=" + known, "-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "ConnectTimeout=15", "-o", "Compression=yes",
		"-o", "ForwardAgent=no", "-o", "ClearAllForwardings=yes",
		"-p", strconv.Itoa(port), "-l", user, "--", host}
}

var nameUnsafe = regexp.MustCompile(`[^a-z0-9-]+`)

// defaultName is the host name, made into a machine name.
func defaultName() string {
	host, _ := os.Hostname()
	name := strings.Trim(nameUnsafe.ReplaceAllString(strings.ToLower(strings.Split(host, ".")[0]), "-"), "-")
	if len(name) > 63 {
		name = name[:63]
	}
	if !cpstore.NameRE.MatchString(name) {
		return "machine"
	}
	return name
}
