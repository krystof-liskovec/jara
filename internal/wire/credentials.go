package wire

import "strings"

// MethodCredentialLease lends a worker the provider login a session needs
// (machine → CP). The CP is the only one that refreshes; the worker keeps
// what it gets in memory and asks again, with Refresh, when the provider
// refuses it.
const MethodCredentialLease = "credential.lease"

// CredentialSocketEnv names, in a worker's sessions, the socket that lends
// logins: one JSON line {"action":"credential.lease","credential":
// CredentialParams} answers {"credential":Credential} or {"error":…}.
const CredentialSocketEnv = "JARA_CREDENTIAL_SOCKET"

// Providers whose logins the CP lends.
const (
	ProviderCodex  = "codex"
	ProviderClaude = "claude"
	ProviderGit    = "git" // a Git host's HTTPS credential; names the host
)

// GitCredentialName is how the CP stores a Git host's credential.
func GitCredentialName(host string) string { return "git:" + strings.ToLower(host) }

// CredentialParams names the provider; Refresh asks the CP to refresh a
// Codex login the provider refused.
type CredentialParams struct {
	Provider string `json:"provider"`
	Refresh  bool   `json:"refresh,omitempty"`
	Host     string `json:"host,omitempty"` // for ProviderGit
}

// Credential is a lent login: a Codex access token and account, or a
// Claude Code token.
type Credential struct {
	AccessToken string `json:"access_token,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	Token       string `json:"token,omitempty"`
	Username    string `json:"username,omitempty"` // a Git host's
	ExpiresAt   int64  `json:"expires_at,omitempty"`
}
