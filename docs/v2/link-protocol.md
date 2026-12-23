# Link protocol

How a machine (a worker or a client) and the control plane (CP) talk. Design context:
[agreed design](../design.md). Link protocol version described here: **1**.

## Transport

```text
machine ── ssh -T cp jara _link ──▶ sshd ──▶ jara _link ──unix──▶ jara cp serve
          (stdin/stdout carry a multiplexed byte stream)
```

- The machine starts `ssh -T` with the CP's host keys pinned in a Jara-owned
  `known_hosts`, its machine key and `Compression yes` (the stream is
  mostly JSON). The CP's sshd forces `jara _link` on that key
  with `restrict` (no forwarding, no pty, no agent, no X11).
- `jara _link` learns the machine from its forced command, which
  `AuthorizedKeysCommand` writes per key (`jara _link --home DIR --machine
  ID`), and relays the stream to `jara cp serve` over its Unix socket. It
  holds no state. `--home` is there because sshd runs the command with a
  bare environment.
- The byte stream is multiplexed with **yamux** (`github.com/hashicorp/yamux`):
  flow control per stream, either side can open streams, and keepalive. One
  stalled transfer cannot block the control channel or a session. A stream
  may have up to 16 MiB in flight (yamux's default, 256 KiB, would hold a
  transfer to about 5 MB/s at a 50 ms round trip).
- Dead links: each side relies on one check. The machine's yamux pings the
  CP every 15 s and ends the link when a ping goes unanswered for 30 s, so
  it notices a silently dead link, or a CP that stopped answering, within
  45 s. The CP does not ping: it ends a link after `offline_after_seconds`
  (30) without a heartbeat. No SSH keepalives run on the machine; sshd's
  `ClientAliveInterval 15` only acts on a client silent for 15 s, which a
  live link never is, and cleans up sshd's side of a dead one.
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
| `native` | machine | conversations' native session files: a JSON batch line, then the bodies | all |
| `release` | machine | a release artifact | all |
| `shell` | client → CP → worker | a login shell in a pty: frames in, terminal output back | workers serve, clients open |
| `forward` | client → CP → worker | TCP bytes to a port on the worker's loopback | workers serve, clients open |
| `ui` | client | a window's request or attachment, as from `jara connect` | clients only |

- `session` headers carry `{workspace, epoch, window}`. The machine refuses a
  stale epoch. The payload is the v1 chat daemon window protocol unchanged, so
  the interface needs no new wire format.
- `git-receive` accepts only `refs/jara/<workspace>/…` for a workspace whose
  current lease is the machine's, at the epoch in the header. The CP shows
  the push only the workspace's 20 newest checkpoint refs (and any other
  ref), not the thousands a mirror keeps: each ref costs about 120 bytes
  per push (3,000 refs: 363 KB). A machine pushes a checkpoint under a new
  name, building on a recent one, so it still sends only what the mirror
  lacks.
- `git-upload` runs `upload-pack` with protocol v2 (`GIT_PROTOCOL`), which
  lists only the refs the fetch names (262 bytes instead of 363 KB with
  3,000 refs). The machine's Git (2.18 or newer) follows the server's
  version.
- `shell` (`{type, worker, rows, cols, term}`) and `forward`
  (`{type, worker, port}`) serve `jara shell|forward` on a client and
  `jara-cp shell|forward` for the owner on the CP's host. The opener names
  the worker; the CP refuses any other target (a client, an unlinked or
  unknown machine), records `shell.open` or `forward.open` in its audit log,
  and opens the same stream without `worker` on the worker's link, then
  splices the two. A client refuses both. Shell frames from the opener are a
  kind byte (0 data, 1 resize), a 4-byte big-endian length and the payload; a
  resize carries rows and columns as two big-endian uint16. `forward`
  connects only to 127.0.0.1, and a closed port is refused before the stream
  is accepted.
- `ui` lets a client's interface use the CP: list, open, attach,
  move. A worker opening `ui` is refused with `not_permitted`. The header is
  `{type, action, workspace, open, on, prefer}`: `workspaces` answers one
  JSON line with the list and closes; `window` becomes a window on the
  workspace's session (started first when `open` is set), carried by the CP
  to a `session` stream. `on` says where to start it: a worker's name, which
  also clears the workspace's home, or `.` for the client asking, which runs
  it in its own folder and becomes its home. With `prefer`, `on` applies
  only when the workspace is not running; otherwise the window attaches
  where it runs. Without `prefer`, a workspace running elsewhere is refused
  with `busy` (stop it first). `jara open` sends `.` with `prefer`
  when the client has a folder for the workspace. The client's interface reaches the link through the Jara daemon's
  local socket (`machine.sock` in the machine directory). A failure reaches
  the window as a `jara/error` line, which the interface shows.
- `jara add [PATH]` uses three more actions. `add {add: {name, kind,
  origin, branch, labels}}` creates the workspace (its home client is the
  one adding it) and grants that client its lease, answering
  `{workspace, name, epoch}`. The client pushes the folder's state as the
  first checkpoint over `git-receive`, then `commit {checkpoint}` records it
  and releases the lease; `release` releases it after a failed upload.
  Adding the same name again from the same client continues an add that
  never got a checkpoint. With `auto_name` (the name is only the folder's) a
  name taken by a workspace of the same repository is not refused: the new
  one is called `NAME-MACHINE`, or `NAME-2` and on. The answer's `siblings`
  names the repository's other workspaces.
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
  "release":{"version":"2.0.1","min_link_version":1,
             "artifact":{"version":"2.0.1","name":"jara-linux-amd64","sha256":"…","size":31154030}},
  "leases":[{"workspace":"ws-12","epoch":41}],
  "features":["native-zstd","native-pieces"], "addresses":["cp.lan:2222","100.64.0.1:2222"]
}}
```

`features` names what the CP reads beyond link version 1; `native-zstd`:
native uploads with compressed bodies (see Checkpoints). An older CP sends
none, and the machine uploads uncompressed. `addresses` are the ones the
owner set: the machine saves them (and their host keys) as its own, keeping
the address this link runs through last until it links through one of them.

- The CP picks the highest version in both ranges. It supports its own version
  N and N−1 in full. An older machine links in **limited mode** at its own
  version (`"limited":true` in the welcome), so an offline laptop never loses
  work to a version change. A limited link carries only what lets the machine
  catch up, and every later CP keeps serving it as link version 1 defines
  it: `hello`, `heartbeat`, `session.state`, `lease.resume`, `events.append`
  and `events.fork`, the `git-receive`, `native` and `release` streams, and
  from the CP `release.available`, `session.stop` and `worker.update`.
  Anything else is answered `upgrade_required`. Nothing is placed on a limited
  machine and no window opens on its sessions; a limited worker is updated by
  the rollout, a limited client offered the release.
- `leases` lists what the CP believes the machine holds. The machine stops any
  session not listed, after setting its work aside.
- `workspace.prepare` carries `proof`, the CP's HMAC of the workspace, the
  machine and the epoch. The hello shows the last ones in `had`:
  `[{workspace, epoch, proof, running}]`. The welcome answers with `stored`,
  the last seq the CP has of each conversation of those workspaces, from
  which the machine sends its events again, and with `resend`, the leases
  the CP had lost (restored from a backup): the machine checkpoints those
  workspaces in full, and releases the leases of the ones it does not run.
- The machine keeps the highest epoch it saw for each workspace on disk
  (`leases.json` in its directory), so it refuses a stale epoch after a
  restart too: `workspace.prepare` below it, and `session.*` or a `session`
  stream at any epoch but the one it holds. The `stale_epoch` error carries
  in `data.expected` the lowest epoch it takes.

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
fields; `ended` releases the lease. With `"interrupted":true` the session was
cut off with work to do before the machine's process started (a reboot): the
machine sends it after its journal, and the CP continues the work on a worker. A session still being prepared (cloning)
reports nothing.

The CP considers the machine offline after `offline_after_seconds` without a
heartbeat or the link closing; see failover in the design.

### Leases and sessions

| Method | Direction | Purpose |
|---|---|---|
| `lease.claim {workspace, path?}` | client → CP | the user opened a workspace here; result `{epoch}` or `busy {machine, busy}` |
| `lease.release {workspace, epoch, checkpoint_seq, drain, busy}` | machine → CP | after a final checkpoint; `drain` when the machine shuts down (the CP places nothing more on it), `busy` when a turn was running, which the CP continues on a worker at once |
| `workspace.prepare {workspace, epoch, name, kind, origin, branch, checkpoint_seq, path, checkpoint}` | CP → machine | clone, fetch and restore `checkpoint` (the latest), install the native files; result `{path, applied_seq}` |
| `session.start {workspace, epoch, conversations, conversation?, note?, session}` | CP → machine | start the session daemon; `session` is the CP's settings for it: `{mcp_servers, git_name, git_email}`, the global MCP servers then the workspace's, which win on a name |
| `session.stop {workspace, epoch, mode}` | CP → machine | `mode`: `release` (idle), `drain` (finish turn, then release), `now` (checkpoint and stop) |
| `session.checkpoint {workspace, epoch}` | CP → machine | checkpoint now; result `{seq}` |
| `session.state` (notification) | machine → CP | busy, idle, waiting for approval, ended |

`note` is the text the agent is given when it continues an interrupted turn.

A client in its own folder answers `workspace.prepare` with `"folder":true`,
which makes it the workspace's home. A **serving** client (hello capability
`"serves":true`; `machine.serves {serves}` notifies a change) prepares any
other workspace as a worker does, without `folder`, and serves `shell` and
`forward` streams. It also answers `folders.list` (its Git checkouts under its
user's home, and the folders it added) and `folder.add {path}` (one of those
becomes a workspace; result `{workspace, name}`). A client that does not serve
refuses all of these itself. The CP never picks a client by itself: a serving
client runs only what is opened on it by name.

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
  When it does not have those events, it waits two minutes for another
  machine to send them, then renumbers its own to follow the CP's.
- **Journal.** The session daemon appends each event to
  `journal/<workspace>/<conversation>.jsonl` under the machine's data
  directory and syncs it; the link sends what is not acknowledged and keeps
  `<conversation>.acked`. `session.start` carries `conversations`, each
  conversation's last stored seq, so a conversation continued on another
  machine keeps counting. Only workspaces a v2 session runs are journaled.
  The link checks the journal every 250 ms, but reads a file only when it
  or its acknowledgement changed, and then only from the first event not
  yet acknowledged. A workspace without events for a minute is looked at
  when its directory changes, which each new event makes it do, and
  otherwise every 5 seconds. A journal of a workspace the machine no longer holds,
  all acknowledged and unchanged for 7 days, is emptied: the file stays,
  empty, with its time, and `<conversation>.base` keeps the count.
- Implemented kinds so far: `user.message` (from the prompt sent to the
  agent), `turn.started`, `item.completed` (not the agent's echo of the
  user message) and `turn.completed`.

### Checkpoints

1. The machine uploads its conversations' native session files on a
   `native` stream (`{type, workspace, epoch}`): a batch line listing
   router records and file pieces, then their bodies. A piece is the whole
   lines added since the last upload, with the workspace's path replaced by
   the placeholder `/jara-workspace`, at the offset of the CP's copy, plus
   that copy's last 64 bytes. The CP stores a piece only when the offset
   equals its copy's length and the bytes match; otherwise it answers
   `repair` for that file, and the machine sends the file whole. When the
   welcome named `native-zstd`, the batch line says `"zstd":true` and the
   bodies follow as one zstd stream. A piece carries at most 32 MiB (or one
   longer line), so a large file goes up in several rounds; all pieces but
   the last say `"more":true`, and until the last came a `get` sends the file
   only to the machine that uploads it, as another's agent would go on
   without the rest: that one is briefed on the transcript instead. When the welcome
   did not name `native-pieces`, files over 48 MiB are not sent. A `get`
   with `"pieces":true` is answered with large files as several pieces in a
   row; without it, a file whose body would pass 64 MiB is left out and the
   agent is briefed on the transcript instead.
2. It builds the checkpoint commit locally (an index of Jara's own in the
   Git directory, `jara/index`, never the checkout's; it is kept between
   checkpoints so only changed files are hashed again, and starts over from
   a copy of the checkout's index whenever that changes; the parent is
   HEAD, so unpublished commits come along,
   and when the index differs from HEAD a second parent records it),
   and pushes it to `refs/jara/<workspace>/checkpoints/<epoch>-<ms>` over a
   `git-receive` stream. Git runs `jara _git-stream` as an `ext::`
   transport, which reaches the link through the machine's local socket.
   A `pre-receive` hook on the mirror refuses refs outside the workspace's
   namespace.
3. It commits, unless the working tree and HEAD are unchanged since the last
   checkpoint:

```json
{"id":12,"method":"checkpoint.commit","params":{
  "workspace":"w12","epoch":41,"kind":"turn",
  "ref":"refs/jara/w12/checkpoints/41-1765880000000","commit":"9c1e…",
  "tree":"77aa…","branch":"main","head":"4b2d…"}}
```

The CP checks that the machine holds the lease at the epoch, and that the
ref names the commit in the mirror; the answer is `{seq}`. Kinds: `turn`
(the journal grew while idle), `periodic` (every 20 s during a turn),
`files` (edits between turns, checked every 20 s, and while a check finds
nothing changed twice as long each time, up to 5 minutes, until a turn or
a change), `final` (before the lease
ends), `aside` (stale work kept on the CP, never continued from), and
`offline` (phase 5).

`workspace.prepare` carries the latest checkpoint. The machine fetches it
over `git-upload`; if its own checkout holds work the checkpoint lacks
(edits, or commits it does not contain), it keeps that work under
`refs/jara/aside/<epoch>-<ms>` and pushes it as an `aside` checkpoint. It
then checks out the branch at the checkpoint's HEAD and writes the
checkpoint's tree into the working tree; when the checkpoint commit has a
second parent, that commit's tree becomes the index, so what was staged is
staged again and the rest stays unstaged. Last,
it fetches the native files (`native` stream with `get`) and installs them
at its own path; a conversation whose current agent session did not arrive
continues from a briefing on its transcript. The `get` header may carry
`have` (`{records: {conversation: sha256}, files: [{conversation, agent,
backend_id, length, sha256}]}`: the canonical records, and the starts of
files, the machine has from earlier) and `zstd`. A CP that knows them
sends a record the machine has as `"kept":true` without a body, of a file
whose start matches only the rest at `offset`, and the bodies compressed
(`"zstd":true` on the batch line); the machine joins them to what it has,
so it ends with the same files. An older CP sends everything whole.

### Waiting work

| Method | Direction | Purpose |
|---|---|---|
| `work.put {workspace, epoch, files: {schedules, crunch}}` | machine → CP | the session daemon's queued and scheduled prompts and `/crunch` task, as its files hold them, when they change and before the lease ends |

`workspace.prepare` carries `work: {schedules, crunch}`, which the machine
writes before starting the session (an empty part removes the file).
`session.state` and heartbeats report `pending`, the prompts and tasks
still waiting; the CP fails over a lost machine's lease with waiting work
like one in a turn.

### Offline work (clients)

| Method | Direction | Purpose |
|---|---|---|
| `lease.resume {workspace, epoch}` | client → CP | after relinking, for each session the client started offline (at the last epoch it held); result `{continue, epoch}` |
| `events.fork` (`events.append` params) | machine → CP | events `events.append` refused with `stale_epoch`; result `{conversation, acked_seq}` |

- `lease.resume` continues the session when the lease at that epoch is
  still the workspace's latest and was this client's (it may have been
  released): the lease runs again and the client becomes the workspace's
  home. Otherwise the answer carries the current epoch; the client stops
  the session, and `reconcile` drops the lease.
- A folder added while offline gets its workspace ID on the client
  (`w` and 12 hex digits) and runs at epoch 1. At the next link, before its
  events ship, the client adds it with that ID (the `add` ui action with
  `id`): the CP creates the workspace with it, or answers the lease it
  already granted when asked again, and takes the next free name if the
  folder's was taken meanwhile. The client then uploads the folder as the
  first checkpoint, as for any add, and `lease.resume`s a session that runs
  on it.
- The machine sends refused events to `events.fork`. The CP checks in the
  audit log that the machine was granted that epoch, and stores the events,
  with their seqs, in the conversation `<parent>.fork-<machine>-<epoch>`,
  whose `forked_from` and `fork_seq` say it continues the parent after
  event `first_seq - 1`. The ID is the same for every batch, so a fork sent
  again or in parts continues. Events of an older epoch in a conversation
  the new holder never wrote to are not refused; they join its line.
- The forked events stay in the machine's journal with their seqs. When the
  conversation later goes on there, the CP answers its first new event with
  `gap`; the machine then moves the forked events to the journal's `aside/`
  and numbers the new ones from the seq the CP expects.
- Both sides are told. The CP sends the workspace's current holder
  `session.notice` (`{workspace, message}`, a notification); its session
  daemon passes it to every window as `jara/notice` (`{message}`), and to
  windows attaching later too (its last five). The machine that forked keeps
  a notice for its user, shown when they next open a window there.

### Credentials and releases

A machine's sessions ask for logins over its local socket
(`JARA_CREDENTIAL_SOCKET`, kept out of the agents' own environment), and the
machine asks the CP over its link. Nothing lent is written to disk: the agent
router signs Codex in with `account/login/start {type: chatgptAuthTokens}` and
answers its `account/chatgptAuthTokens/refresh` with a `refresh` lease, and
hands Claude Code its token on a pipe (`CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR`;
an API key goes in the environment). Before each Claude turn the router asks
again, and a changed token restarts Claude Code on the same session. When the
CP cannot lend (an offline client), the agents use the machine's own logins.
Git asks through a credential helper the machine adds to everything it
starts (`GIT_CONFIG_*`: `credential.helper` = `jara _git-credential SOCKET`),
after any helper the machine's own Git configuration names.

| Method | Direction | Purpose |
|---|---|---|
| `credential.lease {provider, refresh?, host?}` | machine → CP | only from a machine holding a lease; result `{access_token, account_id, expires_at}` (Codex), `{token, expires_at}` (Claude Code) or `{username, token}` (provider `git`, for `host`; empty when the CP has none). `refresh` when Codex reported the token refused: the keeper refreshes, once a minute at most whoever asks. Recorded in the audit log |
| `siblings.list {workspace}` | machine → CP | only from the machine holding the workspace's lease; result: the other workspaces of its repository, each with the files changed since the commit both share |
| `siblings.changes {workspace, name}` | machine → CP | the same condition; result `{base, patch, at, working}`: what the sibling `name` (or the one on the machine `name`) changed since `base` |
| `release.available {version, name, sha256, size}` (notification) | CP → client | a newer release for the client's platform; the client offers it to its owner |
| `cp.addresses {addresses}` (notification) | CP → worker or client | the owner changed the addresses: the machine saves them as it does from a welcome |
| `agents.install {versions, artifacts}` | CP → worker or client | when the CP's agent versions change, or the machine links on others: fetch each package on an `agent` stream, install it beside the versions running sessions use, check that it runs, and select it for new sessions; no restart. Result `{agents}`, the versions new sessions now run; an error keeps the selection before |
| `worker.update {version, name, sha256, size}` | CP → worker | fetch the artifact on a `release` stream (header `{type, version, name}`), check its size and SHA-256 and that it reports `version`, answer, then exit for the supervisor to start it |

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
