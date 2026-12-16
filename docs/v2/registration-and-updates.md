# Registration and updates

How workers join a control plane (CP), and how the CP keeps the swarm on its
version. Design context: [agreed design](../design.md); messages:
[link protocol](link-protocol.md).

## Installing the control plane

```sh
jara cp install --host cp.lan        # Docker on the host, or --direct for systemd
jara cp install --host cp.lan --direct
```

- It reuses v1's guided deployment (SSH to the host, bundled source, native
  `docker build`/`docker run`) and direct install (binary plus systemd unit).
  The CP image contains no agent CLIs. It also contains the Jara binaries for
  every platform workers use, which become the first release.
- Install records the owner's public key as an `owner` client key, prints the
  CP's host key fingerprint for verification, and prints the **first invite
  code**, usually for this workstation as a full worker.

## Invite codes

v1's join flow is kept, with the CP as the only party.

```sh
jara cp invite --headless --name build-1 --labels arm64   # on the CP or from a full worker
jara cp invite --full --name laptop --ttl 15m
```

The code is `jara2.` followed by base64url JSON:

| Field | Meaning |
|---|---|
| `s` | 32-byte secret |
| `a` | addresses the CP is reachable at (`host:port`, in order) |
| `k` | the CP's SSH host keys |
| `r` | role: `headless` or `full` |
| `n`, `l` | suggested name and labels (the CP's record decides) |
| `e` | expiry |

- From the secret both sides derive the same Ed25519 key (as
  `network_key.go` does in v1). The CP stores an `invites` row and authorizes
  that key, until expiry, only for `jara _join`. Default lifetime 15 minutes,
  at most one hour.
- A full worker issuing an invite asks the CP over its `client` stream. A
  headless worker cannot issue invites.
- The code is a credential: anyone holding it can register a worker until it
  is used or expires. `jara cp invites` lists live ones, `jara cp invite
  --cancel ID` removes one.

## Joining

```sh
jara worker join jara2.eyJ…                 # full worker, or bare-metal headless
docker run … -e JARA_JOIN_CODE=jara2.eyJ… jara-worker   # headless container
```

1. The worker generates its own key (`~/.local/share/jara/worker_ed25519`, or
   in the container's state volume), derives the invite key from the secret,
   and connects to the first address that answers, with the host keys pinned.
2. `jara _join` receives the worker's name, role, public key, OS and
   architecture. The CP deletes the invite row **before anything else**, then
   creates the `workers` row (numbering a duplicate name: `laptop-2`), records
   an audit entry, and answers with the worker id and the CP's addresses.
3. The worker writes its configuration (CP addresses, host keys, worker id,
   role) and starts its link. It checks that the link comes up before
   reporting success.
4. A full worker then offers to sign in to the CP as a client (its link
   already serves `client` streams) and to import v1 data
   (`jara cp import`). A headless container joins once: its state volume
   keeps the identity, and a later start ignores `JARA_JOIN_CODE`.

Running the worker:

- Bare metal: `jara worker install` adds a systemd unit (a user unit with
  lingering for full workers, a system unit with a dedicated `agent` user for
  headless servers) running `jara worker run`.
- Docker: the worker image's entrypoint runs `jara worker run --role
  headless` under the supervisor described below.

## Managing workers

```sh
jara cp workers                  # name, role, state, versions, sessions, last seen
jara cp workers drain build-1    # move its sessions away and stop placing new ones
jara cp workers undrain build-1
jara cp workers revoke laptop    # stop and forget; sessions it held fail over
jara cp workers label build-1 +gpu -arm64
```

Revoking removes the key from `AuthorizedKeysCommand` output at once, closes
the link, sends `revoked` if possible, and treats the worker as offline for
failover. A revoked worker must join again with a new code.

Phone keys stay as in v1: `jara cp key add --connect-only FILE` adds a client
key forced to `jara connect`.

## Releases

A release is the set of Jara binaries (linux amd64 and arm64 for every role,
darwin amd64 and arm64 for full workers) plus pinned Codex and Claude Code
versions. The CP stores it under `releases/<version>/` with a manifest of
SHA-256 sums.

- Workers fetch artifacts over their link (`release` stream). The link
  authenticates the CP through its pinned host key, so a matching SHA-256 from
  the manifest is enough to trust an artifact.
- A worker reports its Jara and agent versions in `hello` and in heartbeats,
  so the CP always knows who is outdated.

## Updating the control plane

```sh
jara cp upgrade                  # from the owner's machine, over the saved host access
```

- The new CP image or binary is built and smoke-tested as in v1's host
  updater (candidate image, health check, roll back on failure). It backs up
  the store and runs migrations.
- While the CP restarts, workers keep running their sessions, journal events,
  and reconnect with backoff. Nothing is placed or failed over meanwhile.
- After it is back, the new release is published to workers.

## Rolling update of headless workers

When the CP has a release newer than a headless worker, it updates it with no
action from the owner:

1. **Pick one worker** at a time (configurable: `jara cp config set
   update.parallel 2`), preferring idle ones. Workers stay in the swarm while
   they wait.
2. **Drain**: no new placements; idle sessions are moved to another worker;
   busy sessions finish their turn, then move. With no other worker able to
   take them, it waits for them to become idle and runs them again on the
   updated worker afterwards. Draining gives up after an hour and retries
   later (`--force` moves busy sessions at a checkpoint).
3. **Install**: `worker.update`. The worker downloads the artifacts, checks
   their sums, installs the binary and the pinned agent CLIs next to the old
   ones, and restarts into the new binary.
4. **Verify**: the worker must reconnect with the new version and pass its
   self-check (agent CLIs start, a fake-agent session round trip) within five
   minutes.
5. **Undrain**, or **roll back** to the previous version on failure, mark the
   update `failed`, and stop the rollout for the owner to look at.

How a worker installs:

- **Bare metal**: replaces its own binary atomically (rename) and lets systemd
  restart it, as v1's direct-host updater does; agent CLIs are installed under
  the Jara-managed prefix.
- **Docker, binary and agent CLIs**: the container runs a small supervisor
  (`jara worker supervise`, PID 1 under `tini`). Binaries and agent CLIs live
  in the persistent state volume under `versions/<version>/`; the supervisor
  restarts the worker on the new one. This needs no Docker socket and covers
  almost every release.
- **Docker, image changes** (base image, OS packages): when a release needs a
  newer image, the worker reports `image_outdated`. A host-side updater, a
  systemd timer next to Docker like v1's `jara-codex-update`, asks the CP for
  the target image and runs v1's candidate build, smoke test, replace and roll
  back. Without it, the CP shows the worker as needing an image update and
  keeps it on the last release its image supports.

## Full workers

- The CP announces new releases with `release.available`. A full worker's
  `jara` offers the update when it starts (v1's update offer), installs it,
  and restarts its worker service once no session on it is busy (as v1's
  `jara daemon reload` does).
- The CP accepts link version N and N−1. A full worker older than that gets
  `upgrade_required`: it can fetch the release and upload its offline journal,
  but receives no new sessions until it updates.
- Agent CLI versions on a full worker are the user's; the CP only warns when
  they are older than the release's pins.
