#!/usr/bin/env bash
# worktree-checkout.sh — install to ~/bin/worktree-checkout.sh on server
# Usage: worktree-checkout.sh <handle>
# Sources /tmp/task-<handle>.conf for BRANCH / REMOTE_REPO / POST_SETUP_CMD.
# Does essential setup synchronously, then kicks off heavy work (node_modules
# symlink, post-setup build) into a detached background job logged to
# <worktree>/.setup.log. Intended to be run via plain (non-tty) SSH.
set -euo pipefail

log() { printf '[%s] %s\n' "$(date -u +%H:%M:%S)" "$1"; }
log_err() { printf '[%s] %s\n' "$(date -u +%H:%M:%S)" "$1" >&2; }

HANDLE="$1"
CONF="/tmp/task-${HANDLE}.conf"
[[ ! -f "$CONF" ]] && { echo "No task config found at $CONF"; exit 1; }
# shellcheck disable=SC1090
source "$CONF"

# Relative path to absolute dir $1 from absolute dir $2.
relpath() {
  local target="$1" from="${2%/}" up=""
  [[ "$target" == "$from" ]] && { printf '.\n'; return; }
  while [[ "$from" != "/" && "${target#"$from"/}" == "$target" ]]; do
    from="$(dirname "$from")"
    up="../$up"
  done
  if [[ "$from" == "/" ]]; then
    printf '%s\n' "$target" # no common ancestor below / — fall back to absolute
  else
    printf '%s\n' "${up}${target#"$from"/}"
  fi
}

# Worktrees share the main worktree's beads database via a .beads/redirect file
# holding the path to the main worktree's .beads, relative to the worktree root
# (the directory bd resolves the redirect against — not the .beads dir itself) —
# the format `bd worktree create` writes. bd's .beads/.gitignore ignores
# `redirect`, so it stays untracked even when .beads is committed (the case where
# plain `git worktree add` gives the worktree its own database).
link_beads_redirect() {
  [[ -d "$REPO_ROOT/.beads" ]] || return 0
  local beads_dir="$WORKTREE_DIR/.beads"
  [[ -f "$beads_dir/redirect" ]] && return 0
  mkdir -p "$beads_dir"
  relpath "$REPO_ROOT/.beads" "$(realpath "$WORKTREE_DIR")" > "$beads_dir/redirect"
  log "Wrote .beads/redirect -> $(cat "$beads_dir/redirect")"
}

# Copy .env from the repo root ($1 = "") or a subdir relative to it, keeping the
# same relative path in the worktree.
copy_env() {
  local rel="${1:+$1/}.env"
  [[ -f "$REPO_ROOT/$rel" ]] || return 0
  mkdir -p "$(dirname "$WORKTREE_DIR/$rel")"
  cp "$REPO_ROOT/$rel" "$WORKTREE_DIR/$rel"
  log "Copied $rel"
}

# Pool mode (multi-session benchmark run): RUN_DIR is a plain directory holding
# task.md, the coordination sentinels, and one worktree subdir per worker label.
# When set, prepare_run_dir creates it and stages task.md from /tmp/task-<h>.md.
RUN_DIR="${RUN_DIR:-}"
TASK_MD_SRC="/tmp/task-${HANDLE}.md"
prepare_run_dir() {
  [[ -z "$RUN_DIR" ]] && return
  mkdir -p "$RUN_DIR"
  if [[ -f "$TASK_MD_SRC" ]]; then
    cp "$TASK_MD_SRC" "$RUN_DIR/task.md"
    log "Wrote $RUN_DIR/task.md"
  fi
}

# Coordinator: RUN_DIR but no worktree of its own — just prepare the run dir.
if [[ -n "$RUN_DIR" && -z "${WORKTREE_DIR:-}" ]]; then
  log "=== Coordinator run-dir setup ==="
  log "  Run dir: $RUN_DIR"
  prepare_run_dir
  exit 0
fi

REPO_ROOT="$(realpath "$REMOTE_REPO")"
SANITIZED="${BRANCH//\//-}"
WORKTREE_PREFIX="${WORKTREE_PREFIX:-$(basename "$REPO_ROOT")}"
# In pool mode WORKTREE_DIR is passed explicitly (a child of RUN_DIR); otherwise
# derive the sibling-of-repo path.
WORKTREE_DIR="${WORKTREE_DIR:-$(dirname "$REPO_ROOT")/${WORKTREE_PREFIX}-${SANITIZED}}"
RESOURCES="$REPO_ROOT/resources"
POST_SETUP_CMD="${POST_SETUP_CMD:-}"

# Ensure the run dir (worktree parent, in pool mode) exists before git creates
# the worktree, and stage task.md there.
prepare_run_dir
start_background_setup() {
  if [[ ! -d "$REPO_ROOT/node_modules" ]] && [[ -z "$POST_SETUP_CMD" ]]; then
    return
  fi
  log "Background setup starting: tail -f $WORKTREE_DIR/.setup.log"
  (
    cd "$WORKTREE_DIR"
    if [[ -d "$REPO_ROOT/node_modules" ]] && [[ ! -e "$WORKTREE_DIR/node_modules" ]]; then
      log "Symlinking node_modules..."
      ln -s "$REPO_ROOT/node_modules" "$WORKTREE_DIR/node_modules"
    fi
    if [[ -n "$POST_SETUP_CMD" ]]; then
      log "Running post-setup: $POST_SETUP_CMD"
      bash -lc "$POST_SETUP_CMD"
    fi
    log "=== Background setup complete ==="
  ) > "$WORKTREE_DIR/.setup.log" 2>&1 &
  disown
}

# --- Resume path: worktree already exists ---
if [[ -d "$WORKTREE_DIR" ]]; then
  log "=== Resuming existing worktree ==="
  log "  Path:   $WORKTREE_DIR"
  log "  Branch: $BRANCH"
  if [[ -d "$WORKTREE_DIR/.serena" ]]; then
    log "  serena: present"
  else
    log "  serena: not found"
  fi
  link_beads_redirect
  start_background_setup
  exit 0
fi

# --- Fresh setup path ---
cd "$REPO_ROOT"
if git ls-remote --exit-code origin "$BRANCH" > /dev/null 2>&1; then
  git fetch origin "$BRANCH"
fi

# Use bd worktree create only for stealth beads (untracked .beads dir).
# If .beads is committed on the branch, plain git worktree add preserves it;
# bd worktree create would overwrite it with a redirect to the main repo's DB.
BEADS_COMMITTED=false
if [[ -d "$REPO_ROOT/.beads" ]] && git -C "$REPO_ROOT" ls-files --error-unmatch .beads/ > /dev/null 2>&1; then
  BEADS_COMMITTED=true
fi

# Other worktrees of this repo may have concurrently-running Claude sessions
# that write to the shared .git/config (e.g. `git push -u`) at any time. That
# can collide with the config writes below (git branch --track, git worktree
# add ... origin/$BRANCH) and fail with "could not lock config file
# .git/config: File exists". Serialize via flock instead of racing and
# retrying blind.
create_worktree() {
  # Drop stale worktree registrations so a worktree dir that was deleted
  # without `git worktree remove` doesn't block re-adding it here.
  git -C "$REPO_ROOT" worktree prune

  log "Checking out $BRANCH into $WORKTREE_DIR..."
  if [[ -d "$REPO_ROOT/.beads" ]] && [[ "$BEADS_COMMITTED" == false ]]; then
    # Stealth beads repo: use `bd worktree create` so the new worktree shares
    # the main repo's .beads database via a redirect. bd attaches an existing
    # local branch but does not create one tracking origin, so set that up first
    # to preserve the resume-a-remote-branch behaviour of the plain-git path below.
    if ! git -C "$REPO_ROOT" show-ref --verify --quiet "refs/heads/$BRANCH"; then
      if git -C "$REPO_ROOT" show-ref --verify --quiet "refs/remotes/origin/$BRANCH"; then
        git -C "$REPO_ROOT" branch --track "$BRANCH" "origin/$BRANCH"
      fi
      # else: bd creates a new branch from the current HEAD
    fi
    # bd lives on the login-shell PATH (like npm/claude), not the bare PATH this
    # script gets over non-tty SSH — run it via `bash -lc` so it resolves.
    ( cd "$REPO_ROOT" && WT="$WORKTREE_DIR" BR="$BRANCH" \
        bash -lc 'bd worktree create "$WT" --branch="$BR"' )
  elif git -C "$REPO_ROOT" show-ref --verify --quiet "refs/heads/$BRANCH"; then
    # Local branch already exists (e.g. a prior run created it) — attach it
    # rather than trying to recreate it, which would fail.
    git -C "$REPO_ROOT" worktree add "$WORKTREE_DIR" "$BRANCH"
  elif git -C "$REPO_ROOT" show-ref --verify --quiet "refs/remotes/origin/$BRANCH"; then
    git -C "$REPO_ROOT" worktree add "$WORKTREE_DIR" -b "$BRANCH" "origin/$BRANCH"
  else
    git -C "$REPO_ROOT" worktree add -b "$BRANCH" "$WORKTREE_DIR"
  fi
}

WORKTREE_LOCK="$REPO_ROOT/.git/clorchestrate-worktree.lock"
exec 200>"$WORKTREE_LOCK"
if ! flock -w 60 200; then
  log_err "error: timed out waiting for worktree lock on $REPO_ROOT"
  exit 1
fi
if ! create_worktree; then
  log "worktree creation failed, retrying once..."
  sleep 2
  create_worktree
fi
flock -u 200

link_beads_redirect

# awk's `exit` would close the pipe as soon as it finds the first match,
# which can SIGPIPE `git worktree list` (exit 141 under `set -o pipefail`)
# once there's enough output that git is still writing when awk quits. Let
# awk consume the whole stream and take the first match afterward instead.
SERENA_SRC="$(git -C "$REPO_ROOT" worktree list --porcelain | awk '/^worktree /{print $2}' | head -n1)"
if [[ -d "$SERENA_SRC/.serena" ]]; then
  # Copy .serena from main worktree, excluding cache/ (LSP index rebuilds automatically).
  rsync -a --exclude='cache/' "$SERENA_SRC/.serena/" "$WORKTREE_DIR/.serena/"
  # Update project_name in project.local.yml to match the new worktree directory name.
  local_yml="$WORKTREE_DIR/.serena/project.local.yml"
  if [[ -f "$local_yml" ]]; then
    WORKTREE_NAME="$(basename "$WORKTREE_DIR")"
    sed -i "s|^project_name:.*|project_name: \"$WORKTREE_NAME\"|" "$local_yml"
  fi
  log "Seeded .serena from $SERENA_SRC (cache excluded)"
fi

if [[ -d "$REPO_ROOT/.claude" ]]; then
  mkdir -p "$WORKTREE_DIR/.claude"
  find "$REPO_ROOT/.claude" -mindepth 1 -type d | while read -r dir; do
    mkdir -p "$WORKTREE_DIR/${dir#"$REPO_ROOT"/}"
  done
  find "$REPO_ROOT/.claude" -type f -size +0c | while read -r f; do
    cp "$f" "$WORKTREE_DIR/${f#"$REPO_ROOT"/}"
  done
  if [[ -z "$(find "$WORKTREE_DIR/.claude" -type f 2>/dev/null)" ]]; then
    rm -rf "$WORKTREE_DIR/.claude"
    log "Skipped .claude/ (no non-empty files)"
  else
    log "Copied .claude/ (skills, settings)"
  fi
fi

for doc_file in CLAUDE.md AGENTS.md; do
  if [[ -f "$REPO_ROOT/$doc_file" ]] && [[ ! -f "$WORKTREE_DIR/$doc_file" ]]; then
    cp "$REPO_ROOT/$doc_file" "$WORKTREE_DIR/$doc_file"
    log "Copied $doc_file"
  fi
done

# .env lives in the repo root and, in monorepos, inside a package dir (./api).
# ENV_DIRS is a space-separated list of dirs relative to the repo root, set from
# the config's `env_dirs`. We never scan subtrees for .env files. `${VAR-default}`
# rather than `:-` so an explicitly empty ENV_DIRS disables the subdir copy.
read -ra env_dirs <<< "${ENV_DIRS-api}"
copy_env ""
for env_dir in ${env_dirs[@]+"${env_dirs[@]}"}; do
  copy_env "$env_dir"
done

mkdir -p "$WORKTREE_DIR/resources/input"
[[ -d "$RESOURCES/config" ]] && ln -s "$RESOURCES/config" "$WORKTREE_DIR/resources/config"
[[ -d "$RESOURCES/input/local" ]] && ln -s "$RESOURCES/input/local" "$WORKTREE_DIR/resources/input/local"
[[ -d "$RESOURCES/input/my" ]] && ln -s "$RESOURCES/input/my" "$WORKTREE_DIR/resources/input/my"
log "Symlinked resources"

echo ""
log "=== Worktree ready ==="
log "  Path:   $WORKTREE_DIR"
log "  Branch: $BRANCH"

start_background_setup
