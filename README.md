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

This installs `jara` into `~/.local/bin` and embeds the source bundle the
installers below send to a host. If the client daemon runs, it restarts on the
new binary once no session is busy.

## Set up a control plane

On any Linux host with Docker that your machines can reach over SSH:

```sh
jara cp install admin@cp.lan [--port 2222]
```

It builds the control plane's image there, starts it, authorizes your SSH key
as the owner's, and prints the host key and a first invite code for this
workstation. Everything else is done on the control plane, as its `cp` user:

```sh
ssh -p 2222 cp@cp.lan
jara cp auth codex          # sign the control plane in (device code)
jara cp auth claude         # store a claude setup-token
jara cp auth git github.com # a token for HTTPS Git hosts
jara cp config set git-name "Your Name"
jara cp config set git-email you@example.com
jara cp mcp add NAME …      # MCP servers every session gets
```

Machines never sign in themselves: the control plane lends each session the
login it needs and keeps refreshing it.

## Join this workstation as a client

```sh
jara join jara2.…           # the code jara cp install printed; also installs the
                            # user service that keeps the link (jara status shows it)
```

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

## Add workers

```sh
ssh -p 2222 cp@cp.lan jara cp invite --worker --name build-1 [--labels gpu]
jara worker install admin@build-1.lan --code jara2.…
```

The worker runs in Docker with Codex, Claude Code and mise, and no sshd. On a
host without Docker, run `sudo jara worker service install --code jara2.…`
there instead: a system user and a `jara-worker` systemd unit; see
[registration-and-updates.md](docs/v2/registration-and-updates.md).
Give a worker container `--stop-timeout 30` so it can hand its sessions over
when it stops; the installer does.

## Let your PC serve as a worker

```sh
jara serve on               # on the PC; off again with  jara serve off
```

The control plane can then run any workspace on the PC when you pick it, from
the phone's launcher or with `jara cp open NAME --on PC`, start a new workspace
in one of the PC's Git checkouts (`jara cp folders PC [add PATH]`, or "New
workspace from a folder here" in the launcher), and give you its shell and
ports (`jara cp shell PC`). Automatic placement and failover still leave the
PC alone, and the phone's launcher never opens a shell.

## Phones and other windows

Add a phone's key on the control plane with `jara cp keys add FILE
--connect-only`. Its SSH session then opens the launcher: every workspace, its
conversations, and the machines, with start, open, move and stop. "New
conversation in a new worktree" branches the workspace: a new one on the
branch `jara/NAME`, from its latest checkpoint, that runs on a worker beside
it (`jara cp workspaces branch NAME` does the same).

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

`jara cp upgrade VERSION BINARY` upgrades the control plane, rolling back if
the new version does not come up. It then publishes itself as a release:
workers update one at a time, each after its turns finish, and clients are
offered the update when `jara` starts (`jara update` installs it now).
`jara cp config set codex-version|claude-version VERSION` pins the agent CLIs
workers run, and `jara cp release force WORKER` updates a busy worker now.
When a release needs a newer worker image, `jara cp machines` says so; run
`jara worker install HOST --replace` to rebuild it. See
[registration-and-updates.md](docs/v2/registration-and-updates.md).

## Other commands

`jara help`, `jara cp` and `jara worker` list their commands. Among them:
`jara shell MACHINE` and `jara forward MACHINE PORT` reach a worker or a
serving client through the control plane, `jara status` shows what this
machine joined, `jara cp usage` (or `/usage` in a chat) shows the logins'
usage limits, and `jara cp audit` shows who did what. `jara daemon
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
