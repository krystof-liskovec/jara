# Plain SSH and phone access

The environment runs ordinary OpenSSH. Jara is only needed on the server; a phone
or other SSH client does not need the local Jara CLI. Your phone opens the same
conversations you use from your laptop, wherever they run, and follows them
when they move between your computer and the host.

## Termius setup

1. Add a host with your deployment's reachable hostname, published SSH port
   (2222 by default), the Jara SSH username, and an authorized SSH key. Guided
   setup asks for this username; it defaults to `agent`.
2. Verify the SSH host fingerprint through trusted host access, as described in
   the [deployment guide](../README.md#deploy-on-a-linux-docker-host).
3. Connect and run `jara connect` to open the [launcher](tui.md#launcher).

Conversations opened this way show the host's name in their controls (`⇄
jellyfish`). The host learns it from your Jara client, which sends the name
you gave the host during `jara setup` or `jara remote add`, and whenever it
opens a session there; on a host only ever reached directly, set it with
`jara config set host-name NAME` on the host.

For direct access to the menu whenever you connect, set the host's **Startup
Command** to `jara connect`. Termius documents startup snippets in its
[snippets guide](https://docs.termius.com/terminal/snippets.md).

If your Termius plan does not include startup snippets, use a separate phone
key with `--connect-only`:

```sh
jara key install --remote NAME --public-key ~/.ssh/termius.pub --connect-only
```

Keep the unrestricted key for VS Code. Make the phone key's public half
available to your Jara client and install it with the command above. Configure
Termius to use that key; SSH will launch `jara connect` automatically for it. A
connect-only key cannot open a normal shell, use SFTP, or forward ports.

On a host where Jara is [installed directly](direct-host.md#phone-keys), add
the phone key to `~/.ssh/authorized_keys` yourself, with the same forced command.

Guided deployments support `jara key install --remote NAME --public-key FILE`,
`jara key list`, and `jara key remove --fingerprint SHA256:...`. These use the
saved Docker-host connection to update the live authorized key file without
restarting the agent.
For a manual Compose deployment, edit `deploy/authorized_keys` and recreate the
agent using the same Compose project and files (including the Docker overlay when
enabled). The entrypoint installs that file when the container starts. No password
login is enabled.

The default deployment binds SSH to host loopback; the phone needs access through
your existing jump host/tunnel or a reachable `JARA_SSH_BIND` address. `localhost`
on your phone is not the Docker host. Each environment has its own SSH port and
host identity; save a separate Termius host for each.

## Commands after connecting

The SSH examples use `agent`, the default username. Replace it with your selected
Jara SSH username if you changed it during setup.

```sh
jara connect                            # The launcher: projects and conversations
jara connect WORKSPACE_ID               # Open the workspace's conversation
jara connect --new WORKSPACE_ID         # A new conversation in the workspace
jara connect --worktree WORKSPACE_ID    # A new conversation in a separate Git worktree
jara connect --last                     # Back to the most recently used session
```

The launcher lists projects with where each one runs, and the selected
project's conversations, with **New conversation** at the top. It starts on the
default provider (`/model` switches) and, when a computer could run it too,
asks on which machine, naming each one (`desktop · runs it now`, `jellyfish ·
this host`). Choosing a conversation opens it wherever it runs now; a reported
active turn appears as `working`.

**Devices**, below the projects, lists the computers that ran `jara device
allow` and linked to this host (see [network of devices](network.md)), online
or asleep with when they were last seen. A device shows the folders it has
opened with Jara that are not already projects: a running one offers to join it
or to start a new conversation in it; one attached to another host asks before
the device takes it over; otherwise the folder's session starts on that
computer. The host relays it, so the computer needs no SSH server.

**Other hosts** lists the network's other Jara hosts once your computer has run
`jara network share` (rerun it after adding or removing a remote). Choosing one
opens its `jara connect` menu, logging in with your phone's key through
SSH agent forwarding: enable **Agent Forwarding** on the Termius host, and
authorize the same key on every host. The target's host key is pinned from the
shared list. While forwarding is on, agents on the host can use your key too, so
enable it only on the Termius host you hop from. Leaving the other host's menu
returns to this one.

History comes from the installed Codex app-server's local metadata API and
Jara's own records; it does not require an inference request.

From a computer without the Jara client, open the same menu directly:

```sh
ssh -t -p 2222 agent@example.org jara connect
```

On interactive terminals, the launcher and menus adapt to the terminal size; on
a phone-width screen the launcher shows one pane at a time. See
[keyboard navigation](tui.md#keyboard-navigation): arrows or Ctrl-P/Ctrl-N move,
Enter opens, `1`–`9` open the numbered rows in menus, typing searches, Escape
or Left goes back, and Ctrl-C closes Jara. Running sessions are left running.
The project order follows the latest conversation activity.

Noninteractive input and `TERM=dumb` retain a numbered, line-based menu: enter the
number followed by Enter. Choose `q` to leave the menu; when run from an
existing shell, this returns to that shell. An empty environment still offers
setup diagnostics. The menu does not clone files from the phone.

Sessions are shared, so a phone and laptop can see and control the same
conversation. `/menu`, Left on an empty input box, or `/detach` returns to the
launcher and leaves it running; a dropped mobile connection leaves it running too. Reconnect and run `jara
connect` (or `jara connect --last`) to continue. A
container restart stops running sessions; workspace files and conversation
history persist, and opening the conversation again continues it. Ctrl-C
interrupts a running turn. See [conversation controls](conversation-controls.md)
for approvals, multiline prompts, questions and cancellation.

Connections using an ordinary key retain normal SSH behavior, so VS Code and
SFTP continue to work. The connect-only Termius key forces `jara connect` and
cannot run shell commands or SFTP. You can use `vim`/`nvim` over SSH when those
packages were selected for the image. Docker and per-project toolchains work in
SSH sessions as documented elsewhere.

## Working from a phone

The Jara conversation interface adapts to phone screens:

- Below 18 rows (the on-screen keyboard is open) the model, reasoning, and
  context meter move into the input box border, and the hint line is dropped,
  so most of the screen shows the conversation.
- Below 60 columns function-key labels and desktop-only hints disappear. Tap
  instead: the model or reasoning label opens its picker, a menu entry chooses
  it, and the `[ ⏎/y Allow ]` / `[ n Deny ]` row answers an approval; `/diff`
  lists the conversation's changes. With an empty input box, Enter or `y`
  allows the approval and `n` denies it.
- End a line with `\` before Enter to continue the message on a new line.
- Long code and diff lines are cut with `…` instead of wrapping; `/export`
  saves the full text.

**Push notifications.** `/notify https://ntfy.sh/YOUR-SECRET-TOPIC` makes the
session send a notification when a turn that ran for 15 seconds or more
finishes, or an approval or question waits, even after the phone disconnects.
Install the ntfy app and subscribe to the same topic; any webhook that accepts a
POSTed text body works too. Notifications name the workspace and the event,
never conversation text. `/notify test` sends one now and `/notify off` stops
them. The setting lives on the host and needs a persistent Jara session.

**Reconnecting.** `jara connect --last` goes straight back to the most recently
used running session, or opens the menu when none runs; use it as the Termius
Startup Command. For connections that survive network changes, use mosh: the
image includes `mosh-server`, and Compose publishes UDP ports 60001-60004 on
`JARA_SSH_BIND` (change the host side with `JARA_MOSH_PORTS`, e.g.
`61001-61004`). Enable Mosh on the Termius host and allow those UDP ports
through any firewall; a jump-host tunnel carries only SSH, so mosh needs the
ports reachable directly. Connect-only keys run `jara connect` and cannot start
`mosh-server`. A mosh server whose client stays silent for 24 hours exits, so
an abandoned one does not keep its terminal attached or hold one of the four
ports; set `MOSH_SERVER_NETWORK_TMOUT` (seconds) in the container to change it.

## Verification

`scripts/menu_e2e.py` checks 32-, 40- and 80-column SSH layouts, live resizing,
pagination, terminal restoration and creation of a real Codex session at 40 columns.
The standard transport suite covers the menu, direct workspace attachment,
terminal reuse, detach, plain resume and normal shell commands through standard
OpenSSH. The real Codex suite also reattaches to the actual Codex sign-in UI
through plain SSH after an abrupt laptop disconnect, without importing credentials
or making model calls. Termius/iOS/Android rendering and background behavior need
on-device validation; standard OpenSSH testing does not establish those details.
