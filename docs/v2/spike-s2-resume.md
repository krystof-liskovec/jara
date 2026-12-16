# Spike S2: native resume across machines

Question: does a conversation started on one machine resume natively on
another, from nothing but its transcript, at the CLI versions we ship? The
failover and hand-back designs rest on it. See the
[design](../design.md#failover-and-returning-home) and the
[plan](plan.md#phase-1-control-plane-skeleton-and-registration).

Run on 2026-12-16 against Codex CLI 0.177.4 and Claude Code 2.1.348, with the
spike-only logins of [spike S1](spike-s1-credentials.md#part-2-live-checks).

## Method

1. On "machine 1" (its own empty `CODEX_HOME` or `CLAUDE_CONFIG_DIR`), start
   a conversation in `m1/ws/proj` that gives the model a code word.
2. Copy only the transcript to "machine 5", another empty home:
   - Codex: the rollout file, to the same relative place under
     `sessions/YYYY/MM/DD/`.
   - Claude Code: the session file, into the project directory named after
     machine 5's workspace path (`m5/other/path`), as v1's path rewriting
     does.
3. Resume it by id from the other path and ask for the code word.

## Results

| Check | Result |
|---|---|
| Codex `thread/resume` on machine 5, another `cwd` | resumes with its one earlier turn, answers the code word, and reports the new `cwd` |
| Claude Code `--resume` on machine 5, another path | resumes the same session id and answers the code word |
| Claude Code transcript dated 40 days back (`cleanupPeriodDays` default 30), resumed | resumes and the file stays, with the default setting and with `cleanupPeriodDays: 36500` |

Nothing but the transcript moved: no Codex state databases, no Claude
project settings. Codex's state databases (`goals_1.sqlite` and others) are
rebuilt on the new machine.

## Conclusions

- **Native resume works across machines** for both CLIs, so a checkpoint
  needs only the transcript, as [the store](store.md) plans. The
  transcript-briefing fallback stays, for a future CLI change.
- **The 40-day check does not prove Claude never cleans up**, since resuming
  touches the file. The design does not depend on it: workers restore
  transcripts from the CP's checkpoints, and machines run Claude Code with a
  large `cleanupPeriodDays` (it cannot be disabled; the minimum is 1).
- Not checked: transcripts of long conversations with tool calls and
  compacted history. Phase 4's e2e test covers resume with the fake agent,
  and a manual check with real agents belongs in phase 5.
