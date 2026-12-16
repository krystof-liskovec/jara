# Agreed design (v2: control plane and workers)

Confirmed by the project owner on 2026-12-16. This replaces the peer-to-peer
design of 2026-10-30 (remote hosts, devices, runner leases and standby hosts),
which stays in Git history. Until the [cut-over](v2/plan.md) the other
documents in `docs/` describe the current (v1) implementation.

Specifications: [implementation plan](v2/plan.md),
[worker link protocol](v2/link-protocol.md), [control plane store](v2/store.md),
[registration and updates](v2/registration-and-updates.md).

## Why

In v1 every remote host and device holds part of the state, and leases,
epochs, standby forwarding, reclaims and following windows exist to make peers
agree. v2 has one authority. Everything that has to agree is decided in one
place, and the rest of the system executes.

## Decisions

1. One **control plane** (CP) holds the truth: workers, workspaces, sessions
   (running and finished), conversations, MCP servers, provider credentials.
   The CP never runs agents.
2. **Workers** run agents. A worker is a Docker container or a bare-metal
   install, in one of two roles:
   - **headless**: servers. Obeys the CP only. Nobody logs in to it, and it
     reaches nothing but the CP.
   - **full**: workstations. Runs Jara's interface locally, runs agents, and
     reaches the CP and, only through the CP, other workers.
3. Agent traffic means the **agent protocol stream** (Jara's app-server
   JSON-RPC: threads, turns, items, diffs, approvals, tool calls). The CP
   records it as the conversation's event log. Jara does not proxy or record
   the providers' HTTPS traffic.
4. Workers apply what the CP decides and publish what they produce. When they
   disagree, the CP wins.
5. A full worker may work **offline**, then upload. A divergent upload becomes
   a fork; nothing is silently overwritten.
6. The CP holds the **provider credentials** (Codex, Claude Code) and lends them
   to workers.
7. **Single user** per CP for now.
8. **Big cut-over**: v2 does not interoperate with v1. An import command brings
   v1 workspaces and conversations in.
9. Registration keeps v1's **one-time invite code**, issued by the CP.
10. A CP update **rolls out to its headless workers automatically**. Full
    workers update themselves, offered on start.

Kept from v1: standard OpenSSH and Go, with no custom SSH server. Jara's
conversation interface is the only interface: Codex and Claude Code are
providers behind it, never opened in their own terminal UIs. Bubble Tea menus,
project toolchains through mise, and editor handling stay as they are.

## Terms

| Term | Meaning |
|---|---|
| Workspace | A project: a Git checkout or a copied folder. The unit of placement. |
| Lease | The right to run a workspace's agent, held by one worker, with an **epoch** that increases on every change of holder. |
| Session | A workspace running on a worker under one lease epoch: the session daemon plus the agent router (`jara _agent-server`). |
| Conversation | A thread. Its event log on the CP is authoritative. |
| Checkpoint | A consistent capture of a workspace: Git state plus the agents' native session files. |
| Home | The worker a workspace returns to by itself. It is the full worker that started it, or none. |
| Client | A Jara interface attached to a session: a full worker's terminal, or `jara connect` on the CP (a phone). |

## Architecture

```text
                ┌──────────── control plane (never runs agents) ────────────┐
 phone ──ssh──▶ │ sshd ─▶ jara connect ─┐                                    │
                │                       ▼                                    │
                │   jara cp serve: store (SQLite + files), scheduler,        │
                │   session relay, credential broker, release server         │
                └────────▲─────────────────────────────────▲─────────────────┘
          ssh: jara _worker-link                ssh: jara _worker-link
          (one multiplexed connection)          (one multiplexed connection)
                ┌────────┴──────────┐               ┌──────┴────────────────┐
                │ headless worker   │               │ full worker           │
                │ session daemons   │               │ local interface       │
                │ agent routers     │               │ session daemons       │
                └───────────────────┘               └───────────────────────┘
```

- **The CP is one long-running daemon**, `jara cp serve`, the only writer of the
  store. Commands that sshd starts (`jara _worker-link`, `jara connect`) are
  thin processes that talk to it over a private Unix socket.
- **Workers dial out.** Each keeps one SSH connection to the CP, running
  `jara _worker-link`, with streams multiplexed over it: control RPC, session
  traffic, Git and blob transfer, shells, port forwards. A worker needs no
  sshd and no open port. Its key is `restrict`ed to that command.
- **The worker side reuses v1.** A session is the v1 session daemon plus the
  agent router, unchanged inside, now started and fenced by the CP.

## Where the truth lives

| Data | Authoritative copy | Worker copy |
|---|---|---|
| Conversation events | CP event log | journal of events the CP has not acknowledged yet |
| Workspace files | CP Git mirror (checkpoint refs) | the checkout the agent works in |
| Native agent session files | CP blobs (append-only deltas) | the files the CLIs read |
| Leases, placement, queue, schedules, `/crunch` tasks | CP store | cached for the running session |
| MCP servers, credentials, Git identity | CP store | rendered per session, private to it |

- **The session publishes its events.** The worker's session daemon appends
  every completed item, turn boundary, user message, approval and settings
  change to the CP (`events.append`, acknowledged by sequence number).
  Streaming deltas (message and reasoning text as it is generated) are relayed
  live but never stored.
- **Clients connect where the session runs, through the CP.** Clients on the
  CP, or on any worker other than the one running the session, attach through
  the CP's session relay. That endpoint stays the same when the session moves.
  A full worker's own interface attaches to a session running on that worker
  directly, which is the same code path as offline work: the journal just
  waits longer for its acknowledgement.
- **Event logs alone cannot rebuild a session**, because shell commands change
  files without producing diffs and resuming natively needs the agents' own
  files. Checkpoints carry both. They are taken after every turn, every 20
  seconds during a turn, on file changes between turns, and before every
  release.

## Session lifecycle

1. **Open.** A client asks the CP for a workspace's session. If one runs, the
   client attaches to it.
2. **Place.** Otherwise the CP picks a worker (see below), increments the
   epoch and assigns the lease.
3. **Prepare.** The worker fetches the latest checkpoint from the CP mirror,
   installs native session files (rewriting the checkout path) and receives
   credentials and MCP configuration.
4. **Run.** The session daemon starts. Every write the worker sends carries the
   workspace and epoch. The CP rejects a write with a stale epoch, and the
   worker stops that session at once.
5. **Release.** `/quit` while idle, a move, a drain or a stop takes a final
   checkpoint, then releases the lease.

**Placement.** Hard filters: online, not draining or updating, provider CLI
present, credential available, labels the workspace requires. Then prefer, in
order: the workspace's home, a worker with the repository cached, the least
loaded worker. The CP places a workspace on a full worker only when that
worker's user opened it there or it returns home: a workstation never gets
work it did not ask for.

## Failover and returning home

- Workers heartbeat every 5 seconds. One silent for 30 seconds is offline.
- When the offline worker held a lease with a running turn or waiting work
  (queued or scheduled prompts, a `/crunch` task), the CP places the workspace
  on a headless worker from the last checkpoint. The interrupted turn continues
  with a note that its worker went away. At most about one checkpoint interval
  of work is redone. An idle lease is not moved until someone opens it.
- A worker that stops cleanly (logind sleep and shutdown locks, SIGTERM, daemon
  stop) drains: it checkpoints within 3 to 15 seconds and the CP fails over at
  once, without waiting 30 seconds.
- A returning worker whose lease moved finds its epoch stale. Its leftover
  work is set aside (v1's stash, branch and folder rules) and it catches up.
- **Return home.** When a workspace's home worker is back online and the
  workspace is idle, the CP moves it back at the next turn boundary. An
  explicit move by the user changes or clears home.

## Offline full workers

- A full worker that cannot reach the CP keeps running its sessions and may
  start new ones. Events, checkpoints and native-file deltas accumulate in its
  local journal.
- On reconnect it uploads the journal. If its lease epoch is still current, or
  the workspace is new, the upload is a continuation and the CP records a new
  epoch.
- If the CP moved the workspace meanwhile, the upload becomes a **fork**: new
  conversations branched from the last event both sides share, and the files on
  a `jara/offline-<worker>-<time>` branch in the mirror. The CP's line stays
  authoritative, and the user is told about the fork.
- Credentials leased before going offline remain usable until they expire.

## Access

- `ssh cp`, then `jara connect`: the launcher with projects, conversations,
  workers and running sessions. A phone uses a connect-only key, as in v1.
- A full worker reaches everything through its link: attach, start, move,
  `jara shell WORKER`, `jara forward WORKER PORT`. There are no direct
  connections between workers.
- Headless workers accept nothing inbound. Shells and port forwards to them run
  as streams over their own link, opened by the CP on behalf of a client.
- The owner's admin key logs in to the CP normally. Worker and phone keys are
  forced to their commands, and sshd reads them from the store through
  `AuthorizedKeysCommand`, so no process can add a login key to a file.

## Credentials, MCP and Git identity

- The CP stores provider credentials encrypted at rest and is their **only
  refresher**. Workers lease a credential for a session and get short-lived
  material in a session-private provider home. Whether each CLI tolerates
  that (rotating refresh tokens) is verified before the broker is built; see
  the [plan](v2/plan.md#phase-8-credential-broker-and-central-configuration).
- MCP servers are defined on the CP, globally or per workspace, and rendered
  for each session with v1's Codex and Claude renderers. Secrets are sent only
  to the worker running the session.
- Git identity and Git host credentials work the same way.

## Registration and updates

Summary; details in [registration and updates](v2/registration-and-updates.md).

- `jara cp invite --headless|--full` prints a one-time code carrying a secret,
  the CP's address and host keys, and the role. `jara worker join CODE` (or
  `JARA_JOIN_CODE` in a container) redeems it once. The CP records the worker
  and authorizes its key for `jara _worker-link`.
- The CP serves Jara releases and pins agent CLI versions. Headless workers are
  updated one at a time: drain, update, health check, undrain. Full workers
  are offered the update when Jara starts. The link protocol accepts the
  current and the previous version.

## Repository and transfer behavior

Clone recreates origin, branch and exact local commit, including unpublished
history using a Git bundle. Copy transfers working files, edits and eligible
untracked files, independently of Git history. Exclusions use Git ignore rules
where available plus `.jaraignore`; ignored-file inclusion must be explicit.

In v2 every workspace has a bare Git mirror on the CP. A copied folder gets a
Jara-owned Git directory outside the folder, so it checkpoints the same way.
Checkpoints are commits under `refs/jara/<workspace>/`; uncommitted work is a
synthetic commit, built from a temporary index, that never touches the user's
index or branches. Moving a workspace between workers never merges, rebases or
switches the user's branch silently. Diverged history is set aside on a branch
and reported, as in v1. Sync compares content, symlink targets and executable
status, not ordinary permission bits.

## Security boundaries

- Compromising the CP compromises every worker: it decides what runs there and
  holds the credentials. Keep it on a private network (Tailscale or similar),
  and keep its SSH port off the internet.
- The CP never runs agent code, so an agent cannot alter the CP's keys, store
  or releases.
- On a worker, agents run as an unprivileged user without the Docker socket.
  A headless worker's link key is the CP's only way in.
- Credentials at rest on the CP are encrypted with a key file next to the
  store. That protects backups, not a compromised CP.
- v1's workspace transfer hardening (`os.Root`, symlink and `.git` checks)
  applies to every checkpoint a worker applies.

## Non-goals

- Proxying or recording providers' HTTPS traffic.
- Several users on one CP (the store keeps that possible later).
- Direct worker-to-worker connections.
- The CP acting as a worker.
- Running v1 and v2 side by side.
- High availability of the CP. It is backed up; while it is down, running
  turns finish and nothing new is placed.

## Primary references

- [OpenSSH AuthorizedKeysCommand and ForceCommand](https://man.openbsd.org/sshd_config)
- [SQLite write-ahead log](https://www.sqlite.org/wal.html)
- [Git transfer protocols](https://git-scm.com/docs/pack-protocol)
- [Git bundles](https://git-scm.com/docs/git-bundle)
- [Codex CLI reference](https://learn.chatgpt.com/docs/cli/reference)
