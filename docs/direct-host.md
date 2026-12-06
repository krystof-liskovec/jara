# Jara directly on a machine (no Docker)

A remote host does not have to be a Docker container. Jara can be installed
directly on a Linux or macOS machine you reach over SSH, such as a home server,
a spare desktop or a VM, and it then works like any other host: device handoffs,
`jara connect` from a phone, projects, standby forwarding and networks.

## What it needs

- SSH access to the machine as an ordinary user. No root is needed.
- Git, tmux and Codex (or Claude Code) installed there, so that a login shell
  finds them. `mise` is optional: without it, project toolchains (`mise.toml`,
  `.tool-versions`) are not installed automatically.
- `gzip` on the host. If the host's processor or OS differs from this
  computer's, Jara builds a binary for it from its bundled source, which needs
  Go on this computer.

## Install

```sh
jara setup                       # choose remote, then install
jara remote install lab --host lab.example [--user me] [--port 22] [--identity ~/.ssh/id_ed25519]
```

Jara logs in once to read the host's platform, home directory and the PATH of
your interactive login shell. It then copies itself (or a build for the host)
to `~/.local/share/jara-host/bin/jara`, and writes a launcher,
`~/.local/share/jara-host/jara`, that runs it with that PATH. A noninteractive
SSH session gets almost no PATH, so the client runs the launcher by its full
path (saved as the remote's `command`). The launcher is also linked as
`~/.local/bin/jara` when that name is free, so `jara connect` works from an SSH
login, such as a phone's. Conversations and workspaces live in
`~/.local/share/jara`, as on any host.

Where systemd is available, the install also:

- runs `loginctl enable-linger` for you, so your processes keep running
  without a login session (an administrator may have to do this instead);
- runs `jara _session-janitor` as the user service
  `jara-session-janitor.service`, which ends delegated tasks left detached for
  a day (`JARA_SESSION_IDLE_TIMEOUT`).

If logind is set to end a user's processes at logout (`KillUserProcesses=yes`),
conversations stop when you disconnect; the install warns about it.

After installing, setup continues as for other hosts: sign in to Codex
(`jara auth codex --remote lab`) and Claude Code, and set a Git identity.

## Update

Run `jara remote install lab` again. It reuses the saved connection, replaces
the binary and launcher, and picks up a changed PATH, for example after you
installed a tool in a new place. When a client is newer than the host, its
update offer does the same. Codex and Claude Code are yours to update on the
host.

An existing install made by hand works too: give its path with
`jara remote add lab --host lab.example --command /path/to/jara`.

## Phone keys

`jara key install` edits a Docker deployment's keys. On a direct install, add a
phone key to `~/.ssh/authorized_keys` yourself. To make it open the launcher
and nothing else, prefix it with:

```text
command="/home/me/.local/share/jara-host/jara connect",no-port-forwarding,no-agent-forwarding,no-X11-forwarding ssh-ed25519 AAAA… phone
```

## Security

There is no container around the agents: they run as your SSH user and can
reach whatever that user can, limited only by each provider's own sandbox
(Codex runs commands in its Linux sandbox, which uses bubblewrap). Prefer a
dedicated user account for Jara on a machine you share or keep personal data
on. Jara changes nothing outside that user's home, apart from linger.

Standby hosts and networks keep their keys in a managed block of
`~/.ssh/authorized_keys`, each forced to run only its Jara operation through
the launcher.
