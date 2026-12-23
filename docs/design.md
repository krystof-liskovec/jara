# Agreed design (v2: control plane and workers)

Confirmed by the project owner on 2026-12-16. This replaces the peer-to-peer
design of 2026-10-30 (remote hosts, devices, runner leases and standby hosts),
which stays in Git history with its implementation. v1 was removed at the
[cut-over](v2/plan.md#phase-9-cut-over-and-removal).

Specifications: [implementation plan](v2/plan.md),
[link protocol](v2/link-protocol.md), [control plane store](v2/store.md),
[registration and updates](v2/registration-and-updates.md).

## Why

In v1 every remote host and device holds part of the state, and leases,
epochs, standby forwarding, reclaims and following windows exist to make peers
agree. v2 has one authority. Everything that has to agree is decided in one
place, and the rest of the system executes.

## Decisions

1. One **control plane** (CP) holds the truth: machines, workspaces, sessions
   (running and finished), conversations, MCP servers, provider credentials.
   The CP never runs agents.
2. Two kinds of **machine** link to the CP and run agents:
   - **Workers** are servers, as a Docker container or a bare-metal install.
     A worker obeys the CP only: nobody logs in to it, and it reaches nothing
     but the CP. Workers are where the CP places and fails over work.
   - **Clients** are workstations. A client runs Jara's interface and runs
     agents for the workspaces its user opens there. It reaches the CP and,
     only through the CP, the workers. The CP never gives a client work it
     did not ask for, failover included. A client its owner lets **serve**
     (`jara serve on`, set on the client only) also takes a worker's
     work, but only when someone picks it: any workspace, new workspaces in
     its Git checkouts, and the owner's shells and forwards. Automatic
     placement and failover still skip it.
3. Agent traffic means the **agent protocol stream** (Jara's app-server
   JSON-RPC: threads, turns, items, diffs, approvals, tool calls). The CP
   records it as the conversation's event log. Jara does not proxy or record
   the providers' HTTPS traffic.
4. Workers apply what the CP decides and publish what they produce. When they
   disagree, the CP wins.
5. A client may work **offline**, then upload. A divergent upload becomes
   a fork; nothing is silently overwritten.
6. The CP holds the **provider credentials** (Codex, Claude Code) and lends them
   to machines.
7. **Single user** per CP for now.
8. **Big cut-over**: v2 does not interoperate with v1 and imports nothing from
   it; v1's code is removed (decided 2026-12-16).
9. Registration keeps v1's **one-time invite code**, issued by the CP.
10. A CP update **rolls out to its workers automatically**. Clients update
    themselves, offered on start.
11. **Linux only** (amd64 and arm64) for the CP, workers and clients. macOS and
    Windows may come later; nothing is designed against them.

Kept from v1: standard OpenSSH and Go, with no custom SSH server. Jara's
conversation interface is the only interface: Codex and Claude Code are
providers behind it, never opened in their own terminal UIs. Bubble Tea menus,
project toolchains through mise, and editor handling stay as they are.

## Terms

| Term | Meaning |
|---|---|
| Workspace | A project: a Git checkout or a copied folder. The unit of placement. |
| Machine | A worker or a client: anything with a link to the CP. |
| Lease | The right to run a workspace's agent, held by one machine, with an **epoch** that increases on every change of holder. |
| Session | A workspace running on a machine under one lease epoch: the session daemon plus the agent router (`jara _agent-server`). |
| Conversation | A thread. Its event log on the CP is authoritative. |
| Checkpoint | A consistent capture of a workspace: Git state plus the agents' native session files. |
| Home | The client a workspace returns to by itself: the one that started it, or none. |
| Window | A Jara interface attached to a session: a client's terminal, or `jara connect` on the CP (a phone). |
| Worktree | A workspace made from another's latest checkpoint on a branch of its own (`jara/NAME`), running beside it. `/compare` makes two, one per agent, and carries the chosen one's changes back as a patch. |
| Sibling | Another workspace of the same repository (its origin, whether SSH or HTTPS): a clone on another client, or a worktree. Each keeps its own files, checkpoints and conversations; `/bring` merges one's changes into another when the user asks, never by itself. |

## Architecture

```text
                ┌──────────── control plane (never runs agents) ────────────┐
 phone ──ssh──▶ │ sshd ─▶ jara connect ─┐                                    │
                │                       ▼                                    │
                │   jara cp serve: store (SQLite + files), scheduler,        │
                │   session relay, credential broker, release server         │
                └────────▲─────────────────────────────────▲─────────────────┘
             ssh: jara _link                    ssh: jara _link
          (one multiplexed connection)       (one multiplexed connection)
                ┌────────┴──────────┐               ┌──────┴────────────────┐
                │ worker (server)   │               │ client (workstation)  │
                │ session daemons   │               │ local interface       │
                │ agent routers     │               │ session daemons       │
                └───────────────────┘               └───────────────────────┘
```

- **The CP is one long-running daemon**, `jara cp serve`, the only writer of the
  store. Commands that sshd starts (`jara _link`, `jara connect`) are
  thin processes that talk to it over a private Unix socket.
- **Machines dial out.** Each keeps one SSH connection to the CP, running
  `jara _link`, with streams multiplexed over it: control RPC, session
  traffic, Git and native file transfer, shells, port forwards. A worker needs no
  sshd and no open port. Its key is `restrict`ed to that command.
- **The machine side reuses v1.** A session is the v1 session daemon plus the
  agent router, unchanged inside, now started and fenced by the CP.

## Where the truth lives

| Data | Authoritative copy | Machine copy |
|---|---|---|
| Conversation events | CP event log | journal of events the CP has not acknowledged yet |
| Workspace files | CP Git mirror (checkpoint refs) | the checkout the agent works in |
| Native agent session files | CP files, appended in place | the files the CLIs read |
| Leases, placement, queue, schedules, `/crunch` tasks | CP store | cached for the running session |
| MCP servers, credentials, Git identity | CP store | rendered per session, private to it |

- **The session publishes its events.** The session daemon appends
  every completed item, turn boundary, user message, approval and settings
  change to the CP (`events.append`, acknowledged by sequence number).
  Streaming deltas (message and reasoning text as it is generated) are relayed
  live but never stored.
- **Conversation windows reach the session through the CP.** A window on the
  CP, or on any machine other than the one running the session, attaches
  through the CP's session relay. That endpoint stays the same when the
  session moves. A client's own interface attaches to a session running on
  that client directly, which is the same code path as offline work: the journal just
  waits longer for its acknowledgement.
- **Native session files are kept by the CP**, never thinned (see below).
- **Event logs alone cannot rebuild a session**, because shell commands change
  files without producing diffs and resuming natively needs the agents' own
  files. Checkpoints carry both. They are taken after every turn, every 20
  seconds during a turn, on file changes between turns, and before every
  release.

## Provider retention

The CP must not depend on the agent CLIs or the providers keeping anything
(checked 2026-12-16; see the store's retention section for sources):

- **Claude Code deletes its own transcripts.** At startup it removes session
  files, tool results and file history older than `cleanupPeriodDays`
  (default 30, minimum 1; `0` no longer disables it). The CP's copy is the
  only durable one. A machine installs native files with the current time,
  so a resumed old conversation is not swept at the CLI's next start.
- **Codex keeps rollouts locally, without documented retention**, and sends
  requests with `store: false`: the conversation lives only in the rollout,
  including the model's encrypted reasoning. Nothing on OpenAI's side expires
  that the CP has to outrun. Rollouts can grow to hundreds of megabytes, which
  is why they move as deltas.
- **Codex's encrypted reasoning is bound to the account** that produced it:
  resuming under another account (organization) has been reported to fail
  with `organization_id mismatch`. The credential broker therefore keeps a
  Codex conversation on its account, and switching accounts (v1's usage-limit
  switch) needs a fallback that drops reasoning items or briefs a fresh
  thread. Spike S1 could not check this (no second account), so it stays
  an assumption.
- **Server-side retention** (OpenAI's 30 days for stored responses,
  Anthropic's retention of API data) matters to neither CLI's resume, because
  both send the full context each turn.

## Session lifecycle

1. **Open.** A window asks the CP for a workspace's session. If one runs, the
   window attaches to it.
2. **Place.** Otherwise the CP picks a machine (see below), increments the
   epoch and assigns the lease.
3. **Prepare.** The machine fetches the latest checkpoint from the CP mirror,
   installs native session files (rewriting the checkout path) and receives
   credentials and MCP configuration.
4. **Run.** The session daemon starts. Every write the machine sends carries
   the workspace and epoch. The CP rejects a write with a stale epoch, and the
   machine stops that session at once.
5. **Release.** `/quit` while idle, a move, a drain or a stop takes a final
   checkpoint, then releases the lease.

**Placement.** A workspace opened on a client runs on that client. Everything
else is placed on a worker. Hard filters: online, not draining or updating,
provider CLI present, credential available, labels the workspace requires.
Then prefer a worker with the repository cached, then the least loaded one.
The CP places a workspace on a client only when that client's user opens it
there, when it returns home, or when it is opened (from a phone, say) without
a machine named while its home client is linked: it then runs in the home
client's folder, where a return home would bring it anyway. A session
continued without its owner (a failover, an update) never goes to a client.

## Failover and returning home

- Machines heartbeat every 5 seconds. One silent for 30 seconds is offline.
- When the offline machine held a lease with a running turn or waiting work
  (queued or scheduled prompts, a `/crunch` task), the CP places the workspace
  on a worker (never a client) from the last checkpoint. The interrupted
  turn continues with a note that its machine went away. At most about one checkpoint interval
  of work is redone. An idle lease is not moved until someone opens it.
- When no worker can take the work just then, the CP tries again, after 5
  seconds at first and up to a minute later on, for a day. It stops when the
  workspace is opened, stopped or deleted, or when its machine is back with
  the session still running. What waits is stored (`continuations`), so a
  restarted CP goes on with it once the machines had 45 seconds to link. So
  is which sessions are busy: a restarted CP fails over those whose machine
  did not link again by then.
- A machine that is back sooner than 30 seconds, but without its sessions (a
  quick reboot), says which were cut off in a turn or with waiting work. The
  CP continues those like in a failover. A session that crashes while its
  machine runs is not continued.
- A machine that stops cleanly (logind sleep and shutdown locks, SIGTERM, daemon
  stop) drains: it checkpoints within 3 to 15 seconds and the CP fails over at
  once, without waiting 30 seconds.
- A returning machine whose lease moved finds its epoch stale. Its leftover
  work is set aside (v1's stash, branch and folder rules) and it catches up.
- **Return home.** When a workspace's home client is back online and the
  workspace is idle, the CP moves it back at the next turn boundary. An
  explicit move by the user changes or clears home. Windows still attached
  (a phone) are told to reconnect and follow it; notices the session's
  windows were given lately are given again where it starts. A home folder
  that is exactly the last checkpoint it handed over is not set aside.
- **Work outside Jara.** A folder the user committed, pulled or edited in while
  no session ran there stays as it is when no files changed elsewhere since
  its last checkpoint, or when its commits contain those changes. The next
  checkpoint records it. Otherwise the folder's own work is set aside, and
  the session's windows are told on which branch. A worker's copy is always
  put back to the checkpoint.

## A restored control plane

A control plane put back from a backup is behind its machines. What it lost
comes back from them, and from its own disk:

- Events on disk that the database lacks are taken up at start (a backup by
  the supervisor holds only the database).
- Every lease comes with a proof, an HMAC under the CP's own key. A machine
  shows its last lease of each workspace when it links. One the CP does not
  know becomes the workspace's lease again: a session that runs goes on, and
  for one that ended the machine sends its files, agent sessions and events
  anew and then releases the lease.
- A workspace opened on another machine after the restore stays there. What
  the first machine wrote becomes a fork.
- A machine that refuses a lease as older than its last says which epoch it
  takes, and the CP grants again above it. Its files are newer than the CP's
  checkpoint then, and are set aside.
- Events no machine has any more leave a gap. The later ones wait two
  minutes for them, then follow the CP's line without them.

A workspace added after the backup is not in the store and has to be added
again. The machines keep its files and journal.

## Offline clients

- A client that cannot reach the CP keeps running its sessions and may
  start new ones in the folders it added, at the last epoch it held. Events
  accumulate in its local journal; checkpoints wait for the link.
- On reconnect the client asks the CP about each session it started
  offline. If its lease epoch is still the workspace's latest, the session
  continues under it, its events upload, and its next checkpoint records the
  folder.
- If the CP moved the workspace meanwhile, the client stops the session,
  and its events that the CP's line has moved past become a **fork**: a
  conversation that continues the original after the last event both sides
  share. The windows on the workspace and the client's user are told. The
  folder's own work is set aside on a `jara/aside-<time>` branch,
  and in the mirror, when the workspace next runs there. The CP's line
  stays authoritative. A folder added offline runs on the client and is
  added on the CP, under the ID the client gave it, at the next link.
- Credentials leased before going offline remain usable until they expire.

## Access

- `ssh cp`, then `jara-cp connect`: the launcher with projects, conversations,
  workers and running sessions. A phone uses a connect-only key, forced to
  `jara-cp connect`.
- `jara` on a client: the same launcher through its link (it may run only the
  owner commands the launcher uses), with the client's own Git folders listed
  for new workspaces whether or not it serves as a worker.
- A client reaches everything through its link: attach, start, move,
  `jara shell MACHINE`, `jara forward MACHINE PORT` (the owner
  has `jara-cp shell|forward` on the CP's host). There are no direct
  connections between machines.
- Workers accept nothing inbound. Shells and port forwards to them run
  as streams over their own link, opened by the CP on behalf of a window.
  A serving client accepts them too; any other client refuses them itself,
  as it refuses workspaces it has no folder for, so a compromised CP cannot
  turn a workstation into a worker.
- A phone's launcher starts and opens workspaces on a serving client,
  including new ones from its Git checkouts (`jara-cp folders CLIENT`), but
  never opens a shell: phone keys stay chat-only.
- The owner's admin key logs in to the CP normally. Machine and phone keys are
  forced to their commands, and sshd reads them from the store through
  `AuthorizedKeysCommand`, so no process can add a login key to a file.

## Credentials, MCP and Git identity

- The CP stores provider credentials encrypted at rest and is their **only
  refresher**: logins use rotating refresh tokens, so a copy on two machines
  signs one of them out. Machines lease what a session needs
  ([spike S1](v2/spike-s1-credentials.md)):
  - **Claude Code:** a long-lived `claude setup-token` token, handed to
    `claude` on a file descriptor. Nothing refreshes it on machines.
  - **Codex:** the CP keeps the ChatGPT login in a token keeper (a `codex
    app-server` used only for account calls, never for turns). Machines get
    the access token, and the agent router signs Codex in with it
    (`chatgptAuthTokens`) and answers Codex's refresh request by asking the
    CP. Spike S1 ran this live: access tokens last 10 days, several
    machines share one login, and nothing reaches a machine's disk. The mode
    is marked unstable upstream; the fallback is an exclusive lease of the
    whole login, one machine at a time per account. API keys work either way.
  - **A lent token cannot be recalled.** A Codex access token stays valid
    until it expires (up to 10 days), even after the keeper refreshes, and a
    Claude token for a year. Revoking a machine warns about this; a stolen
    machine needs the provider login signed out (Codex) or the token revoked
    (Claude) in the provider's account settings.
- MCP servers are defined on the CP, globally or per workspace, and rendered
  for each session with v1's Codex and Claude renderers. Secrets are sent only
  to the machine running the session. There they sit in the session's own
  files (0600) and, for Codex, on its command line, as in v1: readable by the
  machine's user, unlike lent logins, which never touch the disk.
- Git identity works the same way. Git host tokens are lent like provider
  logins: a credential helper on the machine asks the CP when Git needs one.

## Registration and updates

Summary; details in [registration and updates](v2/registration-and-updates.md).

- `jara-cp invite --worker|--client` prints a one-time code carrying a secret,
  the CP's address and host keys, and the role. `jara join CODE` (or
  `JARA_JOIN_CODE` in a worker container) redeems it once. The CP records the
  machine and authorizes its key for `jara _link`.
- The CP serves Jara releases and pins agent CLI versions. Workers are
  updated one at a time: drain, update, health check, undrain. Clients
  are offered the update when Jara starts. The link protocol accepts the
  current and the previous version.

## Repository and transfer behavior

Clone recreates origin, branch and exact local commit, including unpublished
history using a Git bundle. Copy transfers working files, edits and eligible
untracked files, independently of Git history. Exclusions use Git ignore rules
where available plus `.jaraignore`; ignored-file inclusion must be explicit.

In v2 every workspace has a bare Git mirror on the CP. A copied folder gets a
Jara-owned Git directory outside the folder (in the client's machine
directory), so it checkpoints the same way. `jara add` uploads a
folder's current state as the workspace's first checkpoint; a worker then
starts from the mirror alone, so it needs no access to the origin.
Checkpoints are commits under `refs/jara/<workspace>/`; uncommitted work is a
synthetic commit, built from a temporary index, that never touches the user's
index or branches. Moving a workspace between machines never merges, rebases or
switches the user's branch silently. Diverged history is set aside on a branch
and reported, as in v1. Sync compares content, symlink targets and executable
status, not ordinary permission bits.

## Security boundaries

- Compromising the CP compromises every machine: it decides what runs there and
  holds the credentials. Keep it on a private network (Tailscale or similar),
  and keep its SSH port off the internet.
- The CP never runs agent code (its Codex CLI only keeps tokens fresh), so an
  agent cannot alter the CP's keys, store
  or releases.
- On a worker, agents run as an unprivileged user without the Docker socket.
  A worker's link key is the CP's only way in.
- Credentials at rest on the CP are encrypted with a key file next to the
  store. That protects backups, not a compromised CP.
- v1's workspace transfer hardening (`os.Root`, symlink and `.git` checks)
  applies to every checkpoint a machine applies.

## Non-goals

- Proxying or recording providers' HTTPS traffic.
- Several users on one CP (the store keeps that possible later).
- Direct connections between machines.
- The CP acting as a worker or a client.
- Work placed on a client by the CP: no failover to clients, ever.
- Running v1 and v2 side by side.
- High availability of the CP. It is backed up; while it is down, running
  turns finish and nothing new is placed.

## Primary references

- [OpenSSH AuthorizedKeysCommand and ForceCommand](https://man.openbsd.org/sshd_config)
- [SQLite write-ahead log](https://www.sqlite.org/wal.html)
- [Git transfer protocols](https://git-scm.com/docs/pack-protocol)
- [Git bundles](https://git-scm.com/docs/git-bundle)
- [Codex CLI reference](https://learn.chatgpt.com/docs/cli/reference)
