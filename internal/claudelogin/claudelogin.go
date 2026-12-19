// Package claudelogin signs a Claude subscription in for Jara: it runs
// `claude setup-token` in a hidden terminal, shows its sign-in link, passes
// on the code the sign-in page gives, and returns the long-lived token the
// control plane hands to sessions. Claude Code's own screen never shows.
package claudelogin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
)

var (
	// TokenRE matches a setup-token token.
	TokenRE = regexp.MustCompile(`sk-ant-oat\d\d-[A-Za-z0-9_-]{20,}`)
	linkRE  = regexp.MustCompile(`https://\S+/oauth/authorize\?\S+`)
	// Claude Code draws with Ink: cursor moves stand for spaces.
	forwardRE = regexp.MustCompile(`\x1b\[(\d*)C`)
	escapeRE  = regexp.MustCompile(`\x1b\[[0-9;?<>=]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b[@-Z\\-_]`)
)

// Waits; variables so tests can shorten them.
var (
	LinkWait  = time.Minute
	TokenWait = 10 * time.Minute
)

// Prompter is how the sign-in talks to the person signing in.
type Prompter interface {
	// ShowLink shows the sign-in link to open in a browser.
	ShowLink(link string)
	// Code asks for the code the sign-in page shows. It may block until
	// the sign-in finishes on its own; ctx ends then.
	Code(ctx context.Context) (string, error)
}

// SetupToken runs claude setup-token with the binary claude and returns
// the token it prints.
func SetupToken(ctx context.Context, claude string, env []string, p Prompter) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, TokenWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, claude, "setup-token")
	cmd.Env = env
	// Wide enough that neither the link nor the token wraps.
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 2000, Rows: 50})
	if err != nil {
		return "", fmt.Errorf("start claude setup-token: %w", err)
	}
	defer terminal.Close()
	screen := &screen{changed: make(chan struct{}, 1)}
	exited := make(chan struct{})
	go func() {
		_, _ = io.Copy(screen, terminal)
		_ = cmd.Wait()
		close(exited)
	}()
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}()

	link, err := screen.await(ctx, exited, LinkWait, func(text string) string { return linkRE.FindString(text) })
	if err != nil {
		return "", fmt.Errorf("claude setup-token showed no sign-in link: %w", err)
	}
	p.ShowLink(link)

	codeCtx, stopAsking := context.WithCancel(ctx)
	defer stopAsking()
	codes := make(chan string, 1)
	failed := make(chan error, 1)
	go func() {
		code, err := p.Code(codeCtx)
		if err != nil {
			failed <- err
			return
		}
		codes <- code
	}()
	for {
		if token := TokenRE.FindString(screen.text()); token != "" {
			return token, nil
		}
		select {
		case code := <-codes:
			if code = strings.TrimSpace(code); code == "" {
				return "", errors.New("no code given")
			}
			if _, err = io.WriteString(terminal, code+"\r"); err != nil {
				return "", err
			}
		case err = <-failed:
			return "", err
		case <-screen.changed:
		case <-exited:
			if token := TokenRE.FindString(screen.text()); token != "" {
				return token, nil
			}
			return "", fmt.Errorf("claude setup-token ended without a token: %s", screen.last())
		case <-ctx.Done():
			return "", fmt.Errorf("no token within %s", TokenWait)
		}
	}
}

// screen keeps Claude Code's output as plain text.
type screen struct {
	mu      sync.Mutex
	raw     strings.Builder
	changed chan struct{}
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.raw.Write(p)
	s.mu.Unlock()
	select {
	case s.changed <- struct{}{}:
	default:
	}
	return len(p), nil
}

// text is the output so far, escapes removed and cursor moves as spaces.
func (s *screen) text() string {
	s.mu.Lock()
	raw := s.raw.String()
	s.mu.Unlock()
	return Plain(raw)
}

// Plain turns terminal output into text.
func Plain(raw string) string {
	raw = forwardRE.ReplaceAllStringFunc(raw, func(m string) string {
		n, err := strconv.Atoi(forwardRE.FindStringSubmatch(m)[1])
		if err != nil || n < 1 {
			n = 1
		}
		return strings.Repeat(" ", min(n, 200))
	})
	return strings.ReplaceAll(escapeRE.ReplaceAllString(raw, ""), "\r", "")
}

// last is the output's last few lines, to explain a failure.
func (s *screen) last() string {
	var lines []string
	for _, line := range strings.Split(s.text(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines[max(0, len(lines)-3):], " · ")
}

// await waits until find returns something in the output.
func (s *screen) await(ctx context.Context, exited <-chan struct{}, wait time.Duration, find func(string) string) (string, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		if found := find(s.text()); found != "" {
			return found, nil
		}
		select {
		case <-s.changed:
		case <-exited:
			if found := find(s.text()); found != "" {
				return found, nil
			}
			return "", fmt.Errorf("it ended: %s", s.last())
		case <-timer.C:
			return "", fmt.Errorf("nothing within %s: %s", wait, s.last())
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// Env is the environment to run claude setup-token in: on a machine
// without a display, no browser is tried.
func Env(openBrowser bool) []string {
	env := os.Environ()
	if !openBrowser {
		env = append(env, "BROWSER=true")
	}
	return env
}

// Terminal signs in through this process's terminal.
type Terminal struct {
	Out io.Writer
	In  io.Reader
	// Browser: a browser on this machine may have opened the link.
	Browser bool
}

// ShowLink prints the link to open.
func (t Terminal) ShowLink(link string) {
	fmt.Fprintln(t.Out, "Sign in to your Claude account (a subscription such as Pro or Max) at:")
	fmt.Fprintln(t.Out)
	fmt.Fprintln(t.Out, "  "+link)
	fmt.Fprintln(t.Out)
	if t.Browser {
		fmt.Fprintln(t.Out, "If a browser opened it here, finish there. Otherwise open it anywhere,")
		fmt.Fprintln(t.Out, "on your phone too, and paste the code the page shows.")
	} else {
		fmt.Fprintln(t.Out, "Open it in any browser, on your phone too, and paste the code the page shows.")
	}
}

// Code reads the code from a line of input.
func (t Terminal) Code(ctx context.Context) (string, error) {
	fmt.Fprint(t.Out, "Code: ")
	line := make(chan string, 1)
	go func() {
		var b strings.Builder
		buf := make([]byte, 1)
		for {
			n, err := t.In.Read(buf)
			if n > 0 && buf[0] != '\n' {
				b.WriteByte(buf[0])
			}
			if err != nil || (n > 0 && buf[0] == '\n') {
				line <- b.String()
				return
			}
		}
	}()
	select {
	case code := <-line:
		return code, nil
	case <-ctx.Done():
		fmt.Fprintln(t.Out)
		return "", ctx.Err()
	}
}
