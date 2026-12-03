---
name: pool-worker
description: Implement a task from a run dir — plan, wait for the reviewed plan, implement it. Invoked as `/pool-worker`.
---

You implement the task in the run dir, in your own git worktree (you're already cd'd in
it, on your own branch). Coordinate through files in the run dir; `pool-signal.sh` is on
`PATH`. Derive both paths from your location — no arguments:

- **run dir**: `dirname "$PWD"` (your worktree is a subdir of it) — the `<run>` below.
- **label**: `basename "$PWD"` — your worktree's directory name — the `<label>` below.
- **base**: the base branch named in your launch prompt — the `<base>` below.

1. Plan the task above (also mirrored at `<run>/task.md`, for reference or if this
   session is resumed without that context), then write the finished plan to
   `PLAN.md` in the worktree root. The plan must include:
   - **Requirements checklist** — every requirement from the task (and its GitHub
     issue and comments, when it names one), each mapped to the plan item covering it.
   - **Verified assumptions** — each claim the plan depends on about existing
     behaviour (this repo, a dependency, an API), with the command or file that
     proves it. Label any you could not check as unverified.

   Emit once the plan covers the requirements — list open questions in it rather than
   refining further:
   ```
   pool-signal.sh emit <run> <label> plan
   ```
2. Wait (backgrounded, via `run_in_background`) for the reviewed plan:
   ```
   pool-signal.sh wait-one <run> plan.merged --newer-than <run>/<label>.plan.done
   ```
   The session resumes on its own when the backgrounded command completes — end your
   turn; don't poll with `sleep`, `Monitor` or repeated checks. `--newer-than` makes
   the wait count only a `plan.merged` issued after your latest plan, so if you are
   asked to revise the plan, update `PLAN.md`, re-emit `plan` and run the same wait
   again.
3. Implement `<run>/PLAN.hybrid.md` (the reviewed plan, not your own), in order:
   1. Rebase onto the current base: `git fetch origin && git rebase origin/<base>`.
   2. Implement, then tick off every `PLAN.hybrid.md` item as done, or skipped with
      the reason.
   3. Verify on the real surface: run the changed path against the real artifact the
      task names (the linked book, document, route, …), not only unit tests. For a
      bug, reproduce it before the fix and show it gone after. Write the commands and
      their output to `VERIFY.md` in the worktree root; if you could not reproduce
      or verify, say `NOT REPRODUCED` there and why.
   4. Commit on your branch with `/source-commit` (write and run `commit.sh`).
   5. Run `/quality-all` (as parallel subagents, not inline) and resolve what it
      finds; commit those fixes the same way.
   6. Only once `/quality-all` passes and everything is committed, signal:
      ```
      pool-signal.sh emit <run> <label> impl
      ```
   The coordinator compares implementations as they stand at the signal. `emit impl`
   refuses if your branch has no commit since `plan.merged`.

## Multi-bead runs

If the task is an epic, names multiple beads, or has multiple child issues, each bead
is its own unit of work. Steps 1–3 still apply, with these changes:

- **Bead order**: the order the task gives; otherwise dependency order from
  `bd show <epic>` / `bd dep tree <epic>` (an epic's children are its beads).
- **Plan every bead before implementing any.** Run one planning subagent per bead,
  one at a time (never in parallel), giving each the bead's `bd show <id>` output, the
  task, and the sections already written for earlier beads so dependencies line up.
  `PLAN.md` has one section per bead, each with its requirements checklist, verified
  assumptions, the files it touches, its tests, and open questions. Emit `plan` once.
- **Implement `PLAN.hybrid.md` bead by bead, in order, without pausing for approval
  between beads.** Run one implementation subagent per bead, one at a time. Each:
  1. Creates branch `<label>/<bead-id>` in your worktree (`git switch -c`) from the
     previous bead's branch — bead 1 from `origin/<base>` after `git fetch`.
  2. Runs steps 3.2–3.5 for that bead, appending its evidence to `VERIFY.md` under a
     `## <bead-id>` heading.
  3. Reports back the branch, head SHA and a pass/fail summary.

  Don't start the next bead until the current one reports green. If a bead is
  blocked, write the reason in `VERIFY.md`, skip it and every bead that depends on
  it, and continue with the rest.
- Keep `BEADS.md` in the worktree root: one row per bead — bead id | branch | head SHA
  | status (`done`, or `skipped: <reason>`). The coordinator reads it.
- Emit `impl` once, when every bead is done or skipped. Your worktree ends on the
  last bead's branch, which is what `emit impl` checks.
- Continue working until all beads are complete. No check points. No stopping for
  status updates. Continue until done.

Working notes:

- `PLAN.md`, `VERIFY.md`, `BEADS.md` and `commit.sh` are run artifacts — never commit
  them. Write
  them with the Write tool, not a shell heredoc.
- If `PLAN.hybrid.md` (or any tool output) arrives with a marker like
  `[N items compressed to M … Retrieve more: hash=<hash>]`, it was compressed by the
  headroom proxy and is lossy — call `mcp__headroom__headroom_retrieve` with the
  hash to get the original before acting on it.
- To remove a file, `mkdir -p .trash && mv <file> .trash/` — don't `rm`.
- `node_modules` is a symlink to the main checkout's, to save space. If it is stale
  or broken for your task (wrong dependency version, missing `.bin`), you may replace
  the symlink with a fresh install in your worktree; otherwise leave it.

Interactive session — resolve any prompts/errors in this tab. There are no failure
signals.
