# Jara conversation controls

These are the controls of the [conversation interface](conversation-interface.md).

Enter one line of text to send a message. Replies and command output stream into
the terminal. `/help` lists the controls:

- Prefix a line with `!` (for example, `!git status`) to run a shell command in
  the workspace and show its output in the conversation.

While a turn is running, type a follow-up and press Tab to queue it. Jara sends
queued prompts one at a time after the current turn. Use `/queue` to inspect the
queue, which is also shown above the composer. Use `/queue edit N` to load a
queued prompt into the composer, then press Enter to save the edit or Escape to
cancel it, and `/queue clear` removes queued prompts for this conversation. In a
persistent session the session keeps the queue: queued prompts run one at a time
whenever the conversation is idle, also after the window closes, every attached
window shows them, and they move with the conversation to another machine.
Prompts typed while a window reconnects wait in that window until it is back.

- `/compose` starts a multiline message; `/send` submits it and `/discard`
  clears it. Blank lines and indentation are preserved. `/help`, `/status`,
  and `/quit`, `/detach`, `/stop` remain available while composing. Start a literal slash line
  with `//` (for example, `//path` sends `/path`).
- `/new` starts another saved conversation in the same terminal.
- `/sessions [query]` lists recent saved conversations in the current folder.
  Search matches names, previews, and IDs. Results load asynchronously, show
  at most eight choices, and report when the search is incomplete.
- `/resume` opens the recent sessions for the current working directory;
  `/resume ID` resumes a specific conversation, and `/resume N` opens a numbered
  result from the last `/sessions` list.
- `/status` shows the connection, conversation, turn state and pending approvals,
  including while a turn is running. A live terminal alone does not mean the
  agent is working. On a session it also shows the latency, measured when you
  run it: the round trip from the window to the session and back, this
  device's link to the control plane (on a client; a phone window runs on the
  control plane's host), and the control plane's link to the machine running
  the session, e.g. `Latency: 61 ms round trip · this device ↔ control plane
  28 ms · control plane ↔ jellyfish 31 ms`. It waits up to 3 seconds for them.
- `/usage` shows the usage limits of the Codex and Claude Code logins the
  control plane lends, like `jara cp usage` on its host. Codex's are read live;
  Claude Code reports usage only during a turn, so its newest report from any
  session is shown with its age.
- `/goal <objective>` sets a durable goal for this conversation. Bare `/goal`
  shows its status and usage; `/goal pause`, `/goal resume`, and `/goal clear`
  manage its lifecycle. `/goal edit <objective>` replaces the objective.
  Goals are stored per conversation and may continue automatically between
  turns. If Goals are disabled, set `goals = true` under `[features]` in Codex's
  `config.toml` and restart Codex.
- `/plan` switches this conversation to Codex Plan mode for current and future
  turns. `/plan PROMPT` enables the mode and starts planning that prompt;
  `/plan off` returns to Default mode, and `/plan status` reports the mode.
- `/auto` (on by default) lets an automatic reviewer approve or deny agent
  actions instead of asking you: Codex routes approval requests to its
  `auto_review` reviewer, and Claude Code runs in its `auto` permission mode.
  `/auto off` returns to asking you, and `/auto status` reports the mode.
  Shift+Tab (or tapping the control) toggles it too; the controls under the
  input show `⏵⏵ Auto mode on` or `◇ Auto mode off` (just `⏵⏵` or `◇` on
  narrow or short screens, where the context meter and host give way and the
  model's name is shortened first so the control stays on screen). The choice applies from
  the next turn and resets to on when Jara reopens. In auto mode, an approval
  the reviewer still passes to you is allowed automatically after 3 minutes
  without an answer, so an unattended session does not stay stuck; the
  approval row counts down (`Auto-allow in 2:59`). Answering, or turning auto
  mode off, stops the countdown. The countdown runs only while a Jara client
  is attached, and restarts when one reattaches.
- `/agents` lists the conversation's subagents; `/agents N` shows subagent N
  and `/agents main` returns to the main agent. In the full-screen view
  Ctrl+↓ shows the next agent and Ctrl+↑ the previous one; Escape returns to
  the main agent.
- `/btw QUESTION` asks a quick side question about the conversation, even
  while a turn is running. The answer appears in a "By the way" message and is
  not added to the conversation. Codex answers in an ephemeral, read-only fork
  of the thread; Claude Code answers in a forked, unsaved session without tools.
  A completed Plan item is shown in chat.
- `/review [codex|claude] [FOCUS]` asks the agent not running the
  conversation (or the one named) for a second opinion on the workspace's
  uncommitted changes, tracked and untracked; with none, on the commits the
  branch has that its upstream does not. Uncommitted changes are the default
  because that is where an agent's work usually is. Like `/btw` it runs beside
  the conversation and stays out of its context: Codex reviews in an
  ephemeral read-only thread, Claude Code in an unsaved session that may only
  read files (Read, Grep, Glob). The prompt asks for correctness bugs first,
  then risks, as short `path:line` findings; diffs over 96 KiB are cut at a
  file boundary and the rest named for the reviewer to read itself. The
  findings show as a "Review by …" block; `/review send` hands them to the
  conversation's agent to check and fix. A reviewer that is not installed on
  the machine is named, and the review times out after 10 minutes.
- The agent's task list (Codex's plan updates; Claude Code's TodoWrite list,
  which the router reports the same way) is pinned above the input while a
  turn runs and for 20 seconds after: every step with ✓, ◐ or ☐ on a large
  screen, one row (`◐ 2/5 · Run the tests`) on a phone. Tapping it, Ctrl+T or
  `/tasks` opens or closes it.
- The controls bar shows how much of the model's context window is left once
  the agent reports usage (`◔ Context 72% left`; `/status` shows the token
  counts). `/compact` compacts the context now: Codex runs its compaction, and
  Claude Code runs its own `/compact`; progress shows in the chat and activity
  label. A conversation using half its context window is compacted after it
  idles (Codex 25m, Claude Code 55m), before the prompt cache expires, even
  while detached; `/compact idle DURATION` sets the current agent's delay and
  `/compact idle off` disables it. `/clear` starts a new conversation.
- `/context` shows what fills the context window as far as the agent reports
  it: the tokens used of the window, and for the latest model call the prompt
  (with the share reused from the prompt cache) and the answer (with its
  reasoning tokens for Codex; Claude Code does not report those apart). Codex
  also reports the conversation's totals. Neither agent reports how the prompt
  splits into system prompt, tools, files and messages, and `/context` says
  so. From 70% used it suggests `/compact`.
- `/compare PROMPT` (or `/race`) runs one prompt with Codex and with Claude
  Code side by side. The control plane makes two worktrees of this workspace
  from its latest checkpoint (`NAME-2`, `NAME-3`, as the launcher's "New
  conversation in a new worktree" does), starts them where it places
  worktrees, and opens a conversation in each with the prompt on that agent's
  default model. They appear in the launcher (`/menu`) like any workspace.
  `/compare status` shows whether each is still working and what it changed
  since it was made. `/compare pick A|B` asks first, then
  `/compare pick A yes` brings the chosen worktree's changes, committed or
  not, into this workspace as uncommitted changes (`git apply`, three-way
  when needed), and stops and deletes the other worktree. The chosen one
  stays until you delete it. Its branch is not merged: the worktrees share
  history only through the control plane's mirror, not this checkout, and
  agents mostly leave their work uncommitted, so a patch carries it where a
  merge would not. `/compare forget` drops a run. It needs a window opened
  through the control plane (the launcher, or `jara` on a client).
- `/rewind` opens a list of this conversation's prompts (`/rewind N` picks one
  directly). The agent forgets the chosen prompt and everything after it, the
  transcript reloads, and the prompt returns to the input box to edit and send.
  A conversation that only ran on Codex is reverted natively with Codex's
  `thread/revert`; any other conversation continues in a fresh session briefed
  on the remaining turns. Files in the working tree are not rolled back.
- `@` lists the workspace's files; `@folder/` lists that folder (dotfiles after `.`), other text adds fuzzy
  search. Enter or Tab inserts `@path`; a folder inserts `@folder/` and lists it.
- Images join a prompt as `[Image #N]` placeholders: paste or drop an image
  file's path, press Ctrl+V with an image on the clipboard (`wl-paste`,
  `xclip`, or `pngpaste` on the machine running the interface), or use
  `/image PATH`. PNG, JPEG, GIF, and WebP images up to 5 MB are read where the
  interface runs and sent with the prompt to either provider.
- Prompt files in `~/.codex/prompts`, `~/.claude/commands`, and the project's
  `.claude/commands` work as custom slash commands with either provider
  (subfolders become `/folder:name`). Jara fills in `$ARGUMENTS` and `$1`…`$9`
  and appends arguments a prompt does not reference. Built-in commands win
  over custom ones with the same name.
- When a turn that ran for 15 seconds or more ends, or an approval or question
  waits for you, Jara rings the terminal bell and sends a desktop notification
  (OSC 9, passed through tmux when its `allow-passthrough` is on). The bell
  also flags the tmux window. `/alerts off` silences this for the session.
- On phones the layout shrinks its chrome, controls become tap targets, `y`/`n`
  answer approvals, `\` before Enter adds a newline, and `/notify URL` sends
  push notifications. A phone reaches the launcher by SSH to the control plane
  with a phone key (`jara cp keys add`).
- Dragging with the mouse selects text, shown in reverse video, and releasing
  copies it to the clipboard ("Copied N characters" shows briefly). It goes
  through OSC 52, so it reaches the clipboard of the machine the terminal runs
  on, over SSH too; most terminals allow it, and inside tmux it needs
  `set -g set-clipboard on`. On a desktop Jara also copies with `wl-copy` or
  `xclip` when they are installed. A click released where it was pressed is a
  tap. Shift+drag (Option on macOS) still uses the terminal's own selection.
- `/copy` copies the agent's last answer, as it wrote it in Markdown, the same
  way; `/copy code` copies its last code block and `/copy code N` the Nth.
- `/diff` shows or hides the changes pane. In plain output, which has no
  pane, it lists the uncommitted changes (or, outside Git, the conversation's
  file changes, oldest first).
  `/export [PATH]` saves the conversation as
  Markdown, by default as `jara-conversation-DATE-TIME.md` in the workspace.
- `/crunch PROMPT` works on the task until it is complete, then stops. If the
  agent stops because usage is exhausted, Jara waits for the reported
  rate-limit reset and continues from the saved conversation. `/goalcrunch
  OBJECTIVE` sets a goal and continues it until the goal is marked complete,
  including across usage-limit resets. Both commands stop when their task is
  complete. Use `/crunch status` or `/crunch stop` to inspect or stop the active
  task. Crunch tasks require a persistent Jara session and usage-window data.
  Both commands work with both agents:
  - Codex reports its ChatGPT windows.
  - For Claude Code, the agent router reports the five-hour and weekly windows
    from Claude's rate-limit events, so crunch waits for the right reset.
  - `/goalcrunch` drives a Claude goal itself; the router's automatic goal
    continuation stands down while it does.
- `/schedule in DURATION PROMPT` or `/schedule at RFC3339 PROMPT` schedules a
  one-time prompt for this conversation. Use `/schedule list` to review jobs and
  `/schedule cancel ID` to cancel a pending one. Scheduled prompts run when the
  conversation is idle, including after you disconnect. Scheduling requires a
  persistent Jara session.
- `/models` loads the runtime's model catalog without interrupting a turn.
  `/model N` selects a listed model, and `/model ID` selects an explicit model.
  `/reasoning` lists effort values supported by the selected model, while
  `/reasoning EFFORT` selects one directly. F2 and F3 open the interactive
  model and reasoning pickers, and Shift+↑ raises the reasoning effort while
  Shift+↓ lowers it. These selections apply to this and subsequent
  turns in this conversation; they do not change account-wide defaults.
- `/cancel` or Ctrl-C interrupts a running turn. So does Escape when nothing
  is open to close and Vim editing is off (with Vim on, Escape enters Normal
  mode). Ctrl-C while idle stops the session. `/quit` stops an idle session but leaves an active agent running;
  `/detach` leaves it running whether it is active or idle. `/stop` always ends it.
- `/approve` approves the oldest pending command or file approval once.
- `/deny` rejects that approval; the agent can continue.
- `/answer Q VALUE` answers question `Q` of the current set with an option
  number, comma-separated numbers for a multi-select question (`/answer 1 1,3`)
  or, when offered, free text. Nothing is sent until every question in the
  request has an explicit answer. In the full-screen view the menu above the
  input box answers the current question: ↑↓ choose, Enter selects, and in a
  multi-select question Enter or Space checks and Submit sends. Text typed and
  sent with Enter is your own answer, added to any checked options. `n` in an
  empty input box, once you chose an option with the keys, starts a note sent
  with that option instead (Claude Code gets it as the note). Escape stops it.
  A prompt already in the input box when the question appears is not an
  answer: Enter (or tapping an option) chooses the highlighted option and the
  prompt stays in the box, unsent. Highlight "Type your own answer", or clear
  the box and type, to answer with text instead.
- `/quit` closes the window. The session keeps running, as with `/detach`. Use
  `/stop` to end the session; its conversation stays on the control plane.
- `/detach` closes the window and leaves the session running. Open the
  workspace again, or pick it in the launcher, to attach.
- `/menu`, or Left on an empty input box, goes back to the launcher the
  conversation was opened from (`jara` on a client, in a project's folder or
  not, or `jara cp connect` on the control plane), leaving the session running
  as `/detach` does. In a window opened another way (`jara open`, `jara new`),
  Left opens the recent sessions instead.

Use `/help` to discover commands without leaving the conversation. Commands are
written on separate lines so they remain readable in narrow SSH terminals.
For a phone SSH client, paste or type directly into the composer, then press
Enter to send. Outside compose mode, unknown slash commands display help
guidance instead of sending an accidental prompt.
