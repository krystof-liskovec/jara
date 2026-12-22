# Control plane store

What the control plane (CP) keeps and how. Design context:
[agreed design](../design.md).

## Layout

```text
/var/lib/jara-cp/            (a Docker volume, or ~/.local/share/jara-cp directly installed)
  cp.db, cp.db-wal           SQLite: metadata, indexes, small records
  events/<conversation>/     append-only event segments
    000001.jsonl.zst           closed segment
    000002.jsonl               open segment
  native/<conversation>/     native session files (<agent>-<backend id>.jsonl) and
                             the router record (record.json), with paths canonical
  mirrors/<workspace>.git    bare mirror per workspace, with a pre-receive hook
  releases/<version>/        Jara binaries per platform (jara-linux-<arch>), and
                             their zstd-compressed copies (.zst) for machines
  agents/<agent>/<version>/  agent CLI packages the CP distributes
  versions/                  releases jara-cp upgrade installed, and the
                             supervisor's state (current, previous, pending)
  backups/<time>-<version>/  the database as it was before an upgrade or a
                             new binary (the supervisor's)
  checks/                    store copies jara-cp upgrade checks a version on
  secret.key                 32-byte key for credentials at rest (0600)
```

The store keeps large or append-heavy data in files and puts only metadata
and pointers in SQLite.

## Write path

- One process, `jara cp serve`, opens the database. Everything else asks it
  over its Unix socket.
- Pragmas: `journal_mode=WAL`, `synchronous=NORMAL`, `foreign_keys=ON`,
  `busy_timeout=5000`, `journal_size_limit=67108864` (a checkpoint truncates
  the WAL back to 64 MiB after a burst grew it). `PRAGMA optimize` runs
  daily.
- **Single writer.** All writes go through one goroutine's queue. It takes
  a write, then every write already waiting, and commits them in one
  transaction, each in its own savepoint, so one failing write rolls back
  only itself. Idle, a write commits at once; under load, many share a
  commit. A caller returns only after its commit. Reads use a separate
  connection pool and never wait for writes.
- **Events go to files first.** `events.append` writes the events to the
  conversation's open segment, calls `fsync` once per batch, then records the
  new `last_seq` in SQLite in the next group commit, and only then
  acknowledges. After a crash, the next append first cuts the segment after
  its last complete line (it checks the last byte, and reads back further
  only when that is not a newline). Events written but not committed stay
  invisible, as readers stop at `last_seq`; the machine sends them again,
  and readers skip a seq they already returned.
- Streaming deltas are never written.

Expected load, one user: tens of sessions, a few hundred event lines per
second at peak. That is about 20 SQLite transactions per second, far below
what WAL mode sustains. The store sits behind a Go interface
(`internal/cpstore`), so a Postgres backend remains possible for multi-user.

Driver: `modernc.org/sqlite` (pure Go), so the CP still cross-compiles without
cgo.

## Schema

Every table has the columns listed. `*` marks the primary key. Times are Unix
seconds. JSON columns hold documents the CP validates on write.

### Meta and audit

| Table | Columns |
|---|---|
| `meta` | `key*`, `value` (`schema_version`, `cp_id`, `created_at`) |
| `audit` | `id*`, `at` (indexed, migration 10), `actor` (machine id, `owner`, `cp`), `action`, `target`, `detail` JSON |

The audit log records joins, revocations, lease changes, failovers, shells,
forwards, credential leases, updates and forks.

### Machines and keys

| Table | Columns |
|---|---|
| `machines` | `id*`, `name` unique, `role` (`worker`/`client`), `labels` JSON, `key_fingerprint` unique, `public_key`, `joined_at`, `revoked_at`, `state` (`online`/`offline`/`draining`/`updating`), `last_seen`, `link_version`, `jara_version`, `agents` JSON, `capabilities` JSON, `os`, `arch` |
| `invites` | `id*` (first 8 bytes of the SHA-256 of the derived public key, hex), `public_key`, `role`, `name`, `labels` JSON, `created_at`, `expires_at` |
| `client_keys` | `fingerprint*`, `public_key`, `name`, `kind` (`owner`/`connect-only`), `added_at` |

`last_seen` is the machine's last heartbeat: a link writes it when the
stored value is a minute old, and when it goes down; `jara-cp machines`
shows a linked machine's from memory.

An invite row is deleted before the join it authorizes is processed, so a
code works once (in the same transaction, so a failed join leaves the code
usable). `AuthorizedKeysCommand` (`jara _authorized-keys`) reads `machines`
(not revoked), `client_keys` and live `invites`. sshd's host keys live
outside the store, in their own volume (`/var/lib/jara-ssh` in the image).

### Workspaces, leases and checkpoints

| Table | Columns |
|---|---|
| `workspaces` | `id*`, `name`, `kind` (`git`/`copy`), `origin` URL, `branch`, `home_client`, `away_from` (the home client it left, by failover or a window opened elsewhere; it returns there), `labels` JSON (placement requirements), `created_at`, `deleted_at` |
| `workspace_paths` | `workspace*`, `machine*`, `path`, `cached_seq` |
| `leases` | `workspace*`, `machine`, `epoch`, `state` (`preparing`/`running`/`draining`/`released`/`lost`), `granted_at`, `renewed_at`, `checkpoint_seq`, `reason`, `busy` (the session last had work to do; migration 12) |
| `checkpoints` | `workspace*`, `seq*`, `epoch`, `machine`, `kind`, `ref`, `commit_id`, `tree`, `branch`, `head`, `created_at` |
| `native_files` | `workspace`, `conversation*`, `agent*`, `backend_id*`, `rel_path` (a Codex rollout's path under `CODEX_HOME`), `length`, `epoch`, `updated_at`, `uploading` (the machine that has more of it to send, empty once it is whole; migration 12) |

- `leases.epoch` only increases. A `released` lease keeps its epoch, so the
  next claim continues the count, above every epoch the workspace's events
  and checkpoints have.
- `workspace_paths` maps each machine's checkout path; the CP rewrites paths in
  native files with it, as v1 does, and `cached_seq` tells placement which
  machines already have the repository.
- A native file is one file per agent session,
  `native/<conversation>/<agent>-<backend id>.jsonl`, appended in place at
  the offset the machine sends; `native_files.length` is its length.

### Conversations and events

| Table | Columns |
|---|---|
| `conversations` | `id*` (thread id), `workspace`, `title`, `provider`, `model`, `created_at`, `updated_at`, `last_seq`, `forked_from`, `fork_seq`, `archived` |
| `event_segments` | `conversation*`, `number*`, `first_seq`, `last_seq`, `path`, `closed`, `sha256` |
| `work` | `workspace*`, `schedules` (the session daemon's queued and scheduled prompts, JSON), `crunch` (its `/crunch` task, JSON), `epoch`, `updated_at` |
| `continuations` | `workspace*`, `note` (the prompt that continues it), `epoch` (the lease after the latest attempt), `since`: interrupted work waiting for a worker (migration 11) |

Event line format (one per line in a segment):

```json
{"seq":1830,"at":1797400012,"epoch":41,"machine":"m-7f3a","kind":"item.completed","data":{…}}
```

A segment closes once it reaches 8 MiB (appends move on to the next one) or
after an hour without events. The CP's store loop looks every 10 minutes: it
compresses a closing segment with zstd into `NNNNNN.jsonl.zst`, syncs it,
removes the `.jsonl` and records `closed`, the new `path` and the SHA-256 of
the compressed file in `event_segments`, in that order. Readers take either
form (the `.jsonl` when both exist), an append after a closed segment starts
a new one, and a closing a crash interrupted is finished on the next look.
`thread/list` and `thread/read` for windows are served from `conversations`
and the segments, without any machine.

### Configuration and credentials

| Table | Columns |
|---|---|
| `mcp_servers` | `scope*` (`''` for every session, or a workspace id), `name*`, `ciphertext`, `nonce` (the server's JSON: command, args, env, url, headers), `updated_at` |
| `credentials` | `provider*` (`codex`/`claude`), `kind`, `account`, `ciphertext`, `nonce`, `expires_at`, `updated_at` |
| `meta` keys `git-name`, `git-email` | the Git identity every session's commits carry |

Lent logins are recorded in the audit log (`credential.lease`, actor the
machine), not in a table of their own: a lent token cannot be recalled, so
there is nothing to revoke, only the record `jara-cp machines revoke` warns
from. A Git host's HTTPS token is a credential named `git:HOST`, its
`account` the username.


Secrets are AES-256-GCM with `secret.key`, with a fresh nonce on every write.
Only `jara cp serve` reads the key.

### Releases and updates

| Table | Columns |
|---|---|
| `releases` | `version*`, `published_at`, `manifest` JSON (artifacts: name, os, arch, sha256, size) |
| `machine_updates` | `machine*`, `version`, `state` (`draining`/`installing`/`done`/`failed`), `reason`, `updated_at` |

Migration 8. The newest release is the one published last. Pinned agent CLI
versions are not part of a release yet (see the plan, phase 6).

## Retention

Checked against the agent CLIs and providers on 2026-12-16. The CP keeps its
own copy of everything it needs, because neither CLI promises to keep its
files (details in the design's provider retention section):

| Source | What it keeps | Consequence for the CP |
|---|---|---|
| Claude Code | deletes session transcripts, tool results and file history older than `cleanupPeriodDays` at startup (default 30 days, minimum 1) | native Claude files are never thinned on the CP; machines install them with the current time |
| Codex | rollouts under `~/.codex/sessions/`, no documented automatic cleanup; requests use `store: false` | the rollout is the conversation; it is never thinned on the CP |
| OpenAI and Anthropic servers | stored responses and API data for their own periods | irrelevant to resuming: both CLIs send the full context every turn |

Defaults:

- **Conversations, event segments and native session files** are kept as long
  as their workspace exists, without thinning. `jara-cp workspaces delete`
  removes them with the workspace (below). A conversation can be archived
  (hidden), not partly deleted.
- **Native files are kept whole**, one file per agent session, appended in
  place; compressing them is left for phase 7.
- **Checkpoint refs** older than 30 days are thinned to the newest of each
  day (UTC), keeping the latest 50, every `final` and `aside` checkpoint and
  the one the workspace continues from. Then Git packs the mirror (deltas
  across checkpoints) and drops what no ref reaches: at most weekly per
  mirror, only when its checkpoints changed, with pushes to it waiting.
  `jara-cp gc [WORKSPACE]` does it now and shows the size before and after.
  Between collections each push stays one pack (`receive.unpackLimit 1`),
  and a push that leaves more than 50 packs rolls the small ones together
  (`git repack -d --geometric=2`, pruning nothing).
- **A deleted workspace** loses its mirror, conversations (events and native
  session files), checkpoints, waiting work and MCP servers when it is
  deleted: nothing restores one, and a branch of it keeps its own copy of
  the checkpoint it started from. Its hidden row stays for the audit log.
  The maintenance (and `jara-cp gc`) removes what workspaces deleted before
  kept. A client that worked on one offline can neither resume its lease
  nor upload its events as a fork; they stay on the client.
- **Releases**: publishing one removes those older than the two newest
  (except the one the CP runs), with their files.
- **The supervisor's files**: installed versions that `current`, `previous`
  and `pending` do not name, and all but the five newest store backups
  (and the one a rollback would use), go when the supervisor starts the
  server outside an upgrade's trial.
- **Audit rows** older than a year, and invitations expired for a day, are
  removed daily.
- **Leftovers of interrupted writes**: `.tmp` files (artifacts, versions,
  agent packages, event segments, native files, backups) and store copies
  under `checks/` older than an hour go at start and daily.
- On workers, copies are caches: a worker deletes a workspace's checkout,
  native files, journal and records once its lease is gone for 7 days and
  the CP acknowledged its journal (events set aside for a repair stay); the
  CP restores them on the next placement. A client's own files are the
  user's and are never deleted by Jara.
- **Machine journals**: on every machine, a journal of a workspace it no
  longer holds is emptied once the CP acknowledged it all and it did not
  change for 7 days.
- **A worker's installed versions**: those `versions/current`, `previous`
  and `confirmed` do not name go whenever the supervisor starts the
  worker.

Sources:
[Claude Code `.claude` directory and cleanup](https://code.claude.com/docs/en/claude-directory),
[`cleanupPeriodDays` 0 validation change](https://claudeissues.com/issue/41800-docs-settings-reference-says-cleanupperioddays-0-disables-persistence-instead-of),
[Codex rollout lifecycle (community)](https://codex.danielvaughan.com/2026/06/08/codex-cli-session-lifecycle-archive-resume-fork-rollout-persistence-management/),
[Codex session log growth](https://upd.dev/openai/codex/issues/24948),
[Codex requires `store: false`](https://community.openai.com/t/store-true-doesnt-work-with-codex-it-return-400-bad-request-store-must-be-false/1382556),
[resume fails after an account switch](https://community.openai.com/t/codex-app-cannot-resume-session-after-api-key-switch-encrypted-content-organization-id-mismatch/1374803),
[OpenAI data controls](https://developers.openai.com/api/docs/guides/your-data).

## Migrations and backups

- `meta.schema_version` is checked at start. Migrations are SQL statements,
  forward-only, run in one transaction when the store opens. A CP refuses a
  database newer than itself.
- `jara-cp upgrade VERSION BINARY` first has the new version migrate a copy
  of the database (`VACUUM INTO` under `checks/`) and check its integrity.
- The supervisor (`jara-cp run`) backs up the database while no server
  runs: before it starts a version `jara-cp upgrade` asked for, and before
  it runs a changed binary. It first folds the WAL into the database, so a
  backup is one compact file (`backups/<time>-<version>/cp.db`); if that
  fails, it copies the WAL with it. A version that does not come up is
  replaced by the previous one on that backup, which also takes the place of
  the WAL. A backup holds the database only: event segments, native files
  and mirrors only grow or are rewritten atomically, and stay in place. At
  start the CP takes up the events the database lacks; the machines send the
  rest (see "A restored control plane" in `docs/design.md`).
- There is no backup or restore command; copying the directory of a stopped
  CP copies all of it.
