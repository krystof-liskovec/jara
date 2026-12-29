// Package access carries shells and port forwards to a worker over a
// stream: the frames a terminal sends, the worker's pseudo-terminal, the
// owner's terminal, and local listeners for forwards.
package access

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"sync"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/term"

	"krystof.liskovec/jara/internal/wire"
)

// Frames from the terminal to the shell: a kind byte, a 4-byte big-endian
// length and the payload; a resize carries rows and columns as two
// big-endian uint16.
const (
	frameData   byte = 0
	frameResize byte = 1
	maxFrame         = 1 << 20
)

func writeFrame(w io.Writer, kind byte, payload []byte) error {
	head := make([]byte, 5, 5+len(payload))
	head[0] = kind
	binary.BigEndian.PutUint32(head[1:], uint32(len(payload)))
	_, err := w.Write(append(head, payload...))
	return err
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var head [5]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(head[1:])
	if n > maxFrame {
		return 0, nil, fmt.Errorf("a shell frame of %d bytes", n)
	}
	payload := make([]byte, n)
	_, err := io.ReadFull(r, payload)
	return head[0], payload, err
}

func resizeFrame(rows, cols uint16) []byte {
	var p [4]byte
	binary.BigEndian.PutUint16(p[:2], rows)
	binary.BigEndian.PutUint16(p[2:], cols)
	return p[:]
}

// Input sends keystrokes to a shell stream.
func Input(w io.Writer, data []byte) error { return writeFrame(w, frameData, data) }

// Resize tells a shell stream the terminal's new size.
func Resize(w io.Writer, rows, cols uint16) error {
	return writeFrame(w, frameResize, resizeFrame(rows, cols))
}

var termRE = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}$`)

// RemoteTerminalEnv is set in a worker's shell: its terminal is across the
// network, as SSH_CONNECTION says for an SSH login.
const RemoteTerminalEnv = "JARA_REMOTE_TERMINAL"

// ServeShell runs the user's login shell in a pseudo-terminal for the
// stream, until either ends.
func ServeShell(conn net.Conn, h wire.ShellHeader, dir string) error {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
		if _, err := os.Stat("/bin/bash"); err == nil {
			shell = "/bin/bash"
		}
	}
	cmd := exec.Command(shell, "-l")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), RemoteTerminalEnv+"=1")
	if termRE.MatchString(h.Term) {
		cmd.Env = append(cmd.Env, "TERM="+h.Term)
	}
	size := &pty.Winsize{Rows: max(h.Rows, 1), Cols: max(h.Cols, 1)}
	tty, err := pty.StartWithSize(cmd, size)
	if err != nil {
		return err
	}
	defer tty.Close()
	go func() {
		for {
			kind, payload, err := readFrame(conn)
			if err != nil {
				_ = cmd.Process.Signal(syscall.SIGHUP)
				return
			}
			switch kind {
			case frameData:
				if _, err = tty.Write(payload); err != nil {
					return
				}
			case frameResize:
				if len(payload) == 4 {
					_ = pty.Setsize(tty, &pty.Winsize{Rows: binary.BigEndian.Uint16(payload[:2]), Cols: binary.BigEndian.Uint16(payload[2:])})
				}
			}
		}
	}()
	_, _ = io.Copy(conn, tty) // ends when the shell exits (EIO)
	err = cmd.Wait()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil // the shell's own status is the user's business
	}
	return err
}

// Terminal connects this process's terminal to a shell stream until the
// shell exits.
func Terminal(conn net.Conn) error {
	in := int(os.Stdin.Fd())
	if term.IsTerminal(in) {
		state, err := term.MakeRaw(in)
		if err != nil {
			return err
		}
		defer term.Restore(in, state)
	}
	var mu sync.Mutex
	send := func(kind byte, payload []byte) error {
		mu.Lock()
		defer mu.Unlock()
		return writeFrame(conn, kind, payload)
	}
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	defer signal.Stop(resized)
	go func() {
		for range resized {
			if cols, rows, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
				_ = send(frameResize, resizeFrame(uint16(rows), uint16(cols)))
			}
		}
	}()
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 && send(frameData, buf[:n]) != nil {
				return
			}
			if err != nil {
				return
			}
		}
	}()
	_, err := io.Copy(os.Stdout, conn)
	return err
}

// Header is a shell header for this process's terminal.
func Header(worker string) wire.ShellHeader {
	h := wire.ShellHeader{Type: wire.StreamShell, Worker: worker, Rows: 24, Cols: 80, Term: os.Getenv("TERM")}
	if cols, rows, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
		h.Rows, h.Cols = uint16(rows), uint16(cols)
	}
	return h
}
