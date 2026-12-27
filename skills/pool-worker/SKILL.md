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
     Flag which requirements are security/authz or negative-path — each needs a test
     that proves it (see step 3.3).
   - **Verified assumptions** — each claim the plan depends on about existing
     behaviour (this repo, a dependency, an API), with the command or file that
     proves it. Label any you could not check as unverified.
   - **Reuse & consumers** — before proposing a new helper, table, route or enum,
     name the existing one it extends (or state you grepped and found none); building
     a parallel version of something the repo already has is a defect. Name the
     downstream consumer of every new surface the plan adds (who calls it, from where).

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
      Record the resulting base SHA in `VERIFY.md` — never implement on a stale base.
   2. Implement, then tick off every `PLAN.hybrid.md` item as done, skipped (with the
      reason), or **deviated** — a departure from the plan: code you added that no
      plan item asked for, a planned item you dropped, or a planned fix you reverted
      to a disable (removing a still-applicable `a11y-backlog`/TODO marker counts as
      the last). A silent deviation is a defect: record every one in `VERIFY.md` with
      its reason.
   3. Security self-review: if the change touches no auth, credential or permission
      path, record "no security surface touched" in `VERIFY.md` and move on.
      Otherwise enumerate every such path the change touches and each of its
      fail-open cases (missing secret, absent assertion, empty or unsatisfiable
      policy, over-broad scope) and confirm each fails closed. Every requirement
      flagged security/authz or negative-path in step 1 must have a test that proves
      it.
   4. Verify on the real surface: run the changed path against the real artifact the
      task names (the linked book, document, route, …), not only unit tests. For a
      bug, reproduce it before the fix and show it gone after. Record what you ran in
      `VERIFY.md` (see format below).
   5. Commit on your branch with `/source-commit` (write and run `commit.sh`).
   6. Run `/quality-all` (as parallel subagents, not inline) and resolve what it
      finds; commit those fixes the same way.
   7. Only once `/quality-all` passes and everything is committed, signal:
      ```
      pool-signal.sh emit <run> <label> impl
      ```
   The coordinator compares implementations as they stand at the signal. `emit impl`
   refuses if your branch has no commit since `plan.merged`.

### VERIFY.md format

The coordinator reads `VERIFY.md` to decide what it can trust (its review step 5c), so
record what you actually ran, not what you intended to. It must contain:

- **Base** — `rebased onto origin/<base> at <sha>`.
- **Gates** — one row per gate the task or repo requires (typecheck, lint, unit, e2e,
  Storybook/axe, contract, …): `RAN` with its result, or `NOT RUN` with the specific
  blocker. "deps absent on the symlink" is **not** an acceptable blocker (see the
  `node_modules` note below). Only a genuine environment limit (e.g. e2e needs a
  browser the sandbox blocks) is an acceptable `NOT RUN`, and it must name that limit.
  `NOT RUN` with no named blocker counts as unverified.
- **Red-green** — for each bug fixed, the failing-before and passing-after evidence.
  A test that passes without exercising the change is not evidence.
- **Deviations** — every departure from the plan (added, dropped, or reverted to a
  disable; see step 3.2), with its reason.
- Anything you could not verify → say so and why (`NOT REPRODUCED`, with the reason).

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
  2. Runs the implement → security-review → verify → commit → quality-all sub-steps
     of step 3 for that bead, appending its evidence to `VERIFY.md` (in the format
     above) under a `## <bead-id>` heading.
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
  or broken for your task, or a required gate can't run against it (wrong dependency
  version, missing `.bin`), remove the symlink and run a fresh install in your
  worktree — "deps absent" is never a reason to skip a gate; otherwise leave it.

Interactive session — resolve any prompts/errors in this tab. There are no failure
signals.
