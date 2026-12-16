package jara

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/machine"
)

// clientDrainTimeout bounds handing a client's sessions over when the daemon
// stops; the unit's TimeoutStopSec is longer.
const clientDrainTimeout = 25 * time.Second

func daemonDir() string { return filepath.Join(fsutil.DataRoot(), "daemon") }

func daemonSocketPath() string { return filepath.Join(daemonDir(), "daemon.sock") }

// daemonMessage is one request to the Jara daemon (only ping), and its answer.
type daemonMessage struct {
	Op      string `json:"op"`
	PID     int    `json:"pid,omitempty"`
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

var errNoDaemon = errors.New("the Jara daemon is not running")

// callDaemon sends one request to this user's Jara daemon.
func callDaemon(request daemonMessage) (daemonMessage, error) {
	conn, err := net.DialTimeout("unix", daemonSocketPath(), 500*time.Millisecond)
	if err != nil {
		return daemonMessage{}, errNoDaemon
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	if err = json.NewEncoder(conn).Encode(request); err != nil {
		return daemonMessage{}, err
	}
	var answer daemonMessage
	if err = json.NewDecoder(conn).Decode(&answer); err != nil {
		return daemonMessage{}, fmt.Errorf("read the Jara daemon's answer: %w", err)
	}
	if answer.Error != "" {
		return answer, errors.New(answer.Error)
	}
	return answer, nil
}

// runDaemon is `jara daemon run`: a client's link to its control plane,
// normally started by the service manager. Stopping it hands the client's
// running sessions over to workers first.
func runDaemon() error {
	path := daemonSocketPath()
	if len(path) >= 100 {
		return fmt.Errorf("Jara data path is too long for the daemon socket: %s", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if _, err := callDaemon(daemonMessage{Op: "ping"}); err == nil {
		return fmt.Errorf("the Jara daemon is already running")
	}
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	defer os.Remove(path)
	if err = os.Chmod(path, 0600); err != nil {
		listener.Close()
		return err
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(signals)
	fmt.Fprintf(os.Stderr, "Jara daemon %s started (pid %d).\n", buildinfo.Version(), os.Getpid())
	linkCtx, endLink := context.WithCancel(context.Background())
	defer endLink()
	linkDone := make(chan struct{})
	go func() {
		defer close(linkDone)
		machine.RunIfJoined(linkCtx, "client", log.New(os.Stderr, "", log.LstdFlags))
	}()
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go serveDaemon(conn)
		}
	}()
	received := <-signals
	listener.Close()
	fmt.Fprintf(os.Stderr, "Jara daemon stopping (%v); handing running sessions over.\n", received)
	endLink()
	select {
	case <-linkDone:
	case <-time.After(clientDrainTimeout):
	}
	return nil
}

func serveDaemon(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	var request daemonMessage
	if err != nil || json.Unmarshal(line, &request) != nil {
		return
	}
	answer := daemonMessage{Version: buildinfo.Version(), PID: os.Getpid()}
	if request.Op != "ping" {
		answer.Error = fmt.Sprintf("unknown daemon operation %q", request.Op)
	}
	_ = json.NewEncoder(conn).Encode(answer)
}
