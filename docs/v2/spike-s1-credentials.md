# Spike S1: credentials the control plane holds

Question: can machines run the agent CLIs on credentials the control plane
(CP) holds, with the CP as the only party that refreshes them? See the
[design](../design.md#credentials-mcp-and-git-identity) and the
[plan](plan.md#phase-1-control-plane-skeleton-and-registration).

Checked on 2026-12-16 against Codex CLI 0.177.4 and Claude Code 2.1.348,
from their help, the Codex app-server JSON schema
(`codex app-server generate-json-schema`) and the Claude binary. Part 1 used
no credentials. Part 2 (live) is still to do.

## Why it matters

Both subscription logins use OAuth with **rotating refresh tokens**: using a
refresh token returns a new one and invalidates the old one. Two machines
holding copies of one login race: whichever refreshes second is signed out.
Copying `~/.codex/auth.json` or Claude's credentials to workers is therefore
not an option, whatever the broker looks like.

## Part 1: what the CLIs offer (no credentials used)

### Claude Code

| Mechanism | What it is | Fit |
|---|---|---|
| `claude setup-token` | a long-lived OAuth token for a subscription (about a year), meant for headless use | **good**: no refresh on machines |
| `CLAUDE_CODE_OAUTH_TOKEN` | passes that token in the environment | good, but visible in `/proc/<pid>/environ` to the same user |
| `CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR` | passes it on an inherited file descriptor | **best**: never in the environment or on disk |
| `ANTHROPIC_API_KEY`, `apiKeyHelper` | API billing instead of a subscription | stable fallback |

v1 already accepts a `setup-token` token (`jara auth claude`).

**Broker for Claude:** the CP stores the `setup-token` token (encrypted). A
session's credential lease delivers it, and the machine starts `claude` with
it on a file descriptor. Nothing refreshes it; the owner renews it
(`jara cp auth claude`) before it expires, and the CP warns ahead of that.

### Codex

| Mechanism | What it is | Fit |
|---|---|---|
| ChatGPT login (`auth.json`) | access token plus rotating refresh token; Codex refreshes it itself | not shareable |
| app-server `account/login/start` with `type: chatgptAuthTokens` | the client supplies an access token and account id; on a `401`, Codex asks the client with the server request `account/chatgptAuthTokens/refresh` (reason `unauthorized`, previous account id) and the client answers with a new access token | **fits the broker exactly**, but the schema marks it "[UNSTABLE] FOR OPENAI INTERNAL USE ONLY" |
| `codex login --with-access-token` | signs in with an access token only | possible, but nothing refreshes it in place |
| `account/read` with `refreshToken: true` | in managed mode, forces Codex's own refresh | lets one Codex keep a login fresh |
| API key (`codex login --with-api-key`, `account/login/start` `apiKey`) | API billing | stable fallback |

Jara's agent router already speaks the app-server protocol to `codex
app-server`, so the external-token mode needs no new process on machines:
the router logs in with `chatgptAuthTokens` and answers the refresh request
by asking the CP over the link (`credential.renew`).

**Broker for Codex (proposed):**

1. **Token keeper on the CP.** The CP holds the real ChatGPT login in a
   private `CODEX_HOME` and keeps one `codex app-server` for it, used only for
   account calls, never for turns (the CP still runs no agent). It is the only
   process that ever uses the refresh token.
2. **Lease.** A machine asks for a credential; the CP returns the current
   access token and account id (after `account/read {refreshToken: true}`
   when it is close to expiry).
3. **Use.** The machine's router logs Codex in with `chatgptAuthTokens`, and
   answers `account/chatgptAuthTokens/refresh` with `credential.renew`.
4. **Fallback** if external tokens stop working: an **exclusive lease** of
   the whole login: one machine at a time holds `auth.json`, refreshes it,
   and returns it on release. Correct, but Codex then runs on one machine at
   a time per account. API keys remain the stable alternative.

This changes one decision: the CP has the Codex CLI installed, as a token
keeper only.

### Account-bound reasoning

The token keeper serves each account under its own account id. A Codex
conversation stays on the account that started it; v1's usage-limit switch
to another account must expect a resume to fail with `organization_id
mismatch` (reported by users) and fall back to dropping the reasoning items
or briefing a fresh thread. Part 2 checks this.

## Part 2: live checks (to do, with the owner)

These need a real login and a few cheap model calls. To keep the owner's own
logins safe, they use **separate logins** made for the spike (a Codex device
code login into a scratch `CODEX_HOME`, a fresh `claude setup-token`), never
`~/.codex/auth.json` or `~/.claude`.

1. Codex external mode: log in with `chatgptAuthTokens` from the scratch
   login, run a turn, force a `401` (an expired or revoked access token) and
   check Codex asks for a refresh and continues with the new token.
2. Access token lifetime, to size lease renewal.
3. The token keeper: `account/read {refreshToken: true}` refreshes, and the
   scratch login keeps working afterwards.
4. Claude with `CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR` in stream-json mode,
   as the router runs it.
5. A Codex thread resumed under a second account: does it fail, and does
   dropping reasoning items recover it?

Results go into this document and the design before phase 8.
