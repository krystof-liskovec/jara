# Jara

**Just Another Remote Agent**

Jara runs coding agents (Codex and Claude Code) for you on a small swarm of
machines, and keeps every conversation in one place. Start a turn on your
laptop, close the lid, and a server finishes it. Open the laptop again and the
workspace comes back to your folder. Follow along from your phone over SSH
at any point.

- **The control plane** holds the truth: workspaces, conversations,
  checkpoints, the provider logins, MCP servers, and the list of machines. It
  never runs an agent. It is the only thing you reach over SSH.
- **Workers** are servers. They run sessions the control plane gives them and
  listen to nothing else; you reach them through the control plane.
- **Clients** are workstations. They run sessions in your own folders, open
  chat windows on any workspace, and keep working offline, uploading
  afterwards.

The conversation interface is the same everywhere: streamed replies, approvals
and questions, queued and scheduled prompts, and `/model` to switch between
Codex and Claude Code mid-conversation
([conversation interface](docs/conversation-interface.md),
[controls](docs/conversation-controls.md)).

Linux only. The design and its reasoning are in [docs/design.md](docs/design.md);
the protocol, store and update specifications are under [docs/v2](docs/v2).

## Install the CLI

Requires Go 1.27.3+ or Docker (the installer then builds in Docker).

```sh
./install.sh
```

This installs `jara` into `~/.local/bin`. If the client daemon runs, it
restarts on the new binary once no session is busy.

## Set up a control plane

On a Linux host your machines can reach over SSH, from a checkout of this
repository, with Docker Compose or as a binary under systemd
([deploy/README.md](deploy/README.md)):

```sh
cd deploy/cp
cp .env.example .env        # once: address, version, your SSH key
docker compose up -d --build
```

You run its commands, `jara-cp …`, as its `cp` user: over SSH with the key you
set in `.env`, or without one through Docker (`docker exec jara-cp jara-cp …`).
Everything else is done there:

```sh
ssh -p 2222 cp@cp.lan
jara-cp invite --client --name laptop   # a code for this workstation
jara-cp auth codex          # sign the control plane in (device code)
jara-cp auth claude         # sign Claude in: open the link, paste the code back
                            # (or on a client: jara auth claude, with its browser)
jara-cp auth git github.com # a token for HTTPS Git hosts
jara-cp config set git-name "Your Name"
jara-cp config set git-email you@example.com
jara-cp mcp add NAME …      # MCP servers every session gets
```

Machines never sign in themselves: the control plane lends each session the
login it needs and keeps refreshing it.

## Join this workstation as a client

```sh
jara join jara2.…           # the code jara-cp invite printed; also installs the
                            # user service that keeps the link (jara status shows it)
```

`jara leave` undoes it: it asks first, moves this client's sessions to workers,
has the control plane revoke the client, and deletes Jara's data here
(`~/.local/share/jara`). It refuses while offline work is not uploaded or the
control plane cannot be reached, unless given `--force`.

Then, in any project folder:

```sh
jara add                    # the folder becomes a workspace, as it is now
jara                        # a chat window on it, running here
jara new                    # a new conversation;  jara resume  picks one
jara --on build-1           # run it on a worker instead
jara open NAME              # any workspace, wherever its folder is;  jara workspaces  lists them
```

A Git checkout keeps its branch, unpublished commits and uncommitted edits; a
plain folder gets a Git directory Jara keeps outside it. When the workspace
returns from a worker, your branch is fast-forwarded only if you have not moved
it; otherwise the worker's work is kept on a `jara/aside-…` branch.

A repository cloned on two machines is a workspace on each: when the name is
taken, `jara add` calls the second one after its machine (`app-pc`). The
launcher lists them together and says how they differ. `/bring app-pc` (or
`/bring pc`) in a chat window merges the other clone's changes, committed or
not, into this one as uncommitted changes; the other machine may be off.

`/land` finishes work: it catches up with the main branch, runs the tests,
commits and pushes there. Conflicts and failing tests go to the agent first
([details](docs/conversation-controls.md)).

## Add workers

```sh
ssh -p 2222 cp@cp.lan jara-cp invite --worker --name build-1 [--labels gpu]
# or on its host: docker exec jara-cp jara-cp invite --worker --name build-1
```

Then, on the worker's host, start it with the code: with Docker Compose
(`deploy/worker/compose.yaml`: Jara, mise and no sshd) or as a `jara-worker`
systemd unit; see [deploy/README.md](deploy/README.md). A worker container
gets a 30-second stop timeout, so it can hand its sessions over when it stops.

## Let your PC serve as a worker

```sh
jara serve on               # on the PC; off again with  jara serve off
```

The control plane can then run any workspace on the PC when you pick it, from
the phone's launcher or with `jara-cp open NAME --on PC`, start a new workspace
in one of the PC's Git checkouts (`jara-cp folders PC [add PATH]`, or "New
workspace from a folder here" in the launcher), and give you its shell and
ports (`jara-cp shell PC`). Automatic placement and failover still leave the
PC alone, and the phone's launcher never opens a shell.

## Phones and other SSH apps

Any SSH app can open the launcher without Jara installed, a phone's for
example. Pair it with a code: run `jara-cp invite --ssh-only` on the control
plane, then in the SSH app (Termius, …) make a new key, connect with it as
`cp` to the control plane, and type the code when asked. The key is saved as a
connect-only key; while the code is open, any key the control plane does not
know gets that prompt instead of being refused. Or add the key yourself:
`jara-cp keys add 'ssh-ed25519 AAAA… pixel' --connect-only` (a file or `-`
for stdin works too). Its SSH session then opens the launcher: every workspace, its
conversations, and the machines, with start, open, move and stop. "New
conversation in a new worktree" branches the workspace: a new one on the
branch `jara/NAME`, from its latest checkpoint, that runs on a worker beside
it (`jara-cp workspaces branch NAME` does the same).

"New workspace from a Git URL", at the end of the launcher's list, adds a
workspace from a URL you type or paste (HTTPS, or SSH as
`git@host:owner/repo.git`), names it after the repository, and opens a new
conversation in it; a private repository needs its host's token first
(`jara-cp auth git HOST`).

Typing in the launcher searches the list in front of you. In the left list,
the last entry, "Search all conversations", searches every workspace's
conversations for what you typed: their titles, your prompts and the agents'
replies. Choosing a result opens it, or selects it when its workspace has to
be started somewhere first.

## What happens when a machine goes away

- A worker or client that shuts down or sleeps hands its sessions over within
  seconds; one that loses power is replaced after 30 seconds of silence. The
  turn continues on another worker in the same agent session, and queued and
  scheduled prompts move with it.
- Failover only ever targets workers. A client's workspace goes back to the
  client when it returns and the session is idle.
- A client without the control plane keeps working, also on folders added
  meanwhile. Its turns upload when it is back; if the workspace moved
  meanwhile, they are stored as a fork instead, and you are told.

## Updates

- **Jara**: upgrade the control plane (a new image, or a new binary; see
  [deploy/README.md](deploy/README.md)). It publishes its version, workers
  update one at a time, each after its turns finish, and clients are offered
  the update when `jara` starts (`jara update` installs it now).
- **Codex and Claude Code**: the control plane looks for new versions on npm
  every hour (`JARA_AUTO_UPDATE=off` stops that), fetches them, and every
  worker and client installs them at once, without a restart or a wait:
  new sessions start on them, a window on an older session shows
  `Codex 0.180.0 ready · /restart`, and an idle session with no window
  restarts onto them by itself. `/update` in a chat window looks now. A client never needs
  its own Codex or Claude Code; when yours is newer than the control plane's,
  `jara` offers to move every machine to it. `jara-cp config set
  codex-version|claude-version VERSION` pins a version.
- A window opened while a Jara update restarts the swarm waits for it.

`jara-cp release force WORKER` updates a busy worker now. When a release
needs a newer worker image, `jara-cp machines` says so. See
[registration-and-updates.md](docs/v2/registration-and-updates.md).

## Other commands

`jara help`, `jara-cp help` and `jara worker` list their commands. Among them:
`jara shell MACHINE` and `jara forward MACHINE PORT` reach a worker or a
serving client through the control plane, `jara status` shows what this
machine joined, `jara-cp usage` (or `/usage` in a chat) shows the logins'
usage limits, and `jara-cp audit` shows who did what. `jara daemon
install|uninstall|reload` manages a client's link service by hand.

The agents in a session can hand work to each other, Codex to Claude Code or
the other way round, through Jara's MCP server; see
[docs/agent-delegation.md](docs/agent-delegation.md).

## Development

```sh
go test ./...                 # fake agents; no network or logins
staticcheck ./...
python3 scripts/cp_e2e.py     # a control plane, workers and a client in Docker
python3 scripts/worker_image_checks.py  # the worker image: no root, project toolchains
```

Tests never touch your real Jara, Codex or Claude data. Two opt-in tests use
the installed CLIs: `JARA_REAL_CODEX_TEST=1` and `JARA_REAL_CLAUDE_TEST=1`; see
the [conversation interface](docs/conversation-interface.md#preview-limitations).
