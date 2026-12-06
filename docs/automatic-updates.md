# Automatic Codex updates

Automatic updates are **opt-in and managed on the Linux Docker host**. The agent
container never receives the host Docker socket. The updater supports guided
native Docker deployments and existing Compose deployments. A native deployment
is detected from its manifest, so it does not need Compose. Optional DinD
deployments use a separate nested daemon and require the Compose overlay flag.
The local client does not administer or update the host deployment.
Guided Docker images also include a Jara client binary for the server's Linux
architecture. `jara deployment upgrade` offers that binary when the server is
newer than the local CLI. Accepting installs it locally and asks you to rerun
the deployment upgrade with the new CLI. This requires a matching Linux client
architecture and a writable local executable directory. Downgrading a server is
refused unless you pass `--force-downgrade`.

## Behavior

`jara host update` checks the npm `latest` release of `@openai/codex`, requires an
exact stable `x.y.z` version, and only upgrades to a newer version. It does not
select prereleases or downgrade an environment.

Before changing the running environment it:

1. Checks for busy Jara sessions, delegated agent tasks, open SSH connections
   and workspace operations.
2. Builds a separate candidate image from the host's deployment source and tool selections.
3. Tests the exact Codex version and real sandbox execution in an isolated
   container with no network, credentials or live data mounts. The sandbox must
   permit workspace writes and refuse writes outside its workspace.
4. Rechecks for active use after the build and takes a maintenance lease. New
   Jara workspace operations are then blocked while the container is replaced.
5. Recreates the agent, waits for Docker health and runs Jara diagnostics.
6. Records the exact successfully installed version in the deployment env file.

A running delegated task counts as active even when detached or waiting for
input. Raw SSH/editor connections also cause deferral when detected.

A persistent Jara chat session with no running turn, pending scheduled prompt or
crunch task does not defer updates, provided every attached client reconnects by
itself. The local `jara` client does; a client run in a direct SSH session on the
host (Termius, for example) does not, so it defers while someone is using it.

A direct SSH terminal with no keyboard input for 2 minutes does not defer
updates when it runs only a shell prompt or a Jara client: the update
disconnects it, and you reconnect afterwards. This also covers connections a
closed phone app left behind. Any other program in the terminal, such as an
editor or a build, still defers, as do running turns and pending work. Device
handoffs still wait for such clients.

When the update takes its lease, it asks each idle session to stop. Local clients show that they are reconnecting, queue prompts
typed meanwhile, and resume the conversation once the environment is back. The
SSH connections carrying these clients do not count as open SSH connections.

A deferred update lists each blocker: terminal sessions (attached or detached),
busy Jara sessions with the reason, other workspace operations with their process,
and SSH connections with their user and running programs. To update anyway, pass
`--force` to `jara host update` or `jara deployment upgrade`. A forced update
still stops idle Jara sessions cleanly, then replaces the container regardless,
interrupting everything it lists, including running agent turns. Local Jara
clients reconnect afterwards. A server whose Jara predates `--force` cannot take
the maintenance lease in this mode, so the update continues without blocking new
workspace operations during the replacement and prints a warning.

If deployment or diagnostics fail, the updater attempts to restore the previous
image and leaves the configured pin unchanged. Image rollback does **not** undo
data-format migrations; maintain backups of persistent volumes independently.
Offline smoke tests do not guarantee compatibility with every future Codex release.

The maintenance lease expires after ten minutes if the updater crashes. If the
running version and env pin disagree, subsequent updates fail with an actionable
message instead of silently overwriting that disagreement. Logs identify the
previous image tag for manual recovery. Candidate and previous images are retained;
image retention/pruning is currently manual.

## Update offers when Jara starts

Opening a conversation in a terminal (`jara`, `jara new`, `jara resume`,
`jara sessions`) offers what is out of date, before the conversation opens:

- **Jara on remotes older than this client.** A remote is older when it runs
  an earlier version or an earlier build of the same version: `install.sh`
  stamps each build with its source and time (`jara version --build` shows it), and a
  host's Jara built from the client's bundle carries the same stamp. A remote
  on a newer version is never offered, whatever its build time, and the
  upgrade these offers start never replaces this client with the server's.
- **Newer Codex and Claude Code releases**, offered for this device and the
  remotes: update this device and the remotes, this device only, or not now.
  When this device is already current, remotes left behind are offered on
  their own, so a remote skipped once keeps being offered.

Only agents signed in on a machine are offered there. This device updates
with each CLI's own updater (`codex update`, `claude update`); a remote is
upgraded once with `jara deployment upgrade`, which also brings its Jara to
this client's build and raises only the agents you accepted. Remotes without a
saved Docker host connection are named, with how to add one. An upgrade that
the remote defers because it is in use is offered again next time.

Release and remote versions come from a check made at most every six hours;
opening waits up to three seconds for a due check and otherwise uses the
previous one while the new one finishes in the background. The check never
lets ssh prompt: a remote that would ask to trust its host key or for a
passphrase is skipped until you connect to it once. "Not now" holds an
offer back for a day, until a newer release comes out. `jara update` checks
right away, including declined offers. Set `JARA_NO_UPDATE_CHECK=1` to turn
the offers off.

## Upgrade Jara itself

After installing a newer local Jara CLI, update a deployment created by guided
setup from the client:

```sh
jara deployment upgrade work
```

This transfers the source bundle embedded in that CLI, builds and validates a
candidate image with native Docker on the host, defers while the environment is
in use, and replaces the server container with rollback on failure. The host
needs no Git, Compose, or Jara installation. Each upgrade checks npm for a newer
stable Codex release and pins it in the replacement image and deployment env.
Pass `--keep-codex-version` to preserve the current Codex pin. Claude Code's pin
is raised the same way unless you pass `--keep-claude-version`; an empty pin
(Claude Code disabled) stays empty. Workspace volumes
remain in place. After success, Jara asks whether to remove the previous image
tag used for rollback. Pass `-y` (for example, `jara deployment upgrade jellyfish -y`)
to answer yes to all upgrade prompts, including previous image removal and
installation of a newer Jara client when the server offers one. Manual Compose
deployments must be upgraded from their host checkout.

The upgrade shows an animated progress bar with the current step; warnings
print above it, and a failed build reports its last lines of output. Pass `-v`
(`--verbose`) to see the full Docker build and command output instead. When the
update offer upgrades several remotes, they upgrade in parallel with one
progress bar each.

## First install

The deployed Jara binary must include the maintenance gate. If upgrading from an
earlier Jara build, first deploy the current source when sessions have been
closed. The updater refuses to replace a container that does not support its gate.

For a guided native deployment, enter its bundled source directory, copy the
updater binary from the running container, and run the check. The native manifest
selects the Docker-only updater automatically:

```sh
cd ~/.jara-deploy-work
docker cp jara-agent-work:/opt/jara/bin/jara /tmp/jara-host
sudo install -m 755 /tmp/jara-host /usr/local/bin/jara
jara host update --project jara-work --check
```

For a Compose deployment, install the Linux Jara binary on the Docker host. Either
build it with Go, or copy the compiled binary from the running container (no host
Go installation needed):

```sh
cd /path/to/jara
mkdir -p bin
JARA_AGENT_ID=$(docker compose -p jara-personal --env-file deploy/.env \
  -f deploy/compose.yaml ps -q agent)
docker cp "$JARA_AGENT_ID:/opt/jara/bin/jara" bin/jara-host
sudo install -m 755 bin/jara-host /usr/local/bin/jara
```

Use the **same project name** as the existing deployment. Run a read-only check:

```sh
jara host update --project jara-personal \
  --compose deploy/compose.yaml --env-file deploy/.env --check
```

To perform an update once, omit `--check`. For a deliberately chosen stable
release, add `--version 0.166.0`. The updater still refuses downgrades.

## Enable an hourly systemd timer

For a Compose deployment, from the checkout on the Docker host:

```sh
sudo install -m 644 deploy/systemd/jara-codex-update@.service /etc/systemd/system/
sudo install -m 644 deploy/systemd/jara-codex-update@.timer /etc/systemd/system/
sudo install -d -m 755 /etc/jara

sudo tee /etc/jara/jara-personal.env >/dev/null <<EOF
JARA_COMPOSE_FILE="$PWD/deploy/compose.yaml"
JARA_ENV_FILE="$PWD/deploy/.env"
EOF

sudo systemctl daemon-reload
sudo systemctl enable --now jara-codex-update@jara-personal.timer
```

For a guided native deployment, use absolute paths to its bundled settings in
`/etc/jara/PROJECT.env` (replace `host-user` with the account used during setup):

```dotenv
JARA_ENV_FILE=/home/host-user/.jara-deploy-work/deploy/.env
JARA_NATIVE_MANIFEST=/home/host-user/.jara-deploy-work/deploy/.jara-native.json
```

Then enable the timer with the same project name, for example
`jara-codex-update@jara-work.timer`. The native manifest selects Docker commands;
no Compose plugin is needed.

Checks run hourly with up to five minutes of randomized delay. If the environment
is in use, the job logs a deferral and checks again on the next timer run. No
scheduler is enabled merely by building or starting the agent container.

The supplied service runs as root to access Docker. For a deployment owned by a
different Docker-authorized user, use a systemd drop-in to set `User=` so updated
env files retain that user's ownership. The service uses the saved host checkout;
it does not pull Jara source or change other tool version selections. Local source
changes present in that checkout are included in candidate builds.

For another Compose project, install a corresponding `/etc/jara/PROJECT.env` and
enable `jara-codex-update@PROJECT.timer`. Different projects should have separate
env files, Compose project names and published ports.

## Inspect or disable

```sh
systemctl list-timers 'jara-codex-update@*'
journalctl -u jara-codex-update@jara-personal.service
sudo systemctl start jara-codex-update@jara-personal.service
sudo systemctl disable --now jara-codex-update@jara-personal.timer
```

The native updater needs Docker Engine and network access for the stable release
lookup and image build. Compose deployments also need the Compose plugin. An
update briefly recreates the container after it is unused; persistent volumes
and host identity remain in place. Do not delete its volumes when updating.
