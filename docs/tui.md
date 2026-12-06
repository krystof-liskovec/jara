# Jara terminal interface

Jara reads the terminal's background color once using the OSC 11 query, then
builds visible card and selection surfaces from that color. Text and accent
colors adapt for dark, light and middle gray backgrounds. The query happens
before entering the menu so the response does not affect key navigation.

If the terminal does not answer the query, Jara uses `JARA_TMUX_BACKGROUND`,
then the host's configured background, then its built-in fallback. Set
`JARA_TMUX_BACKGROUND=#RRGGBB` on the host when a phone terminal does not
support the query and its theme differs from the configured background.
`JARA_THEME=light` and `JARA_THEME=dark` explicitly select fixed palettes;
`NO_COLOR` disables styling.

Menus are drawn with [Bubble Tea](https://github.com/charmbracelet/bubbletea)
and [Lip Gloss](https://github.com/charmbracelet/lipgloss): a rounded frame with
the title set into its top border and the shortcuts into its bottom one, warm
orange accents, and a selection bar on the chosen row. Lists are centered at a
readable width on desktops and use the whole width on phones, with each row's
detail line hidden on short screens. Selection never changes row content.
Typing searches titles and details; long lists scroll with the selection.

## Launcher

`jara connect` on a host, and the SSH entry point, open the launcher:

```text
╭─ jara · jellyfish ─────────────────────────────────────────────────╮
│ PROJECTS                  │ jara                                   │
│▌ ● jara           desktop │ ● runs on desktop · working            │
│  ◐ anytoggl          host │ main · krystof.liskovec@gitea          │
│  ◆ website                │                                        │
│                           │  + New conversation                    │
│ DEVICES                   │    Default provider · on desktop or j… │
│  ⇄ desktop        working │  ○ Fix sync lockout            desktop │
│  ⇄ laptop            ⏾ 3h │    Codex · working · recent            │
│                           │  ○ Idle file watcher                   │
│ MORE                      │    Codex · 2h                          │
│  ✦ Diagnostics            │                                        │
╰─ ↑↓ move  ⏎ open  type search  ^r refresh  esc quit ───────────────╯
```

The sidebar lists projects, each with where its agent runs now: a device
(`desktop`, green, orange while a turn runs; `⏾` when it went offline), this
host (`host`, blue), or nothing. The right pane shows the selected project:
where it runs, its branch and origin, a *New conversation* row (on the default
provider; `/model` switches inside it) that names the machines it can run on,
and its conversations, newest first. Conversations a device checkpointed here
are listed too, even when this host never ran them; the one a machine has open
carries that machine's name. Opening a conversation continues it wherever its
project runs now.

Starting a new conversation (Enter on its row, the first one) asks where to run it
when there is a choice. Each place is named by its machine, with its role beside it:

- **The device running the workspace** (`runs it now`) — it starts there and
  you follow it from here, as with any conversation a device runs.
- **This host, by name** (`this host`) — the device hands the workspace over
  first, as `/remote` would, and does not take it back by itself. When a turn
  is running there, the launcher waits for it to end (Esc stops waiting; the
  device still hands over after its turn), then opens the new conversation here.
- **Another linked device with the folder** (`device`, `jara device allow`) —
  it takes the workspace over and starts the session there.

*Delete project*, the last row of a project with a workspace on this host, asks
first (*Keep it* is selected), then removes the workspace's files, Jara's Git
worktrees and its metadata, as `jara workspace delete` does; unpushed work is
lost. It refuses while a device runs the project or a turn is running here.
Its conversations no longer appear, since their folder is gone.

**Devices** lists every computer linked to this host with `jara device allow`,
including ones that went offline in the last 30 days, with when they were last
seen; an offline device explains that its projects continue on this host. A
device's rows are the folders it has opened with Jara that are not projects
here (those are reached through their project). Enter on a running folder asks
whether to join its session or start a new conversation in it; on a folder
attached to another host it asks before the device takes that workspace over;
a local folder starts its session there directly.

Leaving a conversation (`/menu` or Left on an empty input box, `/detach`,
`/quit`, Ctrl-D) returns to the launcher at the same project, and an error opening one shows above it; Esc on the sidebar
closes Jara. A dropped connection just ends.

On a phone-width terminal the launcher shows one pane at a time: Enter opens a
project or device, Esc returns to the list.

## GitLab and Gitea repositories

Choose **Browse repositories** in `jara menu`, or in Projects on the host (handy
from a phone), to see the GitLab and Gitea instances saved on that host. Pick an
instance to search the repositories its token can reach; selecting one clones it
on the host and opens a new conversation in it. A host can save any number of
instances, including several of each kind.

**Add a GitLab or Gitea instance** at the end of that list asks for the GitLab
hostname or Gitea URL and an access token (input hidden), with a link to the page
that creates one. Adding an instance again replaces its token. The same works from
the command line with `jara auth gitlab --host HOST --token-stdin` or
`jara auth gitea --url URL --token-stdin`. The matching provider CLI (`glab` or
`tea`) must be installed on the host; it also sets up Git access for pushing.
`jara clone REPOSITORY_URL` clones any HTTPS or standard SSH URL, with
`--remote NAME` to choose the Jara host.

## Blank projects

Choose **New blank project** in `jara menu` (or in the Projects list on the
host) and enter a name. Jara creates an empty Git repository on the chosen remote,
registers it as a project, and opens a new conversation in it. The repository has
no commits and no origin; add one with `git remote add` when you want to push.

## Projects and conversations

The SSH entry point and `jara sessions` open Projects. Jara combines registered
workspaces with saved Codex conversation directories. Conversations inside a
registered workspace's subdirectories belong to that project. Project names use
the repository name; owner and host remain visible in the secondary line to
distinguish repositories with the same name. Projects sort by the most recently
updated conversation. Empty registered projects remain available for new chats.

Projects reloads history, terminal counts and where each project runs when you
return to the list. Press Ctrl-R or F5 in the launcher, or choose **Refresh
projects** (in its sidebar and in the plain menus), to fetch chats created elsewhere while it was open.
History failures display **History unavailable**, rather than a misleading zero
count; partial results show a lower-bound count and **history incomplete**.
The Codex history fallback remains available, with the loading error visible.

Separate checkouts of the same repository have distinct labels. New workspaces
record the originating device and local path: duplicates appear as `jara · laptop`
and `jara · desktop`. Multiple checkouts on one device include enough of their
source paths to distinguish them. Existing workspaces without device metadata
use their creation time, with a short workspace reference when times coincide.
Labels stay with their checkout as the activity order changes, including inside
the project. The secondary line shows the current Git branch and, when recorded,
the source path alongside conversation and terminal counts.

Opening a Git folder on a new device checks the host for ready checkouts of the
same repository. Choose an existing checkout to link this folder to it, or clone
a separate checkout. The chooser uses the same device and path labels as Projects.
The link is remembered for this local folder; future `jara` invocations reopen it.
Setup's `open` choice uses this flow too. Explicit `--clone` skips discovery.
For a folder already linked to a checkout, use `jara --choose-workspace` or
**Choose checkout for this folder** in `jara menu` to select another one.

Linking preserves the remote branch and files. Local working edits can be synced
after confirmation, or later with `jara sync push`; remote edits are preserved
and conflicting changes stop the transfer. Initial sync uses the local committed
tree as its baseline, so joining does not replace a remote checkout with local
commits. Later file changes are tracked by the usual sync baseline, and later
commits transfer as commits when the destination can fast-forward.

Opening a project shows conversation names, falling back to the prompt preview.
The secondary line contains the provider, age and whether it is `working`.
Choosing a conversation opens it in Jara's interface, wherever it runs now.

Registered workspaces open in a persistent session that outlives the SSH
connection. Conversations outside registered workspaces open directly in the
SSH terminal using their saved working directory, without that persistence.

In the conversation composer, Up and Down move between the lines of a
multi-line draft, keeping the column; from the first line Up, and from the
last line Down, step through earlier prompts, restoring the draft at the end.

## Vim editing in conversations

Press **F7** or submit `/vim` to toggle Vim editing in the full-screen
conversation composer. Use `/vim on`, `/vim off`, or `/vim status` to set
or check it explicitly. The setting starts off in each new Jara window.

Vim editing starts in **Insert** mode. Press **Esc** to enter **Normal** mode.
Use `h`, `j`, `k`, and `l` to move within the draft, `w` and `b` to move by
word, and `0` and `$` to move to the start or end of a line. Use `x` to delete
a character, `D` to delete to the end of the line, or `dd` to delete a line.
Use `i` or `a` to insert before or after the cursor, `I` to insert at the
first nonblank character, or `A` to append at the end. Switch to Insert mode to type slash
commands. **Enter** still sends the draft and **Ctrl+C** interrupts the agent.

## History

Jara reads conversation summaries through Codex's documented app-server
`initialize`, `initialized` and paginated `thread/list` protocol, plus its own
record of conversations that ran on Claude Code or moved between providers. It
does not parse rollout JSONL or depend on SQLite table names. Loading has a
deadline; a failure shows **History unavailable** rather than an empty list.
The `working` label is displayed only when a provider reports an active turn.

Sources: [Codex app-server](https://learn.chatgpt.com/docs/app-server),
[Codex commands](https://learn.chatgpt.com/docs/developer-commands).

## Keyboard navigation

Up/Down (or Ctrl-P/Ctrl-N) move the selection; Page Up/Down and
Home/End jump. Right and Enter open the selected item, and in menus that
number their rows, `1`–`9` open the rows numbered on screen while no search is
active. Left, Escape and Backspace return to the parent menu. Typing letters
always searches, so there are no single-letter shortcuts such as `j`, `k`,
`q`, `n` or `r`, in the launcher too; `/` starts a search explicitly.
Backspace edits the search, and once it is empty, another Backspace returns.
Escape clears a search before it returns. These keys work with both standard
and application-mode terminal arrow sequences.

In the launcher, Tab or Right moves from the projects to the selected
project's rows, Left or Escape moves back, Enter on the first row starts a new
conversation and Ctrl-R (or F5) reloads. Escape on the projects leaves.

Ctrl-C (or Ctrl-D) closes the entire Jara interface, including through nested
menus and an SSH client menu. It never means Back. Jara restores terminal state
and exits with status 130.
