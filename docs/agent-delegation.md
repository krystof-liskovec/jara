# Agent delegation

An agent in a Jara session can hand work to Codex or Claude Code, the other
agent or another instance of itself. Jara provides this through its own MCP
server, which every session gives its agents. It works the same in both
directions and needs no setup.

## How it is provided

When a session starts, Jara adds its server, named `jara`, to the MCP
servers the control plane defines (`jara-cp mcp`). A server the control plane
defines under the same name takes its place. `JARA_DELEGATION=off` in a
machine's environment leaves it out of that machine's sessions.

Nothing is written to the agents' own configuration (`~/.codex/config.toml`,
`~/.claude.json`): Codex gets the server as `-c mcp_servers.jara.*` options,
with a tool timeout of an hour, and Claude Code in the session's
`--mcp-config` file. Codex passes MCP servers only a few of its own
environment variables, so Jara lists the ones its server needs in the
server's definition: where the machine keeps its data and lends logins, the
session's workspace, the Git identity and credential helper, and the task an
agent runs in.

## Tools

| Tool | Purpose |
| --- | --- |
| `delegate_task` | Start `claude` or `codex` with a self-contained prompt. Returns the result, or a task ID if the task is still running. |
| `task_status` | Wait for a task and report its status, worktree changes, and result. |
| `continue_task` | Send a follow-up prompt to a finished task's conversation. |
| `list_tasks` | Recent tasks in this workspace. |
| `merge_task` | Commit a worktree task's changes on its branch and merge it into the caller's checkout. |
| `cancel_task` | Stop a running task. |
| `land` | Get the session's checkout onto the main branch, as `/land` does ([below](#landing)). |
| `workspace_status` | The other workspaces of the repository, what changed there, and which of those files changed here too. |
| `bring` | Merge another workspace's changes into the session's checkout, as `/bring` does ([below](#other-workspaces)). |
| `continue_later` | Set a follow-up prompt for the agent itself, minutes from now ([below](#follow-ups)). |

`delegate_task` options:

- `isolation`:
  - `worktree` (default in Git repositories): the task gets branch
    `jara/<task-id>` and its own checkout under
    `~/.local/share/jara/worktrees`, created from the caller's `HEAD`.
    Uncommitted caller changes are not visible to it. Bring results back with
    `merge_task`, which leaves any conflicts in place for the caller to
    resolve.
  - `shared`: the task works directly in the caller's checkout.
- `permission`: a delegated run has nobody to ask, so it answers the agent's
  approval requests from the level chosen up front, and gives Codex the
  matching sandbox:

  | Level | Approvals | Codex sandbox |
  | --- | --- | --- |
  | `read-only` | none | `read-only` |
  | `edit` (default) | file changes; commands that need approval are refused | `workspace-write` |
  | `full` | all | `danger-full-access` |

  Questions the agent asks are refused: it works from its brief.
- `model`, `cwd`, and `wait_seconds`: the default wait is 45 seconds and the
  maximum 3000. Longer work returns a task ID to poll with `task_status`.

## Landing

`land` takes a commit `message` and does what `/land` does
([conversation controls](conversation-controls.md)): it catches up with
origin's default branch, runs the tests, commits what it tested and pushes.
The session does the work, not the agent's tool server, so Git and the tests
have the session's environment. A conflict or a failing test comes back to
the agent as the tool's result, with nothing pushed, to fix and call again.

The tool tells agents to land only when the user wants the work on the main
branch, but Jara asks no approval of its own: only the agent's approval mode
(`/auto`) may. Jara holds the tool to less than `/land`:

- the tests always run, and it lands only on the default branch, from that
  branch or a `jara/…` one;
- a delegated task has no `land`: its work comes back with `merge_task`;
- `/land agents off` turns it off for the workspace on this machine, `/land
  agents on` back on, and `/land agents` says which it is. That stops the
  tool, not an agent running `git push` in a shell it is allowed to use.

## Other workspaces

`workspace_status` and `bring` let the agent take up work the user has in
another workspace of the repository, such as its clone on the laptop. Both
use the other's latest checkpoint, so its machine may be off; the answer says
how old that is and whether an agent is working there. Files changed on both
sides are told from this checkout as it is now.

`bring` changes files only, never commits, and leaves conflict markers for
the agent to resolve. It does not run beside a landing, or while a delegated
task edits the same checkout. The other workspace is only read.

The session asks through its machine (`siblings.list`, `siblings.changes`),
and the control plane answers a machine only for a workspace it runs. A
worker running one workspace can so read the uncommitted work in the others
of that repository. Delegated tasks have neither tool.

## Follow-ups

With `continue_later` the agent sets itself a follow-up, such as checking a
deploy in 20 minutes, and ends its turn instead of sleeping. It is a
scheduled prompt like those of `/schedule`: it runs when the conversation is
idle, also after you disconnect, and keeps the session running until then.
The prompt says that the agent set it and you did not write it.

- It runs 1 minute to 24 hours later, and one waits per conversation: a new
  one replaces it.
- After 10 in a row the agent has to stop. A message from you, also a queued
  or scheduled one, starts the count anew.
- `/schedule` lists it as the agent's, where Delete cancels it. `/schedule
  agents off` turns the tool off for the workspace on this machine and
  cancels what waits; `/schedule agents on` turns it back on.
- Delegated tasks do not have it.

## How a task runs

Each run is a process of its own (`jara _delegate-run`) on the machine that
runs the session. It drives the agent through Jara's agent router, the way
the session does, so it runs on the logins the control plane lends: no
machine signs in to Codex or Claude Code. It outlives the agent that started
it, and `task_status` reports it failed if it ends without a result, for
example after the machine restarted.

Task state, prompts, logs and results are kept under
`~/.local/share/jara/tasks/<task-id>/`; `task_status` names the log.

## Limits

The server refuses new tasks when one of these limits is reached:

- `JARA_MAX_DELEGATED_TASKS` running tasks on the machine (default 4).
- A nesting depth above `JARA_MAX_DELEGATION_DEPTH` (default 2: an agent you
  started may delegate, and its delegate may delegate once more). A
  delegated run tells its agent's server which task it runs in, so depth is
  counted from there.

Tasks belong to the machine that runs them. A task does not move with its
workspace: when the workspace moves to another machine, its running tasks
stop with the session there, and the new machine does not list them. Its
worktree branch stays in the workspace's repository on that machine until it
is merged, and checkpoints carry only the caller's checkout.

## Switching providers

To continue a conversation on the other provider, switch with `/model` (F2)
inside it; the conversation keeps its history, and the repository carries the
work. Delegation is for running a separate task on the other provider in
parallel.
