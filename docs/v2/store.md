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
  blobs/sha256/ab/abcd…      content-addressed blobs (native session files, uploads)
  git/<workspace>.git        bare mirror per workspace
  releases/<version>/        Jara binaries per platform, plus manifest.json
  secret.key                 32-byte key for credentials at rest (0600)
  ssh/                       the CP's sshd host keys
  backups/                   output of jara cp backup
```

The store keeps large or append-heavy data in files and puts only metadata
and pointers in SQLite.

## Write path

- One process, `jara cp serve`, opens the database. Everything else asks it
  over its Unix socket.
- Pragmas: `journal_mode=WAL`, `synchronous=NORMAL`, `foreign_keys=ON`,
  `busy_timeout=5000`.
- **Single writer.** All writes go through one goroutine's queue and are
  committed together every 50 ms, or immediately when a caller needs
  durability before answering (lease changes, checkpoint commits). Reads use
  a separate connection pool and never wait for writes.
- **Events go to files first.** `events.append` writes the events to the
  conversation's open segment, calls `fsync` once per batch, then records the
  new `last_seq` in SQLite in the next group commit, and only then
  acknowledges. Recovery after a crash trusts the segment, truncated after its
  last complete line, and repairs `last_seq` from it.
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
| `audit` | `id*`, `at`, `actor` (worker id, `owner`, `cp`), `action`, `target`, `detail` JSON |

The audit log records joins, revocations, lease changes, failovers, shells,
forwards, credential leases, updates and forks.

### Workers and keys

| Table | Columns |
|---|---|
| `workers` | `id*`, `name` unique, `role` (`headless`/`full`), `labels` JSON, `key_fingerprint` unique, `public_key`, `joined_at`, `revoked_at`, `state` (`online`/`offline`/`draining`/`updating`), `last_seen`, `link_version`, `jara_version`, `agents` JSON, `capabilities` JSON, `os`, `arch` |
| `invites` | `id*` (fingerprint of the derived key), `role`, `name`, `labels` JSON, `created_at`, `expires_at` |
| `client_keys` | `fingerprint*`, `public_key`, `name`, `kind` (`owner`/`connect-only`), `added_at` |

An invite row is deleted before the join it authorizes is processed, so a
code works once. `AuthorizedKeysCommand` (`jara _authorized-keys`) reads
`workers` (not revoked), `client_keys` and live `invites`.

### Workspaces, leases and checkpoints

| Table | Columns |
|---|---|
| `workspaces` | `id*`, `name`, `kind` (`git`/`copy`), `origin` URL, `branch`, `home_worker`, `labels` JSON (placement requirements), `created_at`, `deleted_at` |
| `workspace_paths` | `workspace*`, `worker*`, `path`, `cached_seq` |
| `leases` | `workspace*`, `worker`, `epoch`, `state` (`preparing`/`running`/`draining`/`released`/`lost`), `granted_at`, `renewed_at`, `checkpoint_seq`, `reason` |
| `checkpoints` | `workspace*`, `seq*`, `epoch`, `worker`, `kind`, `ref`, `commit`, `branch`, `head`, `created_at` |
| `native_files` | `conversation*`, `provider*`, `length`, `sha256`, `chunks` JSON (ordered blob ids), `epoch`, `updated_at` |

- `leases.epoch` only increases. A `released` lease keeps its epoch, so the
  next claim continues the count.
- `workspace_paths` maps each worker's checkout path; the CP rewrites paths in
  native files with it, as v1 does, and `cached_seq` tells placement which
  workers already have the repository.
- A native file is a chain of blobs: delta upload appends one, and compaction
  occasionally merges the chain into one blob.

### Conversations and events

| Table | Columns |
|---|---|
| `conversations` | `id*` (thread id), `workspace`, `title`, `provider`, `model`, `created_at`, `updated_at`, `last_seq`, `forked_from`, `fork_seq`, `archived` |
| `event_segments` | `conversation*`, `number*`, `first_seq`, `last_seq`, `path`, `closed`, `sha256` |
| `work_items` | `id*`, `workspace`, `conversation`, `kind` (`queued`/`scheduled`/`crunch`), `payload` JSON, `due_at`, `position`, `created_at`, `done_at` |

Event line format (one per line in a segment):

```json
{"seq":1830,"at":1797400012,"epoch":41,"worker":"w-7f3a","kind":"item.completed","data":{…}}
```

A segment closes at 8 MiB or after an hour idle, is compressed with zstd, and
gets its hash recorded. `thread/list` and `thread/read` for clients are served
from `conversations` and the segments, without any worker.

### Configuration and credentials

| Table | Columns |
|---|---|
| `mcp_servers` | `name*`, `scope*` (`global` or a workspace id), `spec` JSON (command, args, env, url, headers), `secret_refs` JSON, `enabled` |
| `secrets` | `id*`, `name`, `ciphertext`, `nonce`, `created_at`, `updated_at` |
| `credentials` | `id*`, `provider` (`codex`/`claude`), `kind` (`oauth`/`token`/`api-key`), `secret`, `expires_at`, `refreshed_at`, `version` |
| `credential_leases` | `id*`, `credential`, `worker`, `workspace`, `epoch`, `issued_at`, `expires_at`, `revoked_at` |
| `git_identity` | `scope*` (`global` or a workspace id), `name`, `email` |
| `git_hosts` | `host*`, `secret`, `username` |

Secrets are AES-256-GCM with `secret.key`, with a fresh nonce on every write.
Only `jara cp serve` reads the key.

### Releases and updates

| Table | Columns |
|---|---|
| `releases` | `version*`, `published_at`, `link_version`, `manifest` JSON (artifacts with platform, sha256, size), `agents` JSON (pinned Codex and Claude Code versions) |
| `worker_updates` | `worker*`, `target*`, `state` (`waiting`/`draining`/`installing`/`verifying`/`done`/`failed`/`rolled_back`), `started_at`, `finished_at`, `attempts`, `error` |

## Retention

- Event segments, checkpoints and native files are kept while the workspace
  exists. `jara workspace delete` removes them after confirmation, as in v1.
- Checkpoint refs older than 30 days are thinned to one per day, keeping the
  latest 50 and every `final` checkpoint. Git garbage collection runs weekly.
- Audit rows older than a year are removed.
- Unreferenced blobs are swept after a day of grace.

## Migrations and backups

- `meta.schema_version` is checked at start. Migrations are forward-only Go
  functions, run in one transaction, after an automatic backup. A CP refuses
  a database newer than itself.
- `jara cp backup` writes `VACUUM INTO` for the database, then hard-links or
  copies the files it references, so the backup is consistent: segments and
  blobs are append-only or immutable once referenced, and a mirror is copied
  after the database snapshot. `jara cp restore DIR` does the reverse on a
  stopped CP.
