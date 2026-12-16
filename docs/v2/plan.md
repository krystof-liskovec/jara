# v2 implementation plan

From peer-to-peer hosts and devices to one control plane (CP) and a swarm of
workers. Read the [agreed design](../design.md) first; the wire format is in
the [link protocol](link-protocol.md), persistence in the [store](store.md),
joining and updating in [registration and updates](registration-and-updates.md).

v2 is a big cut-over: no compatibility with v1 hosts or devices, and an
import command for v1 data. Phases land on `main` in order. Until phase 9
the v1 commands keep working, and the v2 commands are added beside them.

## Code layout

New code goes into new packages, not into `internal/jara` (54k lines):

| Package | Responsibility |
|---|---|
| `internal/wire` | link framing, stream headers, JSON-RPC types, version negotiation |
| `internal/cpstore` | the store interface and its SQLite implementation, event segments, blobs, mirrors |
| `internal/controlplane` | `jara cp serve`: link handling, scheduler, session relay, credential broker, release server |
| `internal/worker` | `jara worker run`: link client, session supervision, checkpoints, journal, updates |
| `internal/checkpoint` | Git checkpoint commits, native-file deltas and path rewriting, set-aside; extracted from v1's `runner_*` and `sync_*` |

`internal/agentrouter`, `internal/protocol`, `internal/tui` and the chat
interface stay. Every file stays below 500 lines (AGENTS.md).

New dependencies: `modernc.org/sqlite` (pure-Go SQLite) and
`github.com/hashicorp/yamux` (stream multiplexing).

## What v1 code becomes

| v1 | v2 |
|---|---|
| `chat_*` interface, `internal/tui` | kept; connects to a local session or to the CP relay |
| `chat_daemon_*` session daemon | kept; started and fenced by the worker, publishes events |
| `internal/agentrouter` | kept unchanged |
| `runner_compress`, `sync_history*`, path rewriting | moved into `internal/checkpoint` |
| `runner_setaside`, `runner_branch` | moved into `internal/checkpoint` |
| `sync_git*`, bundles | used for checkpoints against the CP mirror |
| `runner_sleep`, `lifecycle_linux` (logind locks) | kept; they trigger a drain instead of a handoff |
| `network_key`, `network_join` | adapted into invite and join |
| `host_install*`, `deployment*`, `host_update*`, `host_upgrade*` | adapted for the CP image, the worker image and the host-side image updater |
| `update_direct`, `update_offer`, `daemon_reload` | adapted for worker self-update |
| `mcp_config` renderers, `git_identity`, `git_auth` | fed from the CP store |
| `project_launcher*`, `menu*` | kept; data comes from the CP |
| `runner_lease`, `runner_claim`, `runner_reclaim`, `runner_link`, `runner_route`, `runner_tunnel`, `runner_hub`, `runner_watch*`, `peer_*`, `device_*`, `network_hub`, `network_hosts`, standby | removed in phase 9 |

## Phase 0: Specifications

Deliverables: this plan, the design, the link protocol, the store and the
registration and update documents.

Done when the owner has reviewed them. Changes later go through these
documents first.

## Phase 1: Control plane skeleton and registration

- `internal/cpstore`: schema version 1, migrations, single-writer queue with
  group commit, `workers`, `invites`, `client_keys`, `audit`, `meta`.
- `jara cp serve` (daemon, Unix control socket), `jara cp install`
  (Docker and `--direct`), the CP image without agent CLIs.
- `jara _authorized-keys` for sshd, `jara _join`, `jara cp invite`,
  `jara cp invites`, `jara worker join`, `jara cp workers [revoke|label]`.
- `internal/wire`: yamux over SSH stdio, stream headers, `hello`/`welcome`,
  `heartbeat`, version negotiation.
- `jara worker run` that links, heartbeats and reconnects, with no sessions yet.

Also in this phase, two **spikes** whose results can change later phases:
- **S1, credentials.** Does each CLI (Codex ChatGPT login, Claude Code OAuth,
  `claude setup-token`, API keys) run with credential material the CP
  refreshes, without refreshing it itself? Can token rotation be kept on the
  CP? Write the results into the design.
- **S2, native resume across workers.** Re-verify v1's path-rewriting resume
  for both CLIs at current versions, from a checkpoint taken on another
  machine.

Done when a headless container and a full worker join with codes, show
online in `jara cp workers`, go offline 30 seconds after being killed,
reconnect by themselves, and stop working after `revoke`. The e2e test uses
Docker: one CP, two headless workers.

## Phase 2: Workers run sessions

- Leases and epochs in the store; `lease.claim`, `lease.release`,
  `session.start`, `session.stop`, `session.state`.
- The worker starts the v1 session daemon for an assigned workspace and
  refuses stale epochs.
- `workspaces` and `workspace_paths`; for now a workspace is created by
  cloning its origin on the worker.
- Simple placement: online, role rules, labels, least loaded.

Done when `jara cp open WORKSPACE` places a workspace on a headless worker,
a fake-agent (`internal/agentfake`) turn runs, and a claim with an old epoch
is refused.

## Phase 3: Event log and the session relay

- Event segments, `conversations`, `events.append` with acknowledgement and
  idempotency, the worker journal.
- The session daemon publishes events (a hook in `chat_daemon_*` where items
  complete), and the agent router stays unchanged.
- The CP relay: a `session` stream to the worker, fanned out to clients; live
  deltas relayed and not stored.
- `thread/list` and `thread/read` served by the CP; the launcher and
  `/resume` read from it.
- Clients: `jara connect` on the CP, and a full worker's interface through
  its `client` stream, or locally for sessions it runs.

Done when a phone (`jara connect`) and a full worker watch the same turn live,
the conversation is readable with every worker stopped, and killing the link
mid-turn loses no acknowledged event.

## Phase 4: Workspace state on the control plane

- Bare mirrors, `git-upload`/`git-receive` streams restricted to a workspace,
  checkpoint commits from a temporary index (`internal/checkpoint`).
- Native-file deltas as blobs, `checkpoint.commit`, `repair`, path rewriting.
- `workspace.prepare`: fetch, apply, set aside stale work.
- Copied folders with a Jara-owned Git directory.
- Workspace creation from a full worker: clone or copy into the CP mirror
  (replaces v1's `--remote` attach).
- Checkpoint triggers: end of turn, 20 seconds during a turn, file changes
  between turns (v1's watcher), release.

Done when a workspace stopped on one worker and started on another continues
the same conversation natively (S2), with uncommitted edits and unpublished
commits intact, and nothing written to the user's branches or index.

## Phase 5: Scheduler, failover and offline work

- Offline detection, failover of busy leases to headless workers with the
  continuation note, drains from logind locks and SIGTERM.
- Home workers and return home at a turn boundary; explicit moves (`/remote`
  becomes "move to worker") change home.
- `work_items`: queue, schedules and `/crunch` tasks owned by the CP, so they
  survive any worker.
- The full worker's offline mode and journal upload; `journal.begin`,
  continuation or fork, fork branches and the fork notice.

Done when the e2e suite shows: a worker killed mid-turn is replaced within 40
seconds and the turn finishes; the home laptop coming back gets the workspace
after the turn; a laptop that worked offline while the CP moved the workspace
uploads a fork, and loses nothing.

## Phase 6: Releases and rolling updates

- `releases` and the `release` stream; artifacts embedded in the CP image.
- `jara cp upgrade` with backup, migration, candidate image and roll back.
- Rolling headless updates: drain, `worker.update`, verify, undrain or roll
  back; `worker_updates` state.
- `jara worker supervise` for containers; the host-side image updater unit.
- Full worker update offer and service restart; the N−1 link window and
  `upgrade_required`.

Done when publishing a release updates two headless workers one after the
other without interrupting a running turn, a failed verification rolls back
and stops the rollout, and an N−1 full worker still uploads its journal.

## Phase 7: Access

- The launcher on the CP lists projects, conversations, workers and running
  sessions; open, new, worktree, move, delete.
- `jara shell WORKER` and `jara forward WORKER PORT` over `shell` and
  `forward` streams, audited.
- Connect-only phone keys from the store; owner keys.
- Headless workers verified closed: no sshd in the worker image, nothing
  listening.

Done when a phone can do everything it does in v1 through the CP alone, and
a security e2e confirms a headless worker accepts no inbound connection.

## Phase 8: Credential broker and central configuration

- Credentials and secrets encrypted at rest; `jara cp auth codex|claude`
  (device-code and token flows, run against the CP).
- The broker, designed from spike S1: the CP refreshes, workers lease
  short-lived material into session-private provider homes, renew before
  expiry or on an authentication failure.
- MCP servers (global and per workspace), Git identity and Git host
  credentials from the store, rendered per session.

Done when no worker holds a long-lived provider credential, a token rotation
on the CP reaches running sessions without errors, and an MCP server added on
the CP is available in the next session on every worker.

## Phase 9: Import, cut-over and removal

- `jara cp import --from-remote NAME` and `--from-device`: workspaces
  (mirrors from their checkouts), conversations (from v1 transcripts and
  native files), MCP servers, Git identity.
- Remove the v1 code listed above, the v1 commands (`remote`, `runner`,
  `device`, `network`, `join`, standby) and their tests.
- Rewrite README and the `docs/` pages for v2; mark the v1 design as
  historical.
- Replace `scripts/runner_e2e*` with CP and worker e2e scripts.

Done when a v1 user can import everything into a CP with one command per
remote and device, and the repository has no v1 coordination code left.

## Testing

- Unit tests per package, with the store against a temporary directory.
- A fault-injection harness for the link: drop, stall, and reorder across
  reconnects.
- Docker e2e (`scripts/`): a CP and two headless workers with the fake agent,
  plus a full worker process on the test host. Real-provider tests stay
  opt-in, as in v1.

## Risks

| Risk | Mitigation |
|---|---|
| CLIs refresh credentials themselves (S1) | spike in phase 1; fallback: lease the credential exclusively to one worker at a time |
| Native resume breaks with a CLI update (S2) | transcript-briefing fallback from v1, pinned agent versions on headless workers |
| CP is a single point of failure | backups, workers keep running and journal, fast restore |
| Up to one checkpoint interval of work is redone after failover | checkpoint every 20 seconds and on every completed item that changed files |
| Scope (phases 3 to 5 are the hard core) | each phase ships behind `jara cp …` and `jara worker …` without breaking v1 until phase 9 |

## Open questions

- Windows: v1's client builds for Windows. Does v2 support Windows full
  workers, or Windows as a client only?
- Retention defaults for checkpoints and events (see the store) need the
  owner's confirmation.
- Should failover ever go to another full worker that is online and idle, or
  only to headless workers (the current rule)?
