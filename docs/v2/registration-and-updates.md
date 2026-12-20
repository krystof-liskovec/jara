# Registration and updates

How machines (workers and clients) join a control plane (CP), and how the CP
keeps them on its version. Design context: [agreed design](../design.md); messages:
[link protocol](link-protocol.md).

## Installing the control plane and workers

Nothing installs a host from a workstation: the control plane and the workers
run on their hosts from a checkout of this repository, with Docker Compose
(`deploy/compose/control-plane.yaml`, `deploy/compose/worker.yaml`) or as a
built binary under systemd (`deploy/systemd/`, binaries from
`scripts/build-release.sh`). [deploy/README.md](../../deploy/README.md) has
the steps.

- The control plane's image (`deploy/cp/Dockerfile`) runs sshd and `jara-cp
  run`, and carries the Jara binaries for amd64 and arm64
  (`JARA_CP_ARTIFACTS`, `/usr/local/lib/jara`). Without Docker, run `jara-cp
  run` as a service user and install what `jara-cp sshd-config` prints. Set
  the address machines reach it at with `JARA_CP_ADDRESS` or `jara-cp config
  set address HOST:PORT[,HOST:PORT…]`. Joined machines follow a change: the
  control plane sends linked machines its addresses at once and in every
  welcome. To move it, add the new address, let the machines link once, then
  remove the old one; a machine keeps the address it is linked through until
  it has linked through a new one.
- A worker's image (`deploy/worker/Dockerfile`: Jara, mise and bubblewrap,
  without sshd) runs with Codex's seccomp profile, a 30-second stop timeout
  and volumes for the machine's state and the agent's home; it joins with
  `JARA_JOIN_CODE` on its first start. Without Docker, a `jara-worker` user
  joins with `jara join CODE` and `deploy/systemd/jara-worker.service` runs
  `jara worker run` as that user (`KillMode=mixed`, so the worker hands its
  sessions over before anything is killed). The host needs no agent CLIs:
  the control plane hands them out.

## Invite codes

v1's join flow is kept, with the CP as the only party.

```sh
jara-cp invite --worker --name build-1 --labels arm64   # on the CP or from a client
jara-cp invite --client --name laptop --ttl 15m
```

The code is `jara2.` followed by base64url JSON:

| Field | Meaning |
|---|---|
| `s` | 32-byte secret |
| `a` | addresses the CP is reachable at (`host:port`, in order) |
| `u` | the SSH user machines log in as (`jara-cp config set ssh-user`, default the CP's user) |
| `k` | the CP's SSH host keys |
| `r` | role: `worker` or `client` |
| `n`, `l` | suggested name and labels (the CP's record decides) |
| `e` | expiry |

- From the secret both sides derive the same Ed25519 key
  (`internal/sshkey`, as v1's `network_key.go` does). The CP stores an `invites` row and authorizes
  that key, until expiry, only for `jara _join`. Default lifetime 15 minutes,
  at most one hour.
- A client issuing an invite asks the CP over its `ui` stream. A
  worker cannot issue invites.
- The code is a credential: anyone holding it can register a machine until it
  is used or expires. `jara-cp invites` lists live ones, `jara-cp invite
  --cancel ID` removes one.

## Joining

```sh
jara join jara2.eyJ…                        # a client, or a bare-metal worker
docker run … -e JARA_JOIN_CODE=jara2.eyJ… --stop-timeout 30 jara-worker   # a worker container
```

A worker that is stopped (SIGTERM) drains for up to 15 seconds: it stops
its sessions, takes final checkpoints and hands running turns to other
workers. Docker's default stop timeout is 10 seconds, so give the container
30 (`--stop-timeout 30`, or `stop_grace_period: 30s` in Compose); a
bare-metal unit needs `KillMode=mixed` so the link's `ssh` outlives the
signal.

A client keeps its link in the Jara daemon, a user service `jara join`
installs (`jara daemon install` does it again, `jara daemon run` runs it in
the foreground). Stopping the daemon drains the
control plane's sessions first, then v1's, which together can take up to
about 45 seconds; `jara daemon install` writes `TimeoutStopSec=60`, so run
it again to update a unit installed before.

1. The machine generates its own key (`~/.local/share/jara/machine_ed25519`,
   or in the container's state volume), derives the invite key from the
   secret, and connects to the first address that answers, with the host keys
   pinned.
2. `jara _join` receives the machine's name, public key and architecture. The
   CP deletes the invite row **before anything else**, then creates the
   `machines` row with the code's role (numbering a duplicate name:
   `laptop-2`), records an audit entry, and answers with the machine id and
   the CP's addresses.
3. The machine writes its configuration (CP addresses, host keys, machine id,
   role) and starts its link. It checks that the link comes up before
   reporting success.
4. A worker container joins once: its state volume keeps the identity, and a
   later start ignores `JARA_JOIN_CODE`.

Keeping the link:

- A client: the Jara daemon (installed by `jara join`, a systemd user unit with
  lingering) keeps the link and starts the client's sessions.
- A bare-metal worker: `jara worker run` under a service manager, as a
  dedicated unprivileged user (`deploy/systemd/jara-worker.service`).
- A worker container: the entrypoint runs `jara worker run`, which is the
  supervisor described below.

## Managing machines

```sh
jara-cp machines                   # name, role, state, versions, sessions, last seen
jara-cp machines drain build-1     # workers: move sessions away, stop placing new ones
jara-cp machines undrain build-1
jara-cp machines revoke laptop     # stop and forget; busy sessions fail over to workers
                                   # (on the machine itself: jara leave, which also deletes its data)
jara-cp machines label build-1 +gpu -arm64
```

Revoking removes the key from `AuthorizedKeysCommand` output at once, closes
the link, sends `revoked` if possible, and treats the machine as offline for
failover. A revoked machine must join again with a new code.

SSH-only keys (a phone's SSH app, say) are forced to `jara-cp connect`, a window on a workspace chosen
from a list. `jara-cp keys add FILE|KEY|- --connect-only` adds one; `jara-cp
invite --ssh-only` pairs one instead: it opens a pairing with a one-time code,
held only in the daemon (15 minutes by default, one at a time, closed after
five wrong codes). sshd's `AuthorizedKeysCommand` gets the offered key
(`%t %k`), and while the pairing is open a key the store does not know is
accepted, forced to `jara cp pair --key FINGERPRINT`, which asks for the code
and, when it is right, stores the key as connect-only and opens the launcher.
An sshd configured without `%t %k` simply never offers pairing.

## Releases

A release is the Jara binary for linux amd64 and arm64; one binary serves
every role. A release build names its version
(`-ldflags "-X krystof.liskovec/jara/internal/buildinfo.release=VERSION"`);
the images and the script also pass `-s -w`, leaving out the symbol table
and debug information.
The images and `scripts/build-release.sh` name it with `deploy/version.sh`:
`JARA_RELEASE` (`--build-arg`), or else the Git commit, with a hash of the
sources when they differ from it, so that changed code always has a new
name.

```sh
jara-cp release publish VERSION BINARY [--arch amd64|arm64]
jara-cp release                  # releases, and each worker's update
jara-cp release retry            # resume a rollout a failed update stopped
```

- `publish` copies the binary to `releases/<version>/jara-linux-<arch>` and
  records its SHA-256 and size; a version `jara-cp upgrade` installed in the
  CP's `versions/` is hard-linked there instead of copied. A binary for the control plane's own
  architecture must report VERSION (`jara _version`). The release published
  last is the newest.
- Machines fetch artifacts over their link (`release` stream), asking for
  them zstd-compressed (`"encoding":"zstd"` in the header; a binary shrinks
  to about a third). The CP compresses an artifact once, on first request,
  into `<artifact>.zst` beside it. A CP from before sends the bytes as they
  are, and a machine from before does not ask, so the machine tells by the
  first bytes; the SHA-256 is checked on the decompressed artifact. The link
  authenticates the CP through its pinned host key, so a matching SHA-256 from
  the manifest is enough to trust an artifact.
- A machine reports its Jara and agent versions in `hello`, so the CP always
  knows who is outdated.

## Agent CLI versions

Every machine runs the same Codex and Claude Code versions, which the control
plane hands out; a conversation can then move between machines. The version
of each agent is the owner's pin, or else the one the control plane took last
(the `<agent>-auto` setting):

```sh
jara-cp update                               # look for newer versions on npm now
jara-cp update codex 0.180.0                 # take an exact version
jara-cp config set codex-version 0.180.0     # pin one; empty: the newest again
jara-cp config set claude-version 2.1.350
```

- **Packages.** Both agents publish their native Linux binaries as one npm
  package per platform, named in the main package's `optionalDependencies`
  (`@openai/codex@0.180.0-linux-x64`,
  `@anthropic-ai/claude-code-linux-arm64@2.1.350`). The control plane
  fetches them from `JARA_NPM_REGISTRY` (default registry.npmjs.org), checks
  npm's SHA-512 integrity, finds the executable (Codex's
  `vendor/<target>/codex-package.json` entrypoint, Claude Code's
  `package/claude`) and keeps them in `agents/<agent>/<version>/` with a
  manifest, for each platform its machines run on. It takes a version only
  once every platform's package is fetched, and keeps the previous version
  besides.
- **Automatic.** Unless `JARA_AUTO_UPDATE` is `off` (or `false`, `no`, `0`),
  it looks at npm every hour and takes a newer latest version of every agent
  the owner did not pin. It never goes back to an older one by itself.
- **On request.** `/update` in a chat window, `jara update` on a client and
  `jara-cp update` look now (`agents.update`, through the asking machine's
  link). A client whose own `codex` or `claude` on `PATH` is newer than the
  control plane's asks at `jara`'s start whether to move every machine to
  it; "no" holds that version back for a day.
- **Install at once.** When its versions change, the control plane sends
  `agents.install` to every linked worker and client, busy or not, with the
  packages for its platform, and again to a machine that links on other
  versions. The machine fetches them on `agent` streams and installs them in
  `agents/<agent>-<version>/` in its machine folder with a launcher, beside
  the versions its sessions run. It does not restart and nothing drains:
  there is no wait screen for agents. Before it selects them
  (`agents/selected.json`) it checks that they run: each reports its version,
  and a request goes through the agent router to the new Codex and back.
  A version that fails keeps the selection before, and the control plane
  shows why in `jara-cp machines`. `jara` on a client still installs what
  the control plane offers when it starts (`agents/offer.json`, from the
  welcome and `agents.available`), as a catch-up.
- **New sessions** start on the selected versions: every session daemon a
  machine starts gets `JARA_CODEX_BIN` and `JARA_CLAUDE_BIN` from the
  selection at its start. The owner's own Codex and Claude Code are left
  alone, and Claude Code's own updater is off in Jara's copies.
- **Running sessions keep theirs.** A session daemon, its agent router and
  app-servers stay on the binaries they started with. The session records
  its launchers in its state, and pruning removes a version only when it is
  selected neither now nor before and no live session runs it.
- **Moving to them.** A session watches the machine's selection (a stat
  every few seconds) and tells its windows when newer versions are ready
  (`jara/ready`, `jara/agents`); they show `Codex 0.180.0 ready · /restart`
  in the controls row. `/restart` restarts the session on the same machine
  with the same conversation, once no turn runs. A session no window is
  attached to restarts by itself once idle (no turn, queued prompt, prompt
  scheduled within a minute, `/crunch` work or delegated task), so unwatched
  machines converge; a busy one, or one a window is attached to, only shows
  the notice.
- **Safety.** A conversation moves between machines only by starting a
  session on the other machine, which runs that machine's selected (newest
  installed) versions, and a session moves to newer versions only by
  restarting. So an older agent never resumes session files a newer one
  wrote, even while machines briefly differ.

## Updating the control plane

```sh
jara-cp upgrade VERSION BINARY   # on the control plane, as its user
```

`jara-cp run` is the control plane's supervisor, like `jara worker run`: the
image's entrypoint runs it, and so does a service on a host without Docker
(it starts the daemon, `jara cp serve`, which only it runs). It runs the
daemon from the version installed under `versions/<version>/` in the control
plane's directory, or itself.

1. **Check**: the binary must report VERSION, and it opens a consistent copy
   of the store (`VACUUM INTO` under `checks/`), runs its migrations on it and
   checks its integrity. When that fails nothing changes.
2. **Install**: the binary goes to `versions/<version>/jara`, and the server
   stops for its supervisor.
3. **Switch**: the supervisor copies the store to `backups/<time>-<from>/`
   and starts the new version.
4. **Verify**: the new version must answer with VERSION within a minute.
   Otherwise the supervisor stops it, puts the backed-up store back and
   starts the previous version; `jara-cp upgrade` reports it.
5. **Publish**: the new version publishes itself as a release, so the
   workers update to it one at a time and clients are offered it.

A control plane that starts on a different binary than before (a new image,
or a new binary under systemd) backs up its store under `backups/`, runs that
binary instead of a release `jara-cp upgrade` installed earlier, and
publishes it with the binaries for the other platforms in
`JARA_CP_ARTIFACTS` (default: beside its own). A build without a version
(`dev`) is not published.

While the CP restarts, machines keep running their sessions, journal events,
and reconnect with backoff. Nothing is placed or failed over meanwhile. This
needs no Docker socket; a change to the image itself (OS packages, sshd)
needs a new image, like a worker's (below).

## Rolling update of workers

When the CP has a release newer than a worker, it updates it with no
action from the owner (agent versions do not go this way; see above):

1. **Pick a worker**, one at a time unless `jara-cp config set
   update-parallel N` allows more, preferring those with the fewest leases.
   Workers stay in the swarm while they wait.
2. **Drain**: nothing new is placed on it. Busy sessions (a turn running, or
   queued, scheduled or `/crunch` work waiting) finish first; idle ones are
   stopped and their leases released, so their next open places them on
   another worker. Draining gives up after an hour and tries again later.
   `jara-cp release force WORKER` does not wait: busy sessions stop and
   continue on other workers, as after a failover.
3. **Install**: `worker.update`. The worker downloads the artifact (unless `versions/<version>/jara` already is that
   artifact), checks its size, its SHA-256 and that it reports
   the version, installs it under `versions/<version>/` in its machine
   directory, and exits for its supervisor to start the new version.
4. **Check**: before it links, the new version checks itself: every agent
   the worker had starts, and a request goes through the agent router to
   Codex and back (`initialize`, no login needed).
5. **Verify**: the worker must link again with the new version within five
   minutes.
6. **Done**, or **failed**: a version that fails its check or stops before
   it ever linked is rolled back by the supervisor to the previous one, which
   tells the CP why in its hello. The CP marks the update `failed` with that
   reason and stops the rollout until `jara-cp release retry`.

`jara worker run` is the supervisor: it runs the installed version, or itself
when none is installed (`versions/current`, `previous`, `confirmed`; other
installed versions are removed whenever it starts the worker), restarts
it with backoff when it stops, and ends when the machine is no longer joined
(revoked). This works the same on bare metal (a system unit runs
`jara worker run`) and in a container (the entrypoint execs it under `tini`),
and needs no Docker socket.

### Image changes

A release changes the Jara binary; the image around it (base image, OS
packages, Node, the launchers, Codex's seccomp profile) changes rarely, and
not by itself. Every binary carries a fingerprint of the worker image recipe
it belongs with (`deploy/recipe.go`, `jara _worker-image`), and the image
is stamped at build with the one it was built from
(`/etc/jara/worker-image`). A worker reports both, and `jara-cp machines`
shows a worker whose image is older than its Jara as `image outdated`.

The owner rebuilds the image on the worker's host, from a checkout of the
same Jara version:

```sh
docker compose -f deploy/compose/worker.yaml up -d --build
```

It needs no code: the state volume keeps the worker's identity. The old
container is stopped with its 30 seconds, so its sessions hand over, before
the new image replaces it, and the new image's Jara runs instead of the
release the control plane installed in the old one.

This is not automatic on purpose. Rebuilding and replacing a container needs
the Docker socket, which is root on the host, and the worker container,
where the agents run, is the only thing on the host that hears from the
control plane: anything it passed to a host-side updater could have been
planted by an agent. An automatic image update needs a channel of its own
from the control plane to the host, such as an updater that joins as a
machine of its own.

## Clients

- The CP names the newest release and its artifact for the client's
  platform in the welcome, and announces one published later with
  `release.available`. The client's daemon keeps it in `release.json` in the
  machine directory; the CP never updates a client itself.
- `jara` offers it when it starts ("no" holds it back for a day), and `jara
  update` installs it at once: the binary is fetched through the daemon's
  link, checked (size, SHA-256, reported version) and put in place of the
  running one, then `jara daemon reload` restarts the daemon once no session
  on it is busy.
- A window waits while a release update restarts the swarm: while workers
  install a release (`update.status`), or for up to three minutes after the control
  plane said it stops to upgrade itself (`cp.upgrading`) until the link is
  back. A phone's `jara-cp connect` waits the same way. Esc opens the window
  anyway.
- The CP accepts link versions `MinLinkVersion`–`LinkVersion`; when the
  link version goes up, the previous one stays accepted for at least one
  release. A machine older than that links in limited mode: it uploads its
  offline work and fetches the release, and is refused everything else
  (`upgrade_required`); see [link-protocol.md](link-protocol.md).
