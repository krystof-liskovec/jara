# Deploying Jara

The control plane and the workers run on their hosts, set up by hand: with
Docker Compose, or as a built binary under systemd. Run every command below
from a checkout of this repository on that host.

Every build is named by a version, which the control plane publishes to its
machines: a machine whose Jara has another name is updated or offered the
update. [version.sh](version.sh) names it: `JARA_RELEASE` when set, or else
the Git commit (`git describe`: a tag, or the commit's hash), with
`-dirty-<hash>` when the sources differ from it. A change to the code always
changes the name, so leave `JARA_RELEASE` empty unless you want names of
your own; then give every build a new one, or the machines keep the code
they have.

## Control plane

### Docker Compose

```sh
cp deploy/compose/control-plane.env.example deploy/compose/control-plane.env   # set the values
docker compose --env-file deploy/compose/control-plane.env -f deploy/compose/control-plane.yaml up -d --build
docker exec jara-cp jara-cp invite --client --name laptop
```

| Variable | Meaning |
|---|---|
| `JARA_RELEASE` | the version's name (default: the Git commit) |
| `JARA_CP_ADDRESS` | the `host:port` machines reach the control plane's SSH at; several comma-separated (LAN, VPN), tried in turn. Joined machines pick up a change while one old address still works |
| `JARA_CP_PORT` | the host port for its SSH (default 2222) |
| `JARA_CP_AUTHORIZED_KEYS` | optional: a file with your SSH public key, to log in as `cp` and run `jara-cp …` over SSH; without it, run them with `docker exec jara-cp jara-cp …` |
| `JARA_AUTO_UPDATE` | `off` stops the hourly look for new Codex and Claude Code versions |
| `JARA_NPM_REGISTRY` | another npm registry for the agent packages |
| `JARA_CP_BIND` | listen only on this address (default: every one), e.g. a LAN or VPN address |
| `JARA_TZ` | the time zone of logs and sessions (default UTC; also for workers) |
| `JARA_LOG_SIZE`, `JARA_LOG_FILES` | the container log's size limit: files of 10m, 5 of them (also for workers) |

The image holds the Jara binaries for amd64 and arm64. The control plane
publishes them on start, so workers update to them and clients are offered
them. The state (`/var/lib/jara-cp`) and the SSH host keys stay in volumes.

### systemd

```sh
scripts/build-release.sh 1.2.3                     # dist/jara-linux-amd64, dist/jara-linux-arm64
sudo install -D -m 0755 -t /usr/local/lib/jara dist/jara-linux-*
sudo ln -sf /usr/local/lib/jara/jara-linux-amd64 /usr/local/bin/jara   # this host's platform
sudo ln -sf jara /usr/local/bin/jara-cp   # on the control plane's host: its commands
```

Then follow the steps at the top of
[systemd/jara-cp.service](systemd/jara-cp.service): a `jara-cp` user, the
unit, and the sshd configuration `jara-cp sshd-config` prints.
Install it again when an upgrade changes it: since SSH-only pairing
(`jara-cp invite --ssh-only`) it passes sshd the offered key (`%t %k`).

Both containers have health checks: the control plane's daemon answers, a
worker's link is up. `docker compose ps` shows them.

### Upgrading the control plane

Check out the new version and run the same `docker compose … up -d --build`,
or replace the binaries and `systemctl restart
jara-cp`. When the control plane starts on a different binary it backs up
its store under `backups/`, runs the new binary, and publishes it:

- workers update to it one at a time, each once its turns finish;
- clients are asked to install it when `jara` starts (`jara update` does it
  at once).

`jara-cp upgrade VERSION BINARY` still upgrades a running control plane
in place, with a check on a copy of the store and a rollback.

## Workers

Get a code on the control plane first: `jara-cp invite --worker --name build-1`.

### Docker Compose

```sh
cp deploy/compose/worker.env.example deploy/compose/worker.env   # JARA_JOIN_CODE, JARA_WORKER_NAME
docker compose --env-file deploy/compose/worker.env -f deploy/compose/worker.yaml up -d --build
```

The worker joins with the code on its first start; its identity stays in the
state volume, the agents' home in another, and Go's and npm's caches in a
third, so they survive image rebuilds. `JARA_WORKER_MEMORY`, `JARA_WORKER_CPUS`
and `JARA_WORKER_PIDS` limit what the agents run (default: no limit). The container is named `jara-worker-NAME` after `JARA_WORKER_NAME`
(`jara-worker` without it). A second worker on the same host needs a project
name and an env file of its own, with its own `JARA_WORKER_NAME`:
`docker compose -p jara-worker-2 --env-file deploy/compose/worker-2.env -f deploy/compose/worker.yaml …`.
Each deployment reads only the env file it is given, so the control plane and
workers can share a host and a checkout.

### systemd

Install the release binary as `/usr/local/bin/jara`, then follow the steps
at the top of [systemd/jara-worker.service](systemd/jara-worker.service): a
`jara-worker` user that joins with the code, and the unit.

### Updates

The control plane updates its workers itself: Jara when it runs a new
version, each worker once its turns finish, and Codex and Claude Code when it
takes new versions of them, installed at once beside the running ones. Rebuild a worker's image only when
`jara-cp machines` reports it as `image outdated`.

## Codex and Claude Code

The control plane fetches the agents' native Linux packages from npm and
hands them to every machine over its link; no machine needs npm or Node.
Every machine runs the same versions, so a conversation can move between
them.

- It looks for new versions every hour, unless `JARA_AUTO_UPDATE=off`.
- `/update` in a chat window, `jara update` on a client and `jara-cp update`
  on the control plane look now. `jara-cp update codex 0.180.0` takes an
  exact version.
- `jara-cp config set codex-version 0.180.0` (or `claude-version`) pins a
  version; the newest then no longer replaces it.
- Every linked worker and client installs a new version at once, busy or
  not, without restarting, once it checked that the version runs. New
  sessions start on it; running ones keep theirs, and a window on one shows
  `Codex 0.180.0 ready · /restart`. An idle session with no window attached
  restarts onto it by itself. `jara-cp machines` shows a machine whose
  install failed. Your own `codex` and `claude` on a client stay as they
  are; when yours is newer, `jara` asks whether to move every machine to it.
- A window opened while workers restart into a Jara update, or while the
  control plane upgrades itself, waits for it (Esc opens it anyway).
