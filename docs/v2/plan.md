# v2 implementation plan

From peer-to-peer hosts and devices to one control plane (CP) and a swarm of
workers. Read the [agreed design](../design.md) first; the wire format is in
the [link protocol](link-protocol.md), persistence in the [store](store.md),
joining and updating in [registration and updates](registration-and-updates.md).

v2 is a big cut-over: no compatibility with v1 hosts or devices, and no
import of v1 data. Phases land on `main` in order. Until phase 9 the v1
commands kept working beside the v2 ones; phase 9 removed them.

## Code layout

New code goes into new packages, not into `internal/jara` (54k lines):

| Package | Responsibility |
|---|---|
| `internal/wire` | link framing, stream headers, JSON-RPC types, version negotiation |
| `internal/cpstore` | the store interface and its SQLite implementation, event segments, blobs, mirrors |
| `internal/controlplane` | `jara cp serve`: link handling, scheduler, session relay, credential broker, release server |
| `internal/machine` | the machine side for both roles (`jara worker run`, and the client's `jara daemon`): link, session supervision, checkpoints, journal, updates |
| `internal/checkpoint` | Git checkpoint commits, native-file deltas and path rewriting, set-aside; extracted from v1's `runner_*` and `sync_*` |

`internal/agentrouter`, `internal/protocol`, `internal/tui` and the chat
interface stay. Every file stays below 500 lines (AGENTS.md).

New dependencies: `modernc.org/sqlite` (pure-Go SQLite) and
`github.com/hashicorp/yamux` (stream multiplexing).

## What v1 code becomes

| v1 | v2 |
|---|---|
| `chat_*` interface, `internal/tui` | kept; connects to a local session or to the CP relay |
| `chat_daemon_*` session daemon | kept; started and fenced by the machine, publishes events |
| `internal/agentrouter` | kept unchanged |
| `runner_compress`, `sync_history*`, path rewriting | moved into `internal/checkpoint` |
| `runner_setaside`, `runner_branch` | moved into `internal/checkpoint` |
| `sync_git*`, bundles | used for checkpoints against the CP mirror |
| `runner_sleep`, `lifecycle_linux` (logind locks) | kept; they trigger a drain instead of a handoff |
| `network_key`, `network_join` | adapted into invite and join |
| `host_install*`, `deployment*`, `host_update*`, `host_upgrade*` | adapted for the CP image, the worker image and the host-side image updater |
| `update_direct`, `update_offer`, `daemon_reload` | adapted for client self-update and worker binary swaps |
| `mcp_config` renderers, `git_identity`, `git_auth` | fed from the CP store |
| `project_launcher*`, `menu*` | kept; data comes from the CP |
| `runner_lease`, `runner_claim`, `runner_reclaim`, `runner_link`, `runner_route`, `runner_tunnel`, `runner_hub`, `runner_watch*`, `peer_*`, `device_*`, `network_hub`, `network_hosts`, standby | removed in phase 9 |

## Phase 0: Specifications

Deliverables: this plan, the design, the link protocol, the store and the
registration and update documents.

Done when the owner has reviewed them. Changes later go through these
documents first.

## Phase 1: Control plane skeleton and registration

Status (2026-12-16): done except `jara cp install` (the image and
`jara cp sshd-config` cover installing by hand), invites from a client (needs
the `ui` stream, phase 3). Spikes
[S1](spike-s1-credentials.md) and [S2](spike-s2-resume.md) ran on
2026-12-16: the credential broker and native resume across machines work;
only resuming a Codex thread under another account remains unchecked.
`scripts/cp_e2e.py` passes.

- `internal/cpstore`: schema version 1, migrations, single-writer queue with
  group commit, `machines`, `invites`, `client_keys`, `audit`, `meta`.
- `jara cp serve` (daemon, Unix control socket), `jara cp install`
  (Docker and `--direct`), the CP image without agent CLIs.
- `jara _authorized-keys` for sshd, `jara _join`, `jara cp invite`,
  `jara cp invites`, `jara join`, `jara cp machines [revoke|label]`.
- `internal/wire`: yamux over SSH stdio, stream headers, `hello`/`welcome`,
  `heartbeat`, version negotiation.
- `jara worker run` and the client daemon link, heartbeat and reconnect, with
  no sessions yet.

Also in this phase, two **spikes** whose results can change later phases:
- **S1, credentials.** Does each CLI (Codex ChatGPT login, Claude Code OAuth,
  `claude setup-token`, API keys) run with credential material the CP
  refreshes, without refreshing it itself? Can token rotation be kept on the
  CP? Does a Codex conversation resume under another account of the pool, or
  does its encrypted reasoning fail (`organization_id mismatch`), and does
  dropping reasoning items recover it? Write the results into the design.
- **S2, native resume across machines.** Re-verify v1's path-rewriting resume
  for both CLIs at current versions, from a checkpoint taken on another
  machine, including a Claude conversation older than `cleanupPeriodDays`.

Done when a worker container and a client join with codes, show
online in `jara cp machines`, go offline 30 seconds after being killed,
reconnect by themselves, and stop working after `revoke`. The e2e test uses
Docker: one CP, two workers.

## Phase 2: Workers run sessions

Status (2026-12-16): done. `jara cp workspaces add NAME ORIGIN`,
`jara cp open WORKSPACE [--on WORKER] [--prompt TEXT]` and `jara cp stop`
work; `--prompt` runs one turn through a `session` stream, a minimal window
until phase 3. Tests in `internal/machine` run real `jara worker run`
processes with the fake agent: a turn runs, a stopped workspace reopens at
a new epoch, placement honors labels, and a worker that was away while its
workspace moved stops its stale session when it links again. Workspaces
are Git only; `file:///` origins are accepted for the owner's own use and
for tests. `lease.claim` is served, but no client calls it before phase 4.

- Leases and epochs in the store; `lease.claim`, `lease.release`,
  `session.start`, `session.stop`, `session.state`.
- The worker starts the v1 session daemon for an assigned workspace and
  refuses stale epochs.
- `workspaces` and `workspace_paths`; for now a workspace is created by
  cloning its origin on the worker.
- Simple placement: online, role rules, labels, least loaded.

Done when `jara cp open WORKSPACE` places a workspace on a worker,
a fake-agent (`internal/agentfake`) turn runs, and a claim with an old epoch
is refused.

## Phase 3: Event log and the session relay

Status (2026-12-16): done, with two parts moved to later phases. Done:
event segments and `conversations` in the store, the machine journal and
`events.append` with epoch fencing, `jara cp conversations` and
`jara cp conversation ID` with every machine stopped, `jara cp connect`
(phone keys) and `jara client open|workspaces` through a client's `ui`
stream. Tests run a turn seen live by a client's and a phone's window,
v1's chat interface over `jara cp connect`, and a turn journaled while
the link is down that arrives afterwards. Moved: serving `thread/list` and
`thread/read` from the CP to the launcher and `/resume` (phase 4, with
workspace state), and compressing closed segments (phase 7, with
retention). A client still runs its own workspaces with v1 until phase 4.

- Event segments, `conversations`, `events.append` with acknowledgement and
  idempotency, the machine journal.
- The session daemon publishes events (a hook in `chat_daemon_*` where items
  complete), and the agent router stays unchanged.
- The CP relay: a `session` stream to the machine, fanned out to windows; live
  deltas relayed and not stored.
- `thread/list` and `thread/read` served by the CP; the launcher and
  `/resume` read from it.
- Conversation windows: `jara connect` on the CP, and a client's interface through
  its `ui` stream, or locally for sessions it runs.

Done when a phone (`jara connect`) and a client watch the same turn live,
the conversation is readable with every machine stopped, and killing the link
mid-turn loses no acknowledged event.

## Phase 4: Workspace state on the control plane

Status (2026-12-16): the core is done and meets the criterion below,
tested with two workers: the fake agent resumes natively from the rollout
the control plane moved, and edits, an unpublished commit and stale work
set aside all survive. Done: `internal/checkpoint`, per-workspace mirrors
with the namespace hook, `git-upload`/`git-receive` over an `ext::`
transport, the `native` stream with path rewriting and repair,
`checkpoint.commit`, restore and set-aside in `workspace.prepare`, and the
turn, periodic, files and final triggers. A session starts in the
workspace's latest conversation. Native files go over one `native` stream
instead of `blob-put` and a list in `checkpoint.commit`.

Later the same day: `jara client add [PATH]` makes a Git checkout or a
plain folder a workspace, uploading its current state (unpublished
commits, staged and unstaged edits; a plain folder through a Jara-owned
Git directory) as the first checkpoint without changing it, and workers
start such a workspace from the mirror alone. The CP need not serve
`thread/list` and `thread/read`: `workspace.prepare` installs every
conversation's record, so `/resume` on the worker already lists them
(tested). Left for phase 5: the release trigger, with drains, and
conversations a client ran under v1 moving with `jara client add`.

- Bare mirrors, `git-upload`/`git-receive` streams restricted to a workspace,
  checkpoint commits from a temporary index (`internal/checkpoint`).
- Native-file deltas as blobs, `checkpoint.commit`, `repair`, path rewriting.
- `workspace.prepare`: fetch, apply, set aside stale work.
- Copied folders with a Jara-owned Git directory.
- Workspace creation from a client: clone or copy into the CP mirror
  (replaces v1's `--remote` attach).
- Checkpoint triggers: end of turn, 20 seconds during a turn, file changes
  between turns (v1's watcher), release.

Done when a workspace stopped on one machine and started on another continues
the same conversation natively (S2), with uncommitted edits and unpublished
commits intact, and nothing written to the user's branches or index.

## Phase 5: Scheduler, failover and offline work

Status (2026-12-16): failover and drains for workers are done. A machine
silent for `offline_after_seconds` whose lease was in a turn (busy or
waiting for an approval) has the workspace moved to a worker with the
continuation note, which the session daemon starts as the first prompt.
A turn-start checkpoint makes a session moved early in its first turn
resumable natively. A worker stopped with SIGTERM drains: it stops its
sessions, takes final checkpoints and releases its leases with `drain`
and `busy`, and the CP moves busy ones at once and places nothing more on
it. Tests: a worker killed mid-turn is replaced and the turn finishes
natively on the next one; a worker stopped mid-turn hands it over in
about two seconds.

Clients run sessions too (2026-12-16): a client runs a workspace in the
folder `jara client add` recorded, with v1's local runner daemon under the
CP's lease (`jara client open`, or `jara cp open --on CLIENT`), and the
client becomes its home. Folders are left as they are when they already
match the checkpoint; work in them that the checkpoint lacks is set aside
on a `jara/aside-…` branch. A client drains on SIGTERM (the Jara daemon
drains its link before v1's sessions stop) and before logind sleep or
shutdown, then relinks after waking. A workspace that leaves its home
client for a worker (failover, drain, or a window opened elsewhere) is
recorded as away and returns home once the client is linked and the
session is idle at a turn boundary, or stopped. A worker the user names
clears home. Tests: a laptop killed mid-turn has the turn finished on a
worker; when it is back, the workspace returns to its folder with the
worker's file, the laptop's own work on an aside branch, and the same
conversation continuing natively.

Offline clients (2026-12-16): a window opened while the client has no
link runs on a local session, started offline at the last epoch the
client held. On relinking, `lease.resume` continues it when nobody took
the workspace, and its events and a checkpoint of the folder upload;
otherwise the session stops and its refused events become a fork
conversation (`events.fork`). Tests: a laptop that works offline
continues its conversation and its file reaches a checkpoint; a laptop
whose workspace a worker continued meanwhile uploads its offline turn as
a fork while the CP's line keeps the worker's turn.

Waiting work (2026-12-16): the session daemon's queued and scheduled
prompts and `/crunch` task live in its own files, as in v1. The lease
holder sends them to the CP (`work.put`, table `work`) when they change and
at the final checkpoint, and `workspace.prepare` installs the CP's copy
before the next session starts, replacing anything an earlier lease left.
Sessions report what still waits (`pending`); a machine lost or drained
with waiting work fails over like one in a turn. Test: a prompt scheduled
on a worker that dies runs on the next one. Moving v1 conversations was
dropped with v1 itself. Later (2026-12-16): a folder added offline runs on
the client and is added on the CP with its ID at the next link. Later (2026-12-16): the
windows on the workspace and the user of the machine that worked offline
are told about a fork (`session.notice`).

- Offline detection, failover of busy leases to workers with the
  continuation note, drains from logind locks and SIGTERM.
- Home clients and return home at a turn boundary; explicit moves (`/remote`
  becomes "move to a machine") change home. Failover never targets a client.
- `work_items`: queue, schedules and `/crunch` tasks owned by the CP, so they
  survive any machine.
- The client's offline mode and journal upload; `journal.begin`,
  continuation or fork, fork branches and the fork notice.

Done when the e2e suite shows: a worker killed mid-turn is replaced within 40
seconds and the turn finishes; the home laptop coming back gets the workspace
after the turn; a laptop that worked offline while the CP moved the workspace
uploads a fork, and loses nothing.

## Phase 6: Releases and rolling updates

- `releases` and the `release` stream; artifacts embedded in the CP image.
- `jara cp upgrade` with backup, migration, candidate image and roll back.
- Rolling worker updates: drain, `worker.update`, verify, undrain or roll
  back; `machine_updates` state.
- `jara worker supervise` for containers; the host-side image updater unit.
- Client update offer and service restart; the N−1 link window and
  `upgrade_required`.

Done when publishing a release updates two workers one after the
other without interrupting a running turn, a failed verification rolls back
and stops the rollout, and an N−1 client still uploads its journal.

Progress (2026-12-16): releases (`jara cp release publish`, `jara cp
releases`, `retry`), the `release` stream, `worker.update` and the rolling
update are done; `jara worker run` is the supervisor (no separate
`supervise` command). Tested: an idle worker updates first while a turn runs
on the other, which updates once the turn ends without the turn moving; a
release whose binary dies at start is rolled back and stops the rollout; in
Docker, three workers update inside their running containers. Clients hear
of a release in the welcome and from `release.available`, `jara` offers it
at start, and `jara client update` installs it and reloads the daemon.
`jara cp upgrade VERSION BINARY` checks the release on a copy of the
store, and the CP's supervisor (`jara cp run`) backs the store up, switches,
and goes back on the backed-up store when the new version does not answer;
the new version publishes itself, so the workers follow (tested with a
version that wipes the store and dies, one whose check fails, and in Docker,
where the CP and three workers upgrade inside their running containers).
Later (2026-12-16): pinned agent CLI versions, the update self-check,
parallel and forced updates, the limited link for machines too old for the
control plane's link version, and image changes: the control plane shows a
worker whose image is older than its Jara, and `jara worker install HOST
--replace` replaces it after a drain. Not automatic: that needs a channel
from the control plane to the host that does not pass through the worker.

## Phase 7: Access

- The launcher on the CP lists projects, conversations, machines and running
  sessions; open, new, worktree, move, delete.
- `jara shell WORKER` and `jara forward WORKER PORT` over `shell` and
  `forward` streams, audited.
- Connect-only phone keys from the store; owner keys.
- Workers verified closed: no sshd in the worker image, nothing
  listening.

Done when a phone can do everything it does in v1 through the CP alone, and
a security e2e confirms a worker accepts no inbound connection.

Progress (2026-12-16): shells and forwards are done (`jara cp shell|forward`
for the owner, `jara client shell|forward` on clients; `jara shell` and
`jara forward` stay v1's until the launcher cut-over), audited and served by
workers only. The Docker test checks that workers listen on nothing beyond
loopback and have no sshd, and runs a shell on a worker through the CP.

The launcher (`jara cp connect` on a terminal, what phone keys run) shows
v1's launcher screen from the CP: workspaces with where they run, their
conversations (newest first, offline forks marked) and the machines. It
starts a new conversation or opens one, asking where when the workspace is
not running (placement, a linked worker, or its home client's folder),
moves a running workspace to another machine, stops it, and deletes one
that is stopped (a soft delete: the name is freed, the history kept;
`jara cp workspaces delete`). Shells stay out of the launcher (phone keys
stay chat-only). Later (2026-12-16): "New conversation in a new worktree"
branches a workspace (`jara cp workspaces branch NAME [NEW]`): a new
workspace, NAME-2 by default, from NAME's latest checkpoint (staged and
unstaged work included) on the branch `jara/NEW`, with its own lease and
conversations, started on a worker.

## Phase 8: Credential broker and central configuration

- Credentials and secrets encrypted at rest; `jara cp auth codex|claude`
  (device-code and token flows, run against the CP). Done early, for the
  spikes, with a hidden `jara cp auth lease` for testing.
- The broker, as spike S1 ran it: the CP refreshes, machines hold lent
  material in memory only (Codex on `chatgptAuthTokens`, Claude on a file
  descriptor) and renew on an authentication failure; the CP refreshes the
  Codex token when under a day of its 10 days is left.
- `jara cp machines revoke` warns that tokens lent to the machine stay valid
  until they expire.
- MCP servers (global and per workspace), Git identity and Git host
  credentials from the store, rendered per session.

Done when no machine holds a long-lived provider credential, a token rotation
on the CP reaches running sessions without errors, and an MCP server added on
the CP is available in the next session on every machine.

**Progress.** Done:
- The broker. Machines with a lease borrow logins over `credential.lease`
  (workers and clients alike; an offline client falls back to its own). The
  agent router signs Codex in on the keeper's access token and answers its
  refresh request through the CP; Claude Code reads the token from a pipe and
  restarts on the same session when the token on the CP changed. Tested with
  the fake agents through a real CP and worker, including a refresh that
  makes the keeper (a fake Codex) refresh, and that no lent token lands on
  the worker's disk.
- `revoke` names the logins the machine was lent, with what to do if it was
  lost.
- MCP servers (`jara cp mcp`, global or per workspace, encrypted) and the Git
  identity (`jara cp config set git-name|git-email`) ride on `session.start`;
  the session daemon renders them with v1's renderers next to the host's own
  servers, the CP's winning on a name. Tested: a server added on the CP is in
  the next session on another worker.

- Git host credentials (`jara cp auth git HOST`): a linked machine adds a
  Git credential helper for everything it starts, through `GIT_CONFIG_*`
  rather than any config file, and the helper borrows the host's token over
  the same socket. Tested with Git's own `git credential fill`.

Left:
- Live check against the real CLIs (the spikes ran each piece by hand; the
  router's wiring has only met the fake agents).

## Phase 9: Cut-over and removal

- `jara` in a folder on a client opens the folder's workspace through the
  control plane (in the folder unless it runs elsewhere now; `--on` moves
  it). A folder that is not a workspace yet is added once the owner agrees
  (`--yes`); never the home folder. A machine that never joined points at
  `jara join` and `jara cp install`.
- `jara cp install` and `jara worker install` set up the control plane and
  workers in Docker over SSH, from the source bundle the CLI embeds. The
  worker image holds the agent CLIs, newest by default, pinnable per install.
- Remove all v1 code and its tests: remote hosts, devices, the network,
  runner leases, standby, sync, v1's host deployment and updates, local
  sessions outside a control plane, delegation, and machine-local logins,
  MCP lists and Git identity (the CP defines those now).
- Linux only: no macOS or Windows variants.
- Rewrite README and `docs/` for v2.
- Replace the v1 Docker e2e scripts with `scripts/cp_e2e.py`.
- Bring back, the v2 way, what the removal dropped: `/usage` and
  `jara cp usage` read the control plane's logins' limits (the token
  keeper's for Codex, the latest a session reported for Claude Code); agent
  delegation runs through Jara's MCP server, which every session gives its
  agents, and drives each task through the agent router on lent logins
  ([agent-delegation.md](../agent-delegation.md)). A worker without Docker
  installs as a system service with `jara worker service install`.
- Updates: the control plane pins the agent CLI versions workers run; a
  new version checks itself before it links and the worker says why it
  went back; several workers may update at once; `jara cp release force`
  updates a busy worker now.

**Done.** The owner chose a clean start over the planned import of v1 data,
so there is none (an import was built, then reverted). Later (2026-12-16),
`scripts/worker_image_checks.py` brings back v1's opt-in image checks. The
worker image runs only as `agent`, so v1's startup path attacks (a root
entrypoint following symlinks an agent planted) have nothing to attack: the
check plants such symlinks in both volumes and confirms a start leaves
root-owned files as they were. The toolchain check runs two projects on
different Node and Go versions at once, in login shells and Codex's sandbox,
and offline after the container is recreated. Not yet:
- The installers are tested against stand-in `ssh` and `docker` only, and
  the router's lent-login wiring against the fake agents only.

## Testing

- Unit tests per package, with the store against a temporary directory.
- A fault-injection harness for the link: drop, stall, and reorder across
  reconnects.
- Docker e2e (`scripts/`): a CP and two workers with the fake agent,
  plus a client process on the test host. Real-provider tests stay
  opt-in, as in v1.

## Risks

| Risk | Mitigation |
|---|---|
| A lent token outlives a revoked or stolen machine: up to 10 days for Codex, a year for Claude (S1) | warn on revoke; sign out the login or revoke the token at the provider; API keys can be rotated |
| Codex's external-token mode (`chatgptAuthTokens`) is marked unstable upstream (S1) | exclusive lease of the login, one machine at a time per account; API keys |
| Native resume breaks with a CLI update (S2) | transcript-briefing fallback from v1, pinned agent versions on workers |
| CP is a single point of failure | backups, machines keep running and journal, fast restore |
| Up to one checkpoint interval of work is redone after failover | checkpoint every 20 seconds and on every completed item that changed files |
| Scope (phases 3 to 5 are the hard core) | each phase ships behind `jara cp …` and `jara worker …` without breaking v1 until phase 9 |

## Settled after review (2026-12-16)

- Linux only (amd64, arm64) for every role; macOS and Windows may come later.
- Failover never goes to a client (a serving client too runs only what is
  picked for it); workstations are "clients", servers are
  "workers".
- Retention defaults were checked against Claude Code's and Codex's own
  retention; see the [store](store.md#retention).
- The client's commands moved to the top level after the phases above
  (`jara client add` is now `jara add`, likewise `open`, `workspaces`,
  `serve`, `shell`, `forward`, `update`); `jara status` replaced the three
  status commands, `jara join` installs a client's link service, and
  `jara cp releases` and `jara cp conversation ID` became `jara cp release`
  and `jara cp conversations show ID`. Older names above are history.
