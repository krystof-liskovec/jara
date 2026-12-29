# Jara conversation interface

Every conversation opens in Jara's own interface, on whichever machine runs the
session; Codex and Claude Code are its providers. A window is one view of a
session, and a session can have several at once, for example your laptop and
your phone:

```sh
jara                     # on a client, in a project's folder: a new conversation
                         # there; Left goes on to the launcher. Elsewhere: the
                         # launcher, any workspace on any machine
jara open                # the current folder's workspace, its current conversation
jara new                 # a new conversation there
jara resume              # pick an earlier one
jara-cp connect          # the same launcher on the control plane, or from a
                         # phone over SSH
```

Each workspace runs one session, on the machine holding its lease (a worker,
or the client the workspace belongs to). Closing a window with `/quit` or
`/detach`, or losing the connection, leaves the session running; opening the
workspace again attaches to it. `/stop` ends the session. Its conversation
stays on the control plane either way, and the next session continues it,
on whichever machine runs the workspace then.

A window reconnects by itself when its connection drops, for example after a
network change or while the workspace moves to another machine. A divider in
the transcript marks the moment (`──── connection lost · 18:49 ────`), the
header's dot turns amber while it reconnects and red once an attempt failed,
and prompts typed meanwhile wait in the queue. The transcript stays on screen,
dimmed, until the resumed history replaces it; a divider then says
`reconnected` or, when the conversation now runs elsewhere, `moved to NAME`.
If the session was stopped on purpose, with `/stop` from another window, the
window exits instead.

Machines never sign in to Codex or Claude Code themselves: the control plane
holds the logins (`jara-cp auth`) and lends them to each session; see
[the design](design.md#credentials-mcp-and-git-identity). Codex continues to own the agent runtime,
sandbox, tools and saved conversations.

## Interactive terminal

Interactive terminals use a full-screen conversation view. A header row names
the workspace and where the conversation runs, `jara › jara   ● jellyfish ·
Codex · connected`; its dot shows the connection, and a tap on it opens the
menu of places. On short phone screens the dot and machine ride in the input
box's border instead. Below it the transcript fills the screen, with styled
user/agent/tool messages, an activity row, and a bordered composer above the
model and reasoning controls, which end with key hints where they fit. The workspace
path and current Git branch appear above the composer. The transcript scrolls
independently of your draft and reflows when the terminal is resized. Codex's
concise reasoning summaries update the activity row.
Subagent activity appears inline with a one-line preview of its task (shown once,
when it starts; the full prompt opens its view), lifecycle updates, and any status or result text the agent reports in the parent thread. While a
conversation has running subagents, a strip above the input box lists the main agent and each
subagent with its status (the latest four); a finished one leaves it after 30 seconds, and `/agents` lists all.
Ctrl+↓ and Ctrl+↑ switch the transcript to the next or previous agent there, tapping
a row shows that agent, and Esc returns to the main agent. A subagent's view
shows its own transcript (prompts, replies, commands with output, and file changes); statuses are rechecked
until each finishes. A subagent finishing while the main agent is idle wakes it (unless the agent continues
itself). Raw reasoning text is not shown. Plain output remains available for pipes and `TERM=dumb` terminals.

While a subagent is shown, what you type is sent to it, and slash commands still
apply to the conversation (start a message with `//` to send a literal slash).
A Codex subagent receives the message in its own thread, even while the main
agent is working. Claude Code cannot deliver a message straight to a subagent,
so Jara asks the main agent to forward it with its `SendMessage` tool. That
request appears in the main conversation and waits in the queue while the main
agent is busy.

Type `/` in the composer to open command suggestions. Filter by typing: letters
match in order anywhere in a command's name, best matches first (prefixes,
then runs of letters), and the input border counts the matches, such as `4/43`.
Navigate with the arrow keys, and accept a suggestion with Tab or Enter. Acceptance fills
the composer; it does not execute the command. Escape dismisses the dropdown.
`/model `, `/default `, `/fallback ` and `/resume ` offer contextual choices
from the most recently loaded `/models` and `/sessions` results. The completion
list and `/help` come from the same command table. `/help` or F1 opens a panel
over the transcript listing the commands and keys; typing filters it, Enter or
a tap puts the chosen command in the input box, and Esc, ✕ or a tap outside
closes it. Enter submits completed input; Shift+Enter,
Alt+Enter, or Ctrl+J inserts a newline. PageUp and PageDown scroll the
transcript, as does the mouse wheel, while the composer keeps its draft. A
window scrolled back holds still while output arrives, and a row above the
input box counts it: `↓ 12 new lines · End to follow`; End (with the cursor at
the input's end), Ctrl+End or a tap on the row follows again.

Ctrl+F or `/find TEXT` searches the transcript: the input box becomes the
search box, every match is highlighted, and the border shows which one is
current, counted from the newest (`2/7`). Enter or `n` goes to the next older
match, Shift+Enter or `N` to a newer one, and Esc leaves the search.
Because Jara captures the mouse wheel, hold Shift while dragging over history
to use the terminal's native text selection, then copy with its usual shortcut.

Submitting bare `/resume` opens a recent-session picker ordered newest first.
Use the arrow keys to choose a conversation, Enter to open it, or Escape to
return to the chat. `/resume ID` still opens a specific conversation directly.

`/models` and bare `/model` open an interactive model picker. Use F2 from any
prompt to open it directly. It lists the providers first, then the chosen
provider's models; Escape goes back to the providers. ←/→ set the reasoning
effort for the selected model, shown in the picker's last row (tap that row to
step through the levels), and Enter applies the model and the effort together.
A model without the level set gets its closest one. Claude's older versions are
behind "More models"; a search finds them directly. The list loads when the
window connects, so the controls name the model's version from the start, and
it is refreshed each time the picker opens. `/reasoning` and F3 open
the selected model's supported reasoning choices. Use the arrow keys and Enter
to choose, or Escape to close. As in Jara's other menus, typing searches the
picker's rows (Backspace edits the search, Escape clears it) and, while no
search is active, `1`–`9` choose the numbered rows. Shift+Up raises reasoning effort and Shift+Down lowers it.
Model and reasoning changes made during a turn apply to the next prompt Jara
starts, including queued prompts. The controls show the selection below the
composer. For Claude Code's default entry, the model control shows the concrete
model Claude Code reports once it starts.

`/default` opens the same picker, providers first, to set the default model for
new conversations on this machine; `/default ID` or `/default N` sets it directly. The default model
also picks the provider: with a Claude default, new conversations start on
Claude Code even when the configured agent is Codex. Only an explicit choice
(`--agent`) overrides it, and
only for the conversation the session opens with; `/new` afterwards follows the
default model. Jara
also saves the model in the agent's own configuration (`model` in Codex's
`config.toml`, or in Claude Code's `settings.json`).

`/fallback` picks a model in the same picker, typically from the other provider, that takes over
when the current one reaches its usage limit. `/crunch` and `/goalcrunch`
switch to it once instead of waiting for the reset, and wait only if the
fallback reaches its limit too. An ordinary turn that hits the limit is retried
once on the fallback. `/fallback off` turns it off. Both choices are stored on
the machine in `~/.local/share/jara/models.json`.
When Codex is working, an animated activity row shows the latest concise
progress summary when available; otherwise it reports whether Codex is thinking,
running a command, applying changes, or waiting for input. The row reads
`⠹ Pondering… (12s · ctrl+c to interrupt)`: a braille spinner like the
launcher's, the label under a sweeping shimmer with a per-turn verb, and muted
details for elapsed time, token progress, and how to interrupt.
`JARA_REDUCED_MOTION=1` keeps the row but stops the shimmer. Message headers show their timestamps when Codex
provides them.

Bracketed paste inserts multiline text without submitting it. The composer has
input history and Vim editing (Esc, then the usual motions). Text typed while an agent
is streaming remains a draft if submission is unavailable; control commands such
as `/cancel`, `/answer`, and `/approve` remain usable during a turn.

The theme follows the terminal background; `JARA_THEME=dark` or
`JARA_THEME=light` selects an explicit palette in the Jara environment.
`NO_COLOR` retains the layout with monochrome styling. Set
`JARA_CHAT_PLAIN=1` to use the line-oriented interface inside a terminal.

## Conversation controls

Messages, shell commands, the prompt queue, slash commands, approvals, and
cancellation are described in [conversation controls](conversation-controls.md).

## Agent activity and detached sessions

Each session reports whether a turn is running, waiting (for approval or an
answer), or idle; the launcher and the control plane use it. A machine is only
updated once its sessions are idle.

Approval requests show the request details and available file-change data.
In the full-screen view, Enter or `y` in an empty input box allows the oldest
approval and `n` denies it; in plain line mode, answer `y` or `n`.
In auto mode the agent's own reviewer decides approval requests first, and one
that reaches you is approved automatically after 3 minutes without an answer.
With auto mode off, only an explicit `/approve` grants approval. Structured non-secret questions
show numbered options and queue additional question sets. `/cancel` rejects
pending questions and interrupts the turn. Secret questions and unsupported
interactions such as MCP elicitation receive a protocol error instead of being
silently accepted. Turn failures are displayed with their
reported status. Unanswered protocol requests time out after 30 seconds;
streaming inference turns have no fixed timeout.

Explicit server rejections of a new turn, new conversation, or resume request
are displayed without closing the interface. A failed switch keeps the previous
loaded conversation selected. If no conversation has opened yet, use `/new` or
`/resume ID` before sending a prompt. Runtime disconnections and uncertain turn
submission timeouts still stop the interface; do not assume a timeout proves
that no work started.

`--model`, `--sandbox`, `--ask-for-approval`, `--search`, `-c`/`--config`,
`--enable`, and `--disable` arguments are translated or forwarded to app-server.
`--dangerously-bypass-approvals-and-sandbox` (alias `--yolo`) selects
`sandbox_mode="danger-full-access"` and `approval_policy="never"`, preserving
the flag's meaning for a machine's defaults and invocation arguments.
Other Codex arguments produce an error before a session starts. A machine's
defaults come from `JARA_CODEX_ARGS` and `JARA_CLAUDE_ARGS`, JSON arrays.

## Preview limitations

The plain fallback uses a line-oriented composer. The interactive view styles
common Markdown headings, lists, and fenced code blocks; it does not render
HTML or offer secret question entry.

The app-server protocol is experimental. Keep Codex pinned when relying on this
preview. Offline subprocess tests cover handshake, streamed replies, approval
rejection, interruption, resumption, and shutdown without using account tokens
or making model calls.

Additional offline checks cover multiline submission, draft limits and discard,
status/help during active turns, approval scope visibility, and early input
during initialization. Question tests cover explicit multi-question replies,
queued request IDs, cancellation, secret rejection, and Unicode wrapping at
40 columns. History tests cover folder filtering, bounded search, incomplete
results, and numbered choices. A subprocess regression verifies continued use
after a rejected resume.

A 40×20 PTY subprocess test exercises canonical terminal input, a burst-pasted
multiline draft, streamed replies, numbered questions, explicit approvals,
Ctrl-C interruption, and exit. The installed Codex 0.166.0 metadata smoke test
passes initialization, exact-folder history filtering, and model metadata:

```sh
JARA_REAL_CODEX_TEST=1 go test ./internal/jara \
  -run '^TestInstalledCodexAppServerMetadataSmoke$' -count=1 -timeout=40s
```

It starts no inference turns and prints no account or conversation data. A
second, opt-in test drives the installed, logged-in Claude Code through the
agent router: a reply, model and context reporting, an image, `/btw`,
`/compact`, and `/rewind`. It sends a few short prompts to Claude Haiku:

```sh
JARA_REAL_CLAUDE_TEST=1 go test ./internal/jara \
  -run '^TestInstalledClaudeCodeThroughTheRouter$' -count=1 -timeout=10m
```
 These
checks cover terminal behavior and protocol metadata; physical phone apps and
live inference remain outside their verified scope.

Reference: [Codex app-server](https://learn.chatgpt.com/docs/app-server).

## Changes pane and motion

When the terminal is at least 120 columns wide and 18 rows tall, file changes
appear in a pane to the right of the conversation, newest edit first. On
smaller terminals, such as phones, the pane never opens by itself, because
it would squeeze the conversation. **F4** or `/diff` shows it over the whole
screen instead: PgUp/PgDn and the mouse wheel scroll it, and **✕**, Esc,
**F4** or `/diff` closes it. Typing closes it and goes to the input box.

- In a Git workspace the pane shows the **uncommitted** changes: tracked files
  against `HEAD`, staged or not, plus untracked files, most recently modified
  first. It refreshes when a conversation opens, after each turn and file edit,
  after `!` commands, on `/diff`, and every 10 seconds while it is on screen,
  so a commit empties it and edits made outside the agent appear too. Very
  large change sets show the 100 newest files. Outside Git, the pane lists
  the edits the agent made in this conversation, as reported by the agent.
- Each file shows its path and `+added −removed` counts, then its hunks with
  tinted additions and deletions. Code is syntax-highlighted by the file's
  language, using GitHub's light or dark colors to match the terminal.
- On wide terminals the pane opens automatically once there is enough to
  show: two changed files, or one with at least ten rows of diff. A smaller
  change shows as a badge at the end of the controls row, `Changes · 1 file ·
  +1 −1 (F4)`, which a tap or F4 opens. The pane's **✕** button, **F4**, or `/diff` hides it; it stays hidden until
  F4 or `/diff` shows it again. **Alt+PgUp/PgDn** (or **F5/F6**) scrolls it.
- **[ ask ]** starts a question about the changes: it fills the input box with
  "About your changes to …:" naming the changed files, so you type the
  question and press Enter. Text already in the input box is kept.
- History loaded with `/resume` fills the agent's edits without animation.

Code blocks in the transcript are highlighted the same way: by the fence
language (```` ```go ````) or, for file-change diffs, by the changed file.
Highlighting is per line, so a string or comment spanning lines may be
colored as code after its first line.

While a turn runs, a highlight sweeps across the activity label. New changes wipe into the pane from the top, and the newest file
briefly glows. The welcome mark twinkles. Only changed rows are redrawn, and
idle sessions without visible animation do not redraw. Over SSH and in a
worker's shell, streaming replies redraw at most about 15 times a second;
typing, scrolling and resizing still show at once. While a stalled link takes
no output, keys such as Ctrl+C still work; once it recovers, the screen jumps
to the current state. Set
`JARA_REDUCED_MOTION=1` to turn all animation off; `NO_COLOR` also disables
it.

## Codex and Claude in one conversation

The conversation UI runs on Jara's agent router (`jara _agent-server`). It
speaks the app-server protocol to the UI:

- Codex conversations are proxied to `codex app-server`.
- Claude Code conversations are served by driving `claude` in stream-json
  mode.

Start a conversation on Claude Code by choosing a Claude model, or switch at
any time:

- `/model` (F2) lists Codex models followed by Claude Code entries
  (`claude/opus`, `claude/sonnet`, `claude/haiku`, `claude/fable`), named
  with the version the installed Claude Code runs for each, such as "Claude
  Opus 5.6". The older versions it offers your account are under "More
  models", such as `claude/claude-opus-5-5`; one it does not list is chosen by
  ID. Claude Code learns them as its sessions run, so a new machine may list
  only the current ones at first. F3 offers Claude's effort levels, `low` to `max`. A new Claude conversation always
  names its model: the `/default` model, else the `model` in Claude Code's
  `settings.json`, else Claude Opus.
- Picking another model from the same agent changes the model for the next
  turn. A Claude model change uses Claude Code's runtime model switch. An
  effort change restarts Claude Code on the same session.
- Picking the other agent's model moves the conversation to that agent. The UI
  keeps the same conversation ID. The receiving agent gets a briefing with the
  earlier exchange (messages and edited files); the working tree already holds
  every change. Switching back to an agent that worked on the conversation
  before resumes its own session, with its full earlier context, and briefs it
  only on the turns it missed.
- A reasoning effort the new model lacks becomes its closest level (Codex's
  `minimal` becomes Claude's `low`; Claude's `max` becomes Codex's `xhigh`).

The briefing replays each earlier turn: messages, commands run with their
exit status and last output line, plans, edited files, and the active goal.
Hidden context (internal reasoning, tool call details) does not carry over,
because the agents' histories are not interchangeable. An active goal moves
with the conversation: Codex pursues it natively, and the router pursues it
for Claude Code.

For Claude Code turns:

- Replies stream as usual. Shell commands, file edits, and other tools appear
  as tool items. Edits show real diffs from Claude's structured patches,
  including in the changes pane.
- Claude Code's multiple-choice questions, including multi-select ones,
  arrive as ordinary questions, and your own text is always accepted.
- Claude Code runs in its `auto` permission mode unless `/auto off` is set;
  any remaining tool permissions arrive as ordinary approvals: `/approve` or `/deny`.
- Ctrl+C interrupts the turn, and `/plan` switches Claude Code to plan mode.
- Task/Agent subagents are viewable like Codex ones (whole replies, Claude Code 2.1.275+; kept while the
  session runs). When a background subagent finishes after the main agent's turn ended, the main agent
  continues with its result: Claude Code's own follow-up is shown as a turn, and if none starts within a
  few seconds Jara tells the main agent itself. Subagents not on screen are rechecked while they run.
- Claude Code does not expose thinking text in stream-json mode, even with
  `showThinkingSummaries`. The activity line instead shows live progress such
  as *Thinking · ~330 tokens*.
- `/goal` works as with Codex. Each turn carries the objective, and after each
  turn the router starts another until one of these happens:
  - Claude ends a reply with `GOAL COMPLETE: …` or `GOAL BLOCKED: …`;
  - the token budget is reached;
  - you interrupt (the goal is paused);
  - 50 automatic turns have run.

  Time and tokens are tracked as for Codex goals. A message you send while an
  automatic turn runs is queued and goes before the next continuation.
- `JARA_CLAUDE_ARGS` on a machine, a JSON array, is passed to every Claude
  Code process its sessions start.

Conversations that involved Claude Code are kept under
`~/.local/share/jara/agent-threads/`. They appear in `/resume` and in the
launcher, labeled with their current agent (*(switched)* marks mixed ones), and
each conversation is listed once. A resumed conversation continues on the agent
that ran its last segment, and its history labels every reply with the agent
that wrote it.
