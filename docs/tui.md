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
│                           │  + New Codex conversation              │
│ MORE                      │    Asks where to run it                │
│  ⇄ Devices                │  ○ Fix sync lockout     desktop        │
│  ↻ All Codex conversations│    Codex · working · recent            │
│  ✦ Diagnostics            │  ○ Idle file watcher                   │
╰─ ↑↓ move  ⏎ open  n new  type search  r refresh  esc quit ─────────╯
```

The sidebar lists projects, each with where its agent runs now: a device
(`desktop`, green, orange while a turn runs; `⏾` when it went offline), this
host (`host`, blue), or nothing. Below them are Devices, Other hosts, Codex's
own history picker, Terminals and Diagnostics. The right pane shows the
selected project: where it runs, its branch and origin, a new-conversation row
per installed agent, and its conversations, newest first. Conversations a
device checkpointed here are listed too, even when this host never ran them;
the one a machine has open carries that machine's name.

Starting a new conversation (Enter on its row, or `n`) asks where to run it
when there is a choice, in the Jara interface:

- **The device running the workspace** — it starts there and you follow it
  from here, as with any conversation a device runs.
- **This host** — the device hands the workspace over first, as `/remote`
  would, and does not take it back by itself. When a turn is running there,
  the launcher waits for it to end (Esc stops waiting; the device still hands
  over after its turn), then opens the new conversation here.
- **Another linked device with the folder** (`jara device allow`) — it claims
  the workspace and starts the session there.

On a phone-width terminal the launcher shows one pane at a time: Enter opens a
project, Esc returns to the list.

## GitLab and Gitea repositories

Choose **Browse repositories** in `jara menu` to select a configured remote and
provider, then search repositories available to its GitLab or Gitea token. Add a
token with `jara auth gitlab` or `jara auth gitea`; the matching provider CLI must
be installed on the remote. Selecting a repository clones it on that remote and
opens Codex in the new workspace. `jara clone REPOSITORY_URL` does the same for
an HTTPS or standard SSH URL, with `--remote NAME` to choose the Jara host.

## Projects and conversations

The SSH entry point and `jara sessions` open Projects. Jara combines registered
workspaces with saved Codex conversation directories. Conversations inside a
registered workspace's subdirectories belong to that project. Project names use
the repository name; owner and host remain visible in the secondary line to
distinguish repositories with the same name. Projects sort by the most recently
updated conversation. Empty registered projects remain available for new chats.

Projects reloads history, terminal counts and where each project runs when you
return to the list. Press `r` in the launcher (or choose **Refresh projects** in
the plain menus) to fetch chats created elsewhere while it was open.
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
The secondary line contains the agent, age and any matched live terminal count.
A reported active Codex status appears as `working`. Selecting a conversation
with one live terminal reattaches immediately; multiple live terminals open a
chooser. Otherwise Jara resumes that specific saved conversation.

Registered workspaces resume in managed tmux terminals. Conversations outside
registered workspaces resume directly in the SSH terminal using their saved
working directory. These direct processes do not have tmux's disconnect survival.

`New conversation` starts Codex in a registered workspace. `Project terminals`
shows its terminal processes, while the root `Terminals` action includes all
terminals on Jara's socket. Terminal records are not conversation history.
`All Codex conversations` provides Codex's native picker as a fallback.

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

## History and terminal identity

Jara reads conversation summaries through Codex's documented app-server
`initialize`, `initialized` and paginated `thread/list` protocol. It does not parse
rollout JSONL or depend on SQLite table names. Loading has a deadline, and the
native picker remains available if history loading fails.

Conversation providers own listing and resume commands. Summaries carry an agent
label independently of tmux metadata, allowing future CLIs to share project lists.
Codex is the only provider currently implemented.

Conversations resumed by this browser record their ID in the managed terminal.
Older terminals can be linked through explicit resume command arguments or a
child process's `CODEX_THREAD_ID`. Ambiguous IDs and shared working directories
are never treated as proof of identity. Unmatched terminals remain accessible
through terminal management. A live count describes matched terminal processes;
it does not imply the model is currently generating a response. The `working`
label is displayed only when Codex reports an active thread.

Sources: [Codex app-server](https://learn.chatgpt.com/docs/app-server),
[Codex commands](https://learn.chatgpt.com/docs/developer-commands).

## Keyboard navigation

Up/Down (or `j`/`k`, Ctrl-P/Ctrl-N) move the selection; Page Up/Down and
Home/End jump. Right and Enter open the selected item, and `1`–`9` open the
rows numbered on screen. Left, Escape, `q` and Backspace return to the parent
menu. Typing any other text searches; `/` starts a search explicitly.
Backspace edits the search, and once it is empty, another Backspace returns.
Escape clears a search before it returns. These keys work with both standard
and application-mode terminal arrow sequences.

In the launcher, Tab or Right moves from the projects to the selected
project's rows, Left or Escape moves back, `n` starts a new conversation and
`r` reloads. Escape on the projects leaves.

Ctrl-C (or Ctrl-D) closes the entire Jara interface, including through nested
menus and an SSH client menu. It never means Back. Jara restores terminal state
and exits with status 130. Inside an attached agent terminal, that agent
handles its own keys.
