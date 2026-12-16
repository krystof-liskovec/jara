# Link protocol

How a machine (a worker or a client) and the control plane (CP) talk. Design context:
[agreed design](../design.md). Link protocol version described here: **1**.

## Transport

```text
machine ── ssh -T cp jara _link ──▶ sshd ──▶ jara _link ──unix──▶ jara cp serve
          (stdin/stdout carry a multiplexed byte stream)
```

- The machine starts `ssh -T` with the CP's host keys pinned in a Jara-owned
  `known_hosts`, its machine key, `ServerAliveInterval 10` and
  `ServerAliveCountMax 3`. The CP's sshd forces `jara _link` on that key
  with `restrict` (no forwarding, no pty, no agent, no X11).
- `jara _link` learns the machine from its forced command, which
  `AuthorizedKeysCommand` writes per key (`jara _link --home DIR --machine
  ID`), and relays the stream to `jara cp serve` over its Unix socket. It
  holds no state. `--home` is there because sshd runs the command with a
  bare environment.
- The byte stream is multiplexed with **yamux** (`github.com/hashicorp/yamux`):
  flow control per stream, either side can open streams, and keepalive. One
  stalled transfer cannot block the control channel or a session.
- Reconnect: on any error the machine reconnects with exponential backoff
  (1 s doubling to 30 s, with jitter). A new link from the same machine
  replaces the old one; the CP closes the older link.

## Streams

Every stream begins with one JSON line, its **header**, from the side that
opened it. The receiver answers with one JSON line, `{"ok":true}` or
`{"ok":false,"error":{…}}`, and then the stream carries the payload described
below.

| Header `type` | Opened by | Payload | Roles |
|---|---|---|---|
| `control` | machine, first stream | JSON-RPC 2.0, newline-delimited | all |
| `session` | CP | the session daemon's window protocol, byte for byte | all |
| `git-upload` | machine | `git upload-pack` on the workspace mirror (fetch) | all |
| `git-receive` | machine | `git receive-pack`, limited to the workspace's ref namespace | all |
| `blob-put` / `blob-get` | machine | length-prefixed blob bytes plus SHA-256 | all |
| `release` | machine | a release artifact | all |
| `shell` | CP | a pty: resize frames plus bytes | all |
| `forward` | CP | TCP bytes to `host:port` on the machine | all |
| `ui` | client | a window's request or attachment, as from `jara connect` | clients only |

- `session` headers carry `{workspace, epoch, window}`. The machine refuses a
  stale epoch. The payload is the v1 chat daemon window protocol unchanged, so
  the interface needs no new wire format.
- `git-receive` accepts only `refs/jara/<workspace>/…` for a workspace whose
  current lease is the machine's, at the epoch in the header.
- `shell` and `forward` exist so the CP can serve `jara shell WORKER` and
  `jara forward WORKER PORT` for a window. Each one is recorded in the CP's
  audit log. `forward` connects only to loopback unless the machine's
  configuration allows more.
- `ui` lets a client's interface use the CP: list, open, attach,
  move. A worker opening `ui` is refused with `not_permitted`. The header is
  `{type, action, workspace, open}`: `workspaces` answers one JSON line with
  the list and closes; `window` becomes a window on the workspace's session
  (started first when `open` is set), carried by the CP to a `session`
  stream. The client's interface reaches the link through the Jara daemon's
  local socket (`machine.sock` in the machine directory). A failure reaches
  the window as a `jara/error` line, which the interface shows.
- Each window is its own `session` stream; the session daemon already sends
  every window the same notifications, so the CP does not fan out itself.

## Control channel

JSON-RPC 2.0 on the `control` stream, one message per line, zstd-compressed
per message above 4 KiB (`{"z":"<base64>"}`), as v1 does. Requests from either
side carry an `id`; notifications carry none. Unknown notifications are
ignored; unknown requests get error `-32601`.

### Handshake

The machine's first request is `hello`; until it is answered, nothing else is
accepted.

```json
{"id":1,"method":"hello","params":{
  "link_versions":[1,1],
  "machine":{"name":"desk","role":"client","os":"linux","arch":"amd64"},
  "jara_version":"2.0.0",
  "agents":{"codex":"0.170.0","claude":"2.3.1"},
  "capabilities":{"labels":["gpu"],"toolchains":["node@24","go@1.27"],
                  "repos":["https://git.example/app.git"],"max_sessions":4},
  "journal":{"pending":true}
}}
```

The CP answers `welcome`, or an error:

```json
{"id":1,"result":{
  "link_version":1, "cp_version":"2.0.0", "machine_id":"w-7f3a",
  "server_time":1797400000, "heartbeat_seconds":5, "offline_after_seconds":30,
  "release":{"version":"2.0.1","min_link_version":1},
  "leases":[{"workspace":"ws-12","epoch":41}]
}}
```

- The CP picks the highest version in both ranges. It supports its own version
  N and N−1. Below that, it answers `upgrade_required`, and that link may only
  open `release` and, for a client, upload its journal (`journal.*`), so
  an offline laptop never loses work to a version change.
- `leases` lists what the CP believes the machine holds. The machine stops any
  session not listed, after setting its work aside.
- The machine keeps the highest epoch it saw for each workspace on disk
  (`leases.json` in its directory), so it refuses a stale epoch after a
  restart too: `workspace.prepare` below it, and `session.*` or a `session`
  stream at any epoch but the one it holds.

### Liveness

| Message | Direction | When |
|---|---|---|
| `heartbeat` (notification) | machine → CP | every `heartbeat_seconds` |
| `drain` (request) | CP → machine | before update or on user request |
| `undrain` (request) | CP → machine | after update |
| `revoked` (notification) | CP → machine | key revoked: the machine stops everything and forgets the CP |

```json
{"method":"heartbeat","params":{"load":0.4,"sessions":[
  {"workspace":"ws-12","epoch":41,"state":"busy","busy":true,"pending":2,"journal_seq":1834}]}}
```

`state` is `idle`, `busy`, `waiting` (for an approval) or `ended`. A machine
also sends a change at once as a `session.state` notification with the same
fields; `ended` releases the lease. A session still being prepared (cloning)
reports nothing.

The CP considers the machine offline after `offline_after_seconds` without a
heartbeat or the link closing; see failover in the design.

### Leases and sessions

| Method | Direction | Purpose |
|---|---|---|
| `lease.claim {workspace, path?}` | client → CP | the user opened a workspace here; result `{epoch}` or `busy {machine, busy}` |
| `lease.release {workspace, epoch, checkpoint_seq}` | machine → CP | after a final checkpoint |
| `workspace.prepare {workspace, epoch, name, kind, origin, branch, checkpoint_seq, path}` | CP → machine | fetch and apply; result `{path, applied_seq}` |
| `session.start {workspace, epoch, conversations, mcp, credentials, env, note?}` | CP → machine | start the session daemon |
| `session.stop {workspace, epoch, mode}` | CP → machine | `mode`: `release` (idle), `drain` (finish turn, then release), `now` (checkpoint and stop) |
| `session.checkpoint {workspace, epoch}` | CP → machine | checkpoint now; result `{seq}` |
| `session.state` (notification) | machine → CP | busy, idle, waiting for approval, ended |

`note` is the text the agent is given when it continues an interrupted turn.

### Events

```json
{"id":9,"method":"events.append","params":{
  "workspace":"ws-12","epoch":41,"conversation":"th-…",
  "first_seq":1830,"events":[{"seq":1830,"at":1797400012,"kind":"item.completed","data":{…}}]}}
```

- `seq` is per conversation, assigned by the machine, contiguous. The result is
  `{"acked_seq":1834}`. Repeated events (same `seq`, same content hash) are
  acknowledged again, not stored twice. A gap answers `gap {expected}`.
- The machine sends a batch when an item completes, or at the latest every
  250 ms during streaming, and keeps unacknowledged events in its journal.
- Event kinds: `user.message`, `turn.started`, `item.completed`,
  `turn.completed`, `turn.interrupted`, `approval.requested`,
  `approval.resolved`, `question.asked`, `question.answered`,
  `settings.changed` (model, provider, reasoning), `thread.forked`, `note`.
  `data` is the app-server item or params as the agent router emits them.
- The CP's session relay forwards live deltas to attached windows without
  storing them.
- **Fencing.** The CP accepts a batch at the lease's current epoch only from
  the holder, and a batch at an older epoch (sent late, after a move) only
  while no later epoch has written to that conversation. Otherwise it answers
  `stale_epoch`, and the machine moves the conversation's journal aside.
  A gap answers `gap` with `data.expected`; the machine resends from there.
- **Journal.** The session daemon appends each event to
  `journal/<workspace>/<conversation>.jsonl` under the machine's data
  directory and syncs it; the link sends what is not acknowledged and keeps
  `<conversation>.acked`. `session.start` carries `conversations`, each
  conversation's last stored seq, so a conversation continued on another
  machine keeps counting. Only workspaces a v2 session runs are journaled.
- Implemented kinds so far: `user.message` (from the prompt sent to the
  agent), `turn.started`, `item.completed` (not the agent's echo of the
  user message) and `turn.completed`.

### Checkpoints

1. The machine builds the checkpoint commit locally (temporary index, never the
   user's), then opens `git-receive` and pushes
   `refs/jara/<workspace>/checkpoints/<epoch>-<seq>`.
2. It uploads native session file deltas with `blob-put`: only the bytes added
   since the CP's copy, zstd-compressed.
3. It commits:

```json
{"id":12,"method":"checkpoint.commit","params":{
  "workspace":"ws-12","epoch":41,"seq":77,"kind":"turn",
  "git":{"ref":"refs/jara/ws-12/checkpoints/41-77","commit":"9c1e…","branch":"main","head":"4b2d…"},
  "native":[{"conversation":"th-…","provider":"claude","offset":182733,
             "blob":"sha256:…","sha256_after":"…"}]}}
```

The CP checks the epoch, that the ref exists, and that each delta continues
its copy (`offset` equals its length, and the hash after appending matches).
A mismatch answers `repair {conversation, from_offset}`, and the machine sends
from there, as v1 does. Kinds: `turn`, `periodic`, `files` (edits between
turns), `final`, `offline`.

### Offline journal (clients)

| Method | Purpose |
|---|---|
| `journal.begin {workspaces:[{workspace, epoch_seen, new}]}` | the CP answers per workspace: `continue {epoch}` or `fork {base_seq, branch}` |
| `journal.events`, `journal.checkpoint` | like `events.append` and `checkpoint.commit`, with the epoch the CP gave in `journal.begin` |
| `journal.end` | the CP reports forks to the user's windows |

### Credentials and releases

| Method | Direction | Purpose |
|---|---|---|
| `credential.lease {provider, workspace, epoch}` | machine → CP | result `{material, expires_at, version}` |
| `credential.renew {lease}` | machine → CP | before `expires_at`; also when the CLI reports an auth failure |
| `release.available` (notification) | CP → machine | a new version exists |
| `worker.update {version, artifacts:[{name, sha256, size}]}` | CP → worker | fetch with `release`, verify, install, restart, reconnect |

## Errors

JSON-RPC errors carry `{"code":…, "message":…, "data":{"reason":…}}`.

| Reason | Meaning | Machine reaction |
|---|---|---|
| `stale_epoch` | the lease moved | stop that session, set work aside, catch up later |
| `upgrade_required` | link version too old | fetch the release; a client offers the update |
| `revoked` | key revoked | stop, forget the CP |
| `not_permitted` | role or lease forbids it | report, do not retry |
| `busy` | the workspace runs elsewhere | offer to attach there instead |
| `gap`, `repair` | data out of sequence | resend from the given point |
| `unavailable` | CP shutting down or store failing | reconnect with backoff |

## Compatibility rules

- A new optional field or a new notification is not a version change.
- A new request, a changed meaning or a removed field is: bump the link
  version, and keep N−1 working in the CP for at least one release.
- `hello`, `welcome`, `release` and `journal.*` never change incompatibly.
