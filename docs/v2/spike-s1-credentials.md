# Spike S1: credentials the control plane holds

Question: can machines run the agent CLIs on credentials the control plane
(CP) holds, with the CP as the only party that refreshes them? See the
[design](../design.md#credentials-mcp-and-git-identity) and the
[plan](plan.md#phase-1-control-plane-skeleton-and-registration).

Checked on 2026-12-16 against Codex CLI 0.177.4 and Claude Code 2.1.348,
from their help, the Codex app-server JSON schema
(`codex app-server generate-json-schema`) and the Claude binary. Part 1 used
no credentials; part 2 ran live checks with spike-only logins.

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
Jara drives the sign-in itself: it runs `claude setup-token` in a hidden
terminal (on the CP, its PATH's Claude Code or the package it keeps for its
platform), shows the sign-in link, passes on the code the page gives and
stores the token it prints. On a client, `jara auth claude` does the same
with the client's Claude Code and browser and sends the token over the link;
that is the one credential a client may set.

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

## Part 2: live checks

Run on 2026-12-16 with logins made only for the spike: a control plane from
this repository (`jara cp serve` on a private home) signed in with
`jara cp auth codex` (device code) and `jara cp auth claude`
(`claude setup-token`). Each "machine" was a fresh, empty `CODEX_HOME` or
`CLAUDE_CONFIG_DIR` that never logged in; every token came from
`jara cp auth lease`, the way a machine will lease it over its link. The
owner's `~/.codex` and `~/.claude` were not used. The account was on the
ChatGPT free plan.

| Check | Result |
|---|---|
| Codex access token lifetime | **240 hours (10 days)**, from the JWT's `iat` and `exp` |
| Token keeper refresh (`account/read {refreshToken: true}`) | works, 1.6 s; a new access token with a new 10-day expiry |
| Codex on a lent token (`chatgptAuthTokens`) | logs in (`authMode: chatgptAuthTokens`) and runs turns; no `auth.json` and no token anywhere on the machine's disk |
| Codex given a token with a bad signature | sends `account/chatgptAuthTokens/refresh` (reason `unauthorized`, previous account id), takes the CP's answer and completes the turn |
| The access token from before a keeper refresh | **still accepted**: refreshing does not revoke earlier access tokens |
| Claude Code on `CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR`, stream-json as the router runs it | runs (`apiKeySource: none`, OAuth); the token is not written to the machine's config directory |
| Codex resumed under a second account | **not checked**: no second ChatGPT account available |

**Conclusions:**

- **The broker design holds for both CLIs.** Several machines ran Codex on
  one login at once without signing each other out, and only the keeper
  refreshed. The exclusive-lease fallback stays documented, for the day
  upstream changes the unstable mode.
- **Leases can be long.** With 10-day tokens, the CP lends the current token
  as is and refreshes it when under a day is left. Renewal on a `401` stays
  the main path; machines need no timer.
- **A lent Codex token cannot be taken back** before it expires, since a
  refresh does not revoke it. A revoked or stolen machine may keep using a
  token for up to 10 days. Revoking a machine must therefore warn the owner,
  and a stolen machine needs the ChatGPT login signed out from the account's
  security settings (the keeper then signs in again). Claude's
  `setup-token` token has the same property for a year, so the same advice
  applies; an API key can be rotated instead.
- **Account-bound reasoning stays unverified.** The design keeps a Codex
  conversation on the account that started it and keeps the fallback (drop
  reasoning items, or brief a fresh thread) for switching accounts. Check it
  when a second account is added.

The spike's scripts drove `codex app-server` and `claude` directly; they were
throwaway and are not in the repository.
