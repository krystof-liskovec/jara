package controlplane

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/buildinfo"
	"krystof.liskovec/jara/internal/wire"
)

// The Codex token keeper: the control plane's ChatGPT login lives in its own
// CODEX_HOME, and only a `codex app-server` started for account calls ever
// uses its refresh token. Machines get the access token. See
// docs/v2/spike-s1-credentials.md.

// keeperHome is the keeper's CODEX_HOME.
func keeperHome(home string) string { return filepath.Join(home, "codex-keeper") }

// refreshBefore is how close to expiry an access token is refreshed: they
// last 10 days (spike S1), so the keeper refreshes in the last one.
const refreshBefore = 24 * time.Hour

// CodexToken is what a machine needs to run Codex on the keeper's login.
type CodexToken struct {
	AccessToken string `json:"access_token"`
	AccountID   string `json:"account_id"`
	ExpiresAt   int64  `json:"expires_at"`
}

type codexAuthFile struct {
	Tokens *struct {
		AccessToken string `json:"access_token"`
		AccountID   string `json:"account_id"`
	} `json:"tokens"`
}

func readKeeperToken(home string) (CodexToken, error) {
	data, err := os.ReadFile(filepath.Join(keeperHome(home), "auth.json"))
	if err != nil {
		return CodexToken{}, fmt.Errorf("the control plane has no Codex login: jara cp auth codex")
	}
	var auth codexAuthFile
	if err = json.Unmarshal(data, &auth); err != nil || auth.Tokens == nil || auth.Tokens.AccessToken == "" {
		return CodexToken{}, fmt.Errorf("the control plane's Codex login is not a ChatGPT login")
	}
	return CodexToken{AccessToken: auth.Tokens.AccessToken, AccountID: auth.Tokens.AccountID,
		ExpiresAt: jwtExpiry(auth.Tokens.AccessToken)}, nil
}

// jwtExpiry reads a JWT's exp claim without verifying it, or 0.
func jwtExpiry(token string) int64 {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	_ = json.Unmarshal(payload, &claims)
	return claims.Exp
}

// codexToken returns a fresh access token from the keeper, refreshing the
// login first when the token is about to expire (or force is set).
func (s *Server) codexToken(ctx context.Context, force bool) (CodexToken, error) {
	s.keeperMu.Lock()
	defer s.keeperMu.Unlock()
	token, err := readKeeperToken(s.home)
	if err != nil {
		return token, err
	}
	if force && time.Since(s.refreshed) < time.Minute {
		force = false // another machine's refusal refreshed it just now
	}
	if !force && token.ExpiresAt > time.Now().Add(refreshBefore).Unix() {
		return token, nil
	}
	if err = refreshKeeper(ctx, s.home); err != nil {
		return token, fmt.Errorf("refresh the Codex login: %w", err)
	}
	s.refreshed = time.Now()
	return readKeeperToken(s.home)
}

// refreshKeeper asks a `codex app-server` on the keeper's home to refresh.
func refreshKeeper(ctx context.Context, home string) error {
	return withKeeper(ctx, home, func(ctx context.Context, conn *wire.Conn) error {
		var account struct {
			Account json.RawMessage `json:"account"`
		}
		if err := conn.Call(ctx, "account/read", map[string]bool{"refreshToken": true}, &account); err != nil {
			return err
		}
		if len(account.Account) == 0 || string(account.Account) == "null" {
			return fmt.Errorf("Codex reports no account; sign in again: jara cp auth codex")
		}
		return nil
	})
}

// withKeeper runs use against a `codex app-server` on the keeper's home.
// The caller holds keeperMu: the keeper is the login's only refresher.
func withKeeper(ctx context.Context, home string, use func(context.Context, *wire.Conn) error) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, codexBinary(), "app-server", "--listen", "stdio://")
	cmd.Env = append(os.Environ(), "CODEX_HOME="+keeperHome(home))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() {
		stdin.Close()
		cancel()
		_ = cmd.Wait()
	}()
	conn := wire.NewPlainConn(wire.Pipe(stdout, stdin), nil)
	if err = conn.Call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "jara-cp", "title": "Jara control plane", "version": buildinfo.Version()},
		"capabilities": map[string]bool{"experimentalApi": true},
	}, nil); err != nil {
		return fmt.Errorf("initialize: %w %s", err, strings.TrimSpace(stderr.String()))
	}
	if err = conn.Notify("initialized", nil); err != nil {
		return err
	}
	return use(ctx, conn)
}

func codexBinary() string {
	if p := os.Getenv("JARA_CODEX_BIN"); p != "" {
		return p
	}
	return "codex"
}
