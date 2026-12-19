package controlplane

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"golang.org/x/term"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

const authUsage = `jara cp auth: the provider logins the control plane holds

  jara cp auth status     which logins the control plane has
  jara cp auth codex      sign the token keeper in to ChatGPT (device code)
  jara cp auth claude     sign a Claude subscription in (a link to open, a code to paste),
                          or store a token from claude setup-token piped in
  jara cp auth git HOST [--username U]   store an HTTPS token for a Git host (read from stdin)
  jara cp auth remove NAME               forget a login (codex, claude, git:HOST)
`

// setupTokenLifetime is how long a claude setup-token token is assumed to
// last; the control plane warns before then.
const setupTokenLifetime = 365 * 24 * time.Hour

func authCommand(home string, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		termout.Stdout().Help(authUsage)
		return nil
	}
	switch args[0] {
	case "status":
		a, err := Admin(home, AdminRequest{Command: "credentials"})
		if err != nil {
			return err
		}
		out := termout.Stdout()
		if len(a.Credentials) == 0 {
			out.Info("No logins yet.")
			out.Hint("Sign in with `jara cp auth codex` and `jara cp auth claude`")
			return nil
		}
		table := out.Table("PROVIDER", "KIND", "ACCOUNT", "UPDATED", "EXPIRES")
		for _, c := range a.Credentials {
			expires := "-"
			if c.ExpiresAt != 0 {
				expires = time.Unix(c.ExpiresAt, 0).Format("2006-01-02")
			}
			table.Row(c.Provider, c.Kind, c.Account, time.Unix(c.UpdatedAt, 0).Format("2006-01-02 15:04"), expires)
		}
		table.Flush()
		return nil
	case "codex":
		return authCodex(home)
	case "claude":
		return authClaude(home)
	case "git":
		return authGit(home, args[1:])
	case "remove":
		if len(args) != 2 {
			return termout.Usage("jara cp auth remove NAME")
		}
		if _, err := Admin(home, AdminRequest{Command: "credential-remove", Target: args[1]}); err != nil {
			return err
		}
		out := termout.Stdout()
		out.Success("Removed %s", args[1])
		out.Hint("Tokens already lent stay valid until they expire.")
		return nil
	case "lease":
		// Hidden, for the owner and the spikes: prints a credential's
		// material as JSON. Machines will lease over their link instead.
		// --refresh makes the keeper refresh first, as a 401 would.
		refresh := len(args) == 3 && args[2] == "--refresh"
		if len(args) != 2 && !refresh {
			return termout.Usage("jara cp auth lease codex|claude [--refresh]")
		}
		req := AdminRequest{Command: "credential-lease", Target: args[1]}
		if refresh {
			req.Value = "refresh"
		}
		a, err := Admin(home, req)
		if err != nil {
			return err
		}
		fmt.Println(a.Value)
		return nil
	}
	return termout.Fail("Unknown command `jara cp auth "+args[0]+"`", "See `jara cp auth help`")
}

// authCodex signs the token keeper in with a device code, in this terminal.
func authCodex(home string) error {
	if err := os.MkdirAll(keeperHome(home), 0700); err != nil {
		return err
	}
	cmd := exec.Command(codexBinary(), "login", "--device-auth")
	cmd.Env = append(os.Environ(), "CODEX_HOME="+keeperHome(home))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("codex login: %w", err)
	}
	token, err := readKeeperToken(home)
	if err != nil {
		return err
	}
	if _, err = Admin(home, AdminRequest{Command: "credential-set", Target: "codex", Role: "chatgpt", Name: token.AccountID}); err != nil {
		return err
	}
	out := termout.Stdout()
	out.Success("The control plane holds the Codex login")
	out.Hint("Machines get access tokens from it.")
	return nil
}

// authClaude stores a setup-token token, typed (hidden) or piped in.
func authClaude(home string) error {
	token, err := signInClaude(home)
	if err != nil {
		termout.Stderr().Warn("The sign-in did not finish: %v", err)
	}
	if token == "" {
		if token, err = readSecret("Run `claude setup-token` (anywhere), then paste the token here:"); err != nil {
			return termout.Fail("No token to read", "Pipe the token from `claude setup-token` into `jara cp auth claude`")
		}
	}
	if !validSetupToken(token) {
		return termout.Fail("That does not look like a token from `claude setup-token`")
	}
	if _, err := Admin(home, AdminRequest{Command: "credential-set", Target: "claude", Role: "setup-token", Value: token}); err != nil {
		return err
	}
	out := termout.Stdout()
	out.Success("The control plane holds the Claude Code token")
	out.Hint("Machines get it per session.")
	return nil
}

// authGit stores a Git host's HTTPS token, typed (hidden) or piped in.
func authGit(home string, args []string) error {
	if len(args) != 1 && (len(args) != 3 || args[1] != "--username") || !hostRE.MatchString(args[0]) {
		return termout.Usage("jara cp auth git HOST [--username U]", "For example `jara cp auth git github.com`")
	}
	username := ""
	if len(args) == 3 {
		username = args[2]
	}
	token, err := readSecret("Paste the token for " + args[0] + ":")
	if err != nil || token == "" || strings.ContainsAny(token, " \t\r\n") {
		return termout.Fail("Give the token on stdin, one line")
	}
	if _, err = Admin(home, AdminRequest{Command: "credential-set", Target: wire.GitCredentialName(args[0]), Role: "https-token", Name: username, Value: token}); err != nil {
		return err
	}
	out := termout.Stdout()
	out.Success("The control plane holds the token for %s", args[0])
	out.Hint("Sessions' Git gets it when it asks.")
	return nil
}

var hostRE = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]+)?$`)

// readSecret reads one line, hidden when typed.
func readSecret(prompt string) (string, error) {
	var token string
	if term.IsTerminal(int(os.Stdin.Fd())) {
		termout.Stderr().Ask("%s", prompt)
		data, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", err
		}
		token = string(data)
	} else {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("nothing on stdin")
		}
		token = line
	}
	return strings.TrimSpace(token), nil
}

// credentialAdmin serves the credential commands of AdminRequest.
func (s *Server) credentialAdmin(ctx context.Context, r AdminRequest, a *AdminAnswer) error {
	switch r.Command {
	case "credentials":
		list, err := s.store.Credentials(ctx)
		a.Credentials = list
		return err
	case "credential-set":
		c := cpstore.Credential{Provider: r.Target, Kind: r.Role, Account: r.Name}
		switch r.Target {
		case "claude":
			c.Secret, c.ExpiresAt = []byte(r.Value), time.Now().Add(setupTokenLifetime).Unix()
		case "codex":
		default:
			if !strings.HasPrefix(r.Target, "git:") {
				return fmt.Errorf("unknown provider %q", r.Target)
			}
			c.Secret = []byte(r.Value)
		}
		return s.store.SetCredential(ctx, c, "owner")
	case "credential-remove":
		return notFound(s.store.RemoveCredential(ctx, r.Target, "owner"), "login", r.Target)
	case "credential-lease":
		var material any
		switch r.Target {
		case "codex":
			token, err := s.codexToken(ctx, r.Value == "refresh")
			if err != nil {
				return err
			}
			material = token
		case "claude":
			c, err := s.store.Credential(ctx, "claude")
			if errors.Is(err, cpstore.ErrNotFound) {
				return fmt.Errorf("the control plane has no Claude Code token: jara cp auth claude")
			}
			if err != nil {
				return err
			}
			material = map[string]any{"token": string(c.Secret), "expires_at": c.ExpiresAt}
		default:
			return fmt.Errorf("unknown provider %q", r.Target)
		}
		data, _ := json.Marshal(material)
		a.Value = string(data)
		return nil
	}
	return fmt.Errorf("unknown command %q", r.Command)
}

// lendCredential lends a worker holding a lease the login a session needs.
func (s *Server) lendCredential(ctx context.Context, l *link, p wire.CredentialParams) (wire.Credential, error) {
	leases, err := s.store.ActiveLeases(ctx, l.machine.ID)
	if err != nil {
		return wire.Credential{}, wire.Errorf(wire.ReasonUnavailable, "read the leases: %v", err)
	}
	if len(leases) == 0 {
		return wire.Credential{}, wire.Errorf(wire.ReasonNotPermitted, "%s runs no session", l.machine.Name)
	}
	var out wire.Credential
	switch p.Provider {
	case wire.ProviderCodex:
		token, err := s.codexToken(ctx, p.Refresh)
		if err != nil {
			return out, wire.Errorf(wire.ReasonUnavailable, "%v", err)
		}
		out = wire.Credential{AccessToken: token.AccessToken, AccountID: token.AccountID, ExpiresAt: token.ExpiresAt}
	case wire.ProviderGit:
		c, err := s.store.Credential(ctx, wire.GitCredentialName(p.Host))
		if errors.Is(err, cpstore.ErrNotFound) {
			return out, nil // none for this host: Git asks elsewhere
		}
		if err != nil {
			return out, wire.Errorf(wire.ReasonUnavailable, "%v", err)
		}
		out = wire.Credential{Username: c.Account, Token: string(c.Secret)}
	case wire.ProviderClaude:
		c, err := s.store.Credential(ctx, "claude")
		if errors.Is(err, cpstore.ErrNotFound) {
			return out, wire.Errorf(wire.ReasonUnavailable, "the control plane has no Claude Code token: jara cp auth claude")
		}
		if err != nil {
			return out, wire.Errorf(wire.ReasonUnavailable, "%v", err)
		}
		out = wire.Credential{Token: string(c.Secret), ExpiresAt: c.ExpiresAt}
	default:
		return out, &wire.Error{Code: wire.CodeInvalidParams, Message: "unknown provider"}
	}
	if p.Provider == wire.ProviderGit && out.Token == "" {
		return out, nil
	}
	detail := map[string]any{"provider": p.Provider}
	if p.Provider == wire.ProviderGit {
		detail["provider"] = wire.GitCredentialName(p.Host)
	}
	if p.Refresh {
		detail["refresh"] = true
	}
	_ = s.store.Record(ctx, l.machine.ID, "credential.lease", l.machine.ID, detail)
	return out, nil
}

// warnLent tells the owner which lent logins a revoked machine may still
// hold: a lent token cannot be recalled.
func warnLent(name string, lent []cpstore.Lent) {
	out := termout.Stdout()
	for _, l := range lent {
		when := time.Unix(l.At, 0).Format("2006-01-02 15:04")
		switch l.Provider {
		case wire.ProviderCodex:
			out.Warn("%s was lent a Codex access token (last %s); it stays valid for up to 10 days", name, when)
			out.Hint("If the machine is lost, sign the control plane's ChatGPT login out in your OpenAI account and run `jara cp auth codex` again.")
		case wire.ProviderClaude:
			out.Warn("%s was lent the Claude Code token (last %s); it stays valid until it expires", name, when)
			out.Hint("If the machine is lost, revoke the token in your Claude account settings and run `jara cp auth claude` with a new one.")
		default:
			if host, ok := strings.CutPrefix(l.Provider, "git:"); ok {
				out.Warn("%s was lent the Git token for %s (last %s)", name, host, when)
				out.Hint("If the machine is lost, revoke the token at " + host + " and store a new one with `jara cp auth git " + host + "`.")
			}
		}
	}
}
