# Registration and updates

How machines (workers and clients) join a control plane (CP), and how the CP
keeps them on its version. Design context: [agreed design](../design.md); messages:
[link protocol](link-protocol.md).

## Installing the control plane

The image (`deploy/cp/Dockerfile`) runs sshd and `jara cp serve`:

```sh
docker build -f deploy/cp/Dockerfile -t jara-cp .
docker run -d --name jara-cp -p 2222:22 -e JARA_CP_ADDRESS=cp.lan:2222 \
  -v jara-cp:/var/lib/jara-cp -v jara-cp-ssh:/var/lib/jara-ssh \
  -v ~/.ssh/id_ed25519.pub:/run/secrets/authorized_keys:ro jara-cp
```

On a host without Docker, run `jara cp serve` as a service user and install
what `jara cp sshd-config` prints. Set the address machines reach the CP at
with `jara cp config set address HOST:PORT`.

`jara cp install [USER@]HOST [--port 2222] [--address HOST:PORT] [--key FILE]
[--replace]` does this over SSH from a workstation: it sends the source bundle
the CLI carries, builds the image on the host, starts it with the owner's
public key (`~/.ssh/id_*.pub` by default), prints the host key's fingerprint
and the first invite code, for this workstation as a client.

`jara worker install [USER@]HOST --code CODE [--name N] [--container NAME]
[--codex-version V] [--claude-version V] [--replace]` builds the worker image
(`deploy/worker/Dockerfile`: Jara, Codex, Claude Code, mise and bubblewrap,
without sshd) and starts it with Codex's seccomp profile, a 30-second stop
timeout and volumes for the machine's state and the agent's home; it joins
with the code on its first start. Several workers can share a host under
different `--container` names.

A worker without Docker runs as a system service. On the worker host, as
root, `jara worker service install --code CODE [--name N] [--user U]`:

- creates the system user `U` (default `jara-worker`, home
  `/var/lib/jara-worker`), unless it exists;
- installs this binary at `/usr/local/bin/jara`;
- joins the control plane as that user with the code;
- writes `/etc/systemd/system/jara-worker.service`, which runs
  `jara worker run` as the user, and enables and starts it.

The unit stops the supervisor alone (`KillMode=mixed`, 60 seconds), so the
worker hands its sessions over before anything is killed. It runs with
`NoNewPrivileges`, a private `/tmp` and a read-only `/usr`, `/boot` and
`/etc`. Releases are installed in the user's machine folder, so the binary
in `/usr/local/bin` is never rewritten. Codex and Claude Code are not
installed for you: put them on the system `PATH` or in the user's
`~/.local/bin`; `install` and `jara worker service status` name any that are
missing. Run `install` again without `--code` to rewrite the unit for a user
that joined already. `jara worker service uninstall` stops and removes the
unit and keeps the user and its data; revoke the machine on the control
plane. Another service manager can run `jara worker run` the same way.

## Invite codes

v1's join flow is kept, with the CP as the only party.

```sh
jara cp invite --worker --name build-1 --labels arm64   # on the CP or from a client
jara cp invite --client --name laptop --ttl 15m
```

The code is `jara2.` followed by base64url JSON:

| Field | Meaning |
|---|---|
| `s` | 32-byte secret |
| `a` | addresses the CP is reachable at (`host:port`, in order) |
| `u` | the SSH user machines log in as (`jara cp config set ssh-user`, default the CP's user) |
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
  is used or expires. `jara cp invites` lists live ones, `jara cp invite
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
  dedicated unprivileged user. Jara does not install a unit for it yet.
- A worker container: the entrypoint runs `jara worker run`, which is the
  supervisor described below.

## Managing machines

```sh
jara cp machines                   # name, role, state, versions, sessions, last seen
jara cp machines drain build-1     # workers: move sessions away, stop placing new ones
jara cp machines undrain build-1
jara cp machines revoke laptop     # stop and forget; busy sessions fail over to workers
jara cp machines label build-1 +gpu -arm64
```

Revoking removes the key from `AuthorizedKeysCommand` output at once, closes
the link, sends `revoked` if possible, and treats the machine as offline for
failover. A revoked machine must join again with a new code.

Phone keys work as in v1: `jara cp keys add FILE --connect-only` adds a phone
key forced to `jara cp connect`, a window on a workspace chosen from a list.

## Releases

A release is the Jara binary for linux amd64 and arm64; one binary serves
every role. A release build names its version
(`-ldflags "-X krystof.liskovec/jara/internal/buildinfo.release=VERSION"`,
or `--build-arg JARA_RELEASE=VERSION` for `deploy/worker/Dockerfile`).

```sh
jara cp release publish VERSION BINARY [--arch amd64|arm64]
jara cp release                  # releases, and each worker's update
jara cp release retry            # resume a rollout a failed update stopped
```

- `publish` copies the binary to `releases/<version>/jara-linux-<arch>` and
  records its SHA-256 and size. A binary for the control plane's own
  architecture must report VERSION (`jara _version`). The release published
  last is the newest.
- Machines fetch artifacts over their link (`release` stream). The link
  authenticates the CP through its pinned host key, so a matching SHA-256 from
  the manifest is enough to trust an artifact.
- A machine reports its Jara and agent versions in `hello`, so the CP always
  knows who is outdated.

## Agent CLI versions

The owner pins the agent CLIs workers run, independently of releases:

```sh
jara cp config set codex-version 0.180.0     # an exact version; empty: the image's
jara cp config set claude-version 2.1.350
```

A worker whose Codex or Claude Code differs from a pin is updated like for
a release (below): it installs the pinned version with npm into
`agents/<agent>-<version>/` in its machine folder, with a launcher that runs
it on the image's Node, and its sessions run that from then on
(`JARA_CODEX_BIN`, `JARA_CLAUDE_BIN`). A version npm does not have fails the
update before anything changes. A worker without npm cannot follow pins.
`jara cp release` shows the pins; a release and the pins roll out together.
A client's agents stay its owner's: `jara` tells, once a day, about one
older than its pin.

## Updating the control plane

```sh
jara cp upgrade VERSION BINARY   # on the control plane, as its user
```

`jara cp run` is the control plane's supervisor, like `jara worker run`: the
image's entrypoint runs it, and so does a service on a host without Docker
(`jara cp serve` alone still works, without upgrades). It runs `jara cp
serve` from the version installed under `versions/<version>/` in the control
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
   starts the previous version; `jara cp upgrade` reports it.
5. **Publish**: the new version publishes itself as a release, so the
   workers update to it one at a time and clients are offered it.

While the CP restarts, machines keep running their sessions, journal events,
and reconnect with backoff. Nothing is placed or failed over meanwhile. This
needs no Docker socket; a change to the image itself (OS packages, sshd)
needs a new image, like a worker's (below).

## Rolling update of workers

When the CP has a release newer than a worker, it updates it with no
action from the owner:

1. **Pick a worker**, one at a time unless `jara cp config set
   update-parallel N` allows more, preferring those with the fewest leases.
   Workers stay in the swarm while they wait.
2. **Drain**: nothing new is placed on it. Busy sessions (a turn running, or
   queued, scheduled or `/crunch` work waiting) finish first; idle ones are
   stopped and their leases released, so their next open places them on
   another worker. Draining gives up after an hour and tries again later.
   `jara cp release force WORKER` does not wait: busy sessions stop and
   continue on other workers, as after a failover.
3. **Install**: `worker.update`. The worker installs the pinned agents, then
   downloads the artifact, checks its size, its SHA-256 and that it reports
   the version, installs it under `versions/<version>/` in its machine
   directory, and exits for its supervisor to start the new version.
4. **Check**: before it links, the new version checks itself: every agent
   the worker had, and every pinned one, starts, and a request goes through
   the agent router to Codex and back (`initialize`, no login needed).
   Agents an update installed are checked the same way; when they fail, the
   worker goes back to the ones before.
5. **Verify**: the worker must link again with the new version and the
   pinned agents within five minutes.
6. **Done**, or **failed**: a version that fails its check or stops before
   it ever linked is rolled back by the supervisor to the previous one, which
   tells the CP why in its hello. The CP marks the update `failed` with that
   reason and stops the rollout until `jara cp release retry`.

`jara worker run` is the supervisor: it runs the installed version, or itself
when none is installed (`versions/current`, `previous`, `confirmed`), restarts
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
(`/etc/jara/worker-image`). A worker reports both, and `jara cp machines`
shows a worker whose image is older than its Jara as `image outdated`.

The owner updates the image from a workstation with the same Jara version:

```sh
jara worker install HOST --replace [--container NAME]
```

`--replace` needs no code: the state volume keeps the worker's identity. The
old container is stopped with its 30 seconds, so its sessions hand over,
before the new image replaces it.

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
- `jara` offers it when it starts ("no" holds it back for a day), and `jara update` installs it at once: the binary
  is fetched through the daemon's link, checked (size, SHA-256, reported
  version) and put in place of the running one, then `jara daemon
  reload` restarts the daemon once no session on it is busy.
- The CP accepts link versions `MinLinkVersion`–`LinkVersion`; when the
  link version goes up, the previous one stays accepted for at least one
  release. A machine older than that links in limited mode: it uploads its
  offline work and fetches the release, and is refused everything else
  (`upgrade_required`); see [link-protocol.md](link-protocol.md).
- Agent CLI versions on a client are the user's; `jara` only says when
  they are older than the control plane's pins.
