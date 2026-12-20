package machine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

// ErrRevoked means the control plane revoked this machine; it forgot the
// control plane and must join again.
var ErrRevoked error = termout.Fail("The control plane revoked this machine",
	"Join again with a new code from `jara-cp invite`: `jara join CODE`")

// Backoff between link attempts; tests shorten it.
var (
	backoffFirst = time.Second
	backoffMax   = 30 * time.Second
)

// Run keeps the link to the control plane up until ctx ends or the machine
// is revoked, reconnecting with backoff.
func Run(ctx context.Context, dir string, logger *log.Logger) error {
	c, err := Load(dir)
	if err != nil {
		return err
	}
	host := SessionHost
	if c.Role == "client" {
		host = ClientHost
	}
	sess := newSessions(dir, host, logger)
	sess.worker, sess.client = c.Role == "worker", c.Role == "client"
	useSelectedAgents(dir)
	if sess.worker {
		if onTrial(dir) {
			if err = selfCheck(dir); err != nil {
				// Exiting before the link makes the supervisor go back.
				recordUpdateFailure(dir, fmt.Sprintf("version %s failed its self-check: %v", readVersion(dir, "current"), err))
				return fmt.Errorf("self-check: %w", err)
			}
		}
	}
	// The session daemons this machine starts borrow logins through it.
	_ = os.Setenv(wire.CredentialSocketEnv, socketPath(dir))
	if err = addGitHelper(dir); err != nil {
		return err
	}
	current := &atomic.Pointer[wire.Session]{}
	sess.cp = newCheckpointer(dir, current, logger)
	sess.cp.visible = c.Role == "client"
	if c.Role == "client" && WatchSleep != nil {
		go WatchSleep(ctx.Done(), func(bool) { sess.beforeSleep() })
	}
	// The local socket outlives ctx until Run returns: the drain on the way
	// down still sends its final checkpoints through it.
	local, stopLocal := context.WithCancel(context.WithoutCancel(ctx))
	defer stopLocal()
	go serveLocal(local, dir, c.MachineID, current, sess, logger)
	go sess.housekeep(ctx)
	delay := backoffFirst
	for attempt := 0; ; attempt++ {
		// The control plane may have named new addresses meanwhile.
		c.Addresses = currentAddresses(dir, c.MachineID, c.Addresses)
		address := c.Addresses[attempt%len(c.Addresses)]
		up, err := runLink(ctx, dir, c, address, sess, current, logger)
		if ctx.Err() != nil {
			return nil
		}
		switch wire.ReasonOf(err) {
		case wire.ReasonRevoked:
			if joinedAs(dir, c.MachineID) { // not a join made since
				_ = forget(dir)
			}
			return ErrRevoked
		case wire.ReasonUpgradeRequired, wire.ReasonNotPermitted:
			logger.Printf("the control plane refused the link: %v", err)
			delay = backoffMax
		}
		if up {
			delay = backoffFirst
		}
		if err != nil {
			logger.Printf("link to %s: %v", address, err)
		}
		wait := delay + time.Duration(rand.Int64N(int64(delay/4)+1))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		delay = min(delay*2, backoffMax)
	}
}

// runLink runs one link and reports whether it came up.
func runLink(parent context.Context, dir string, c Config, address string, sess *sessions, current *atomic.Pointer[wire.Session], logger *log.Logger) (bool, error) {
	// The link outlives parent by the drain: a shutdown still reports to
	// the control plane before the link ends.
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", append(sshArgs(address, c.User, keyPath(dir), knownHostsPath(dir)), "jara _link")...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // a terminal's Ctrl-C reaches jara, which drains first
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return false, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		return false, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	sshFailed := func() error {
		cancel()
		<-exited
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return fmt.Errorf("ssh: %s", lastLine(detail))
		}
		return fmt.Errorf("the connection closed")
	}
	session, err := wire.Client(wire.Pipe(stdout, stdin))
	if err != nil {
		return false, err
	}
	defer session.Close()
	stream, err := session.Open(wire.ControlHeader{Type: wire.StreamControl})
	if err != nil {
		if wire.ReasonOf(err) != "" {
			return false, err
		}
		return false, sshFailed()
	}
	revoked := make(chan struct{})
	control := wire.NewConn(stream, func(ctx context.Context, method string, params json.RawMessage, note bool) (any, error) {
		if method == wire.MethodRevoked && note {
			select {
			case <-revoked:
			default:
				close(revoked)
			}
			return nil, nil
		}
		if method == wire.MethodAgentsAvailable && note && c.Role == "client" {
			var p wire.AgentsAvailableParams
			if json.Unmarshal(params, &p) == nil {
				saveAgentOffer(dir, p)
			}
			return nil, nil
		}
		if method == wire.MethodCPAddresses && note {
			var p wire.AddressesParams
			if json.Unmarshal(params, &p) == nil {
				adoptAddresses(dir, c.MachineID, p.Addresses, address, logger)
			}
			return nil, nil
		}
		if method == wire.MethodCPUpgrading && note && c.Role == "client" {
			markUpgrading(dir)
			logger.Printf("the control plane is upgrading itself")
			return nil, nil
		}
		if method == wire.MethodReleaseAvailable && note && c.Role == "client" {
			var p wire.UpdateParams
			if json.Unmarshal(params, &p) == nil {
				saveRelease(dir, &p)
				logger.Printf("Jara %s is available: jara update", p.Version)
			}
			return nil, nil
		}
		if note && method != wire.MethodSessionNotice {
			return nil, nil
		}
		if method == wire.MethodAgentsInstall { // workers and clients, with sessions or not
			p, err := decode[wire.AgentsInstallParams](params)
			if err != nil {
				return nil, err
			}
			return sess.installAgentsNow(ctx, session, p)
		}
		return sess.handle(ctx, method, params)
	})
	helloCtx, helloDone := context.WithTimeout(ctx, 30*time.Second)
	var welcome wire.Welcome
	err = control.Call(helloCtx, wire.MethodHello, hello(c, dir), &welcome)
	helloDone()
	if err != nil {
		if wire.ReasonOf(err) != "" {
			return false, err
		}
		return false, sshFailed()
	}
	logger.Printf("linked to the control plane at %s as %s (%s, link %d)", address, c.Name, c.Role, welcome.LinkVersion)
	if welcome.Limited {
		next := "the control plane updates it"
		if c.Role == "client" {
			next = "install the update: jara update"
		}
		logger.Printf("this Jara (%s) is too old for the control plane (%s): it only uploads its offline work; %s",
			buildinfo.Version(), welcome.CPVersion, next)
	}
	confirmVersion(dir)
	clearUpdateFailure(dir) // the control plane has it
	adoptAddresses(dir, c.MachineID, welcome.Addresses, address, logger)
	if c.Role == "client" {
		saveRelease(dir, welcome.Release.Artifact)
		saveAgentOffer(dir, wire.AgentsAvailableParams{Versions: welcome.Release.Agents, Artifacts: welcome.Release.AgentArtifacts})
		clearUpgrading(dir)
	}
	sess.reconcile(ctx, welcome.Leases, sess.resumeOffline(ctx, control))
	sess.forgetReported()
	go sess.serveStreams(ctx, session)
	go ship(ctx, control, logger, sess.waitsToBeTold)
	sess.cp.linked(control, welcome)
	sess.control.Store(control)
	current.Store(session)
	defer current.CompareAndSwap(session, nil)
	go sess.registerPending(ctx, control)
	if c.Role == "client" {
		go sess.importMoved()
	}
	interval := time.Duration(max(welcome.HeartbeatSeconds, 1)) * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	stateTicker := time.NewTicker(stateInterval)
	defer stateTicker.Stop()
	for {
		select {
		case <-parent.Done():
			var kept func(string) bool
			if errors.Is(context.Cause(parent), errRejoined) && c.Role == "client" &&
				slices.Contains(welcome.Features, wire.FeatureWorkspaceMove) {
				kept = func(workspace string) bool { _, ok := Folder(dir, workspace); return ok }
			}
			sess.drain(control, kept)
			return true, nil
		case done := <-sess.sleeping:
			// Going to sleep: drain, then end this link; the next one, after
			// the machine wakes, is not draining, so work returns home.
			sess.drain(control, nil)
			close(done)
			return true, errors.New("the machine is going to sleep")
		case <-revoked:
			return true, wire.Errorf(wire.ReasonRevoked, "revoked")
		case <-control.Done():
			select {
			case <-revoked:
				return true, wire.Errorf(wire.ReasonRevoked, "revoked")
			default:
			}
			return true, fmt.Errorf("the link closed")
		case <-stateTicker.C:
			all, changed := sess.states()
			sess.cp.tick(ctx, all, sess.workRead())
			for _, st := range changed {
				if st.State == wire.StateEnded {
					sess.cp.final(ctx, st.Workspace, st.Epoch) // before the lease ends
				}
				if err := control.Notify(wire.MethodSessionState, st); err != nil {
					return true, fmt.Errorf("report a session state: %w", err)
				}
				if st.State == wire.StateEnded {
					sess.drop(st.Workspace)
				}
			}
		case <-ticker.C:
			all := sess.heartbeat()
			if all == nil {
				all = []wire.SessionState{}
			}
			if err := control.Notify(wire.MethodHeartbeat, wire.Heartbeat{Sessions: all}); err != nil {
				return true, fmt.Errorf("send a heartbeat: %w", err)
			}
		}
	}
}

func hello(c Config, dir string) wire.Hello {
	return wire.Hello{
		Capabilities:  capabilities(c, dir),
		UpdateFailure: takeUpdateFailure(dir),
		LinkVersions:  [2]int{wire.MinLinkVersion, wire.LinkVersion},
		Machine:       wire.MachineInfo{Name: c.Name, Role: c.Role, OS: runtime.GOOS, Arch: runtime.GOARCH},
		JaraVersion:   buildinfo.Version(),
		Agents:        agentVersions(),
	}
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// fileExists is used by status output.
func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// capabilities are what the hello tells about this machine beyond its role.
func capabilities(c Config, dir string) map[string]any {
	out := workerImage(c)
	if c.Role == "client" && Serves(dir) {
		out = map[string]any{wire.CapabilityServes: true}
	}
	return out
}
