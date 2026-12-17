// Unit tests for scripts/worktree-checkout.sh: a new worktree of a repo with a
// committed .beads/ gets a .beads/redirect holding the relative path to the main
// worktree's .beads (so all worktrees share one beads database), and a repo
// without .beads/ gets no redirect file. Also: .env is copied from the repo root
// plus each dir in ENV_DIRS (default `api`), at the same relative path.

import { test, describe } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync, mkdtempSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const BIN = resolve(dirname(fileURLToPath(import.meta.url)), '..', 'scripts', 'worktree-checkout.sh');

const git = (cwd, ...args) => {
  const r = spawnSync('git', args, { cwd, encoding: 'utf8' });
  assert.equal(r.status, 0, `git ${args.join(' ')}: ${r.stderr}`);
};

// A repo with one commit, optionally with a committed .beads/ directory, plus
// the /tmp/task-<handle>.conf the script sources.
function setupRepo({ handle, withBeads, envDirs, conf = '' }) {
  const root = mkdtempSync(join(tmpdir(), 'wtco-'));
  const repo = join(root, 'repo');
  mkdirSync(repo);
  git(repo, 'init', '-q', '.');
  writeFileSync(join(repo, 'README.md'), 'x\n');
  if (withBeads) {
    mkdirSync(join(repo, '.beads'));
    writeFileSync(join(repo, '.beads', '.gitignore'), 'redirect\n');
    writeFileSync(join(repo, '.beads', 'issues.jsonl'), '');
  }
  git(repo, 'add', '-A');
  git(repo, '-c', 'user.email=a@b', '-c', 'user.name=a', 'commit', '-q', '-m', 'init');
  // .env files are untracked (gitignored in real repos), written after the commit.
  writeFileSync(join(repo, '.env'), 'ROOT=1\n');
  for (const dir of envDirs ?? []) {
    mkdirSync(join(repo, dir), { recursive: true });
    writeFileSync(join(repo, dir, '.env'), `DIR=${dir}\n`);
  }
  writeFileSync(`/tmp/task-${handle}.conf`, `BRANCH=feature/x\nREMOTE_REPO=${repo}\n${conf}`);
  return { root, repo, worktree: join(root, 'repo-feature-x') };
}

describe('worktree-checkout.sh beads redirect', () => {
  test('committed .beads/ gets a relative redirect to the main worktree', () => {
    const { repo, worktree } = setupRepo({ handle: 'beads', withBeads: true });
    const r = spawnSync(BIN, ['beads'], { encoding: 'utf8' });
    assert.equal(r.status, 0, r.stderr);

    const redirect = join(worktree, '.beads', 'redirect');
    assert.ok(existsSync(redirect), 'expected .beads/redirect in the worktree');
    assert.equal(readFileSync(redirect, 'utf8').trim(), '../repo/.beads');
    // The relative path is resolved by bd against the worktree root (not the
    // .beads dir) and must reach the main worktree's .beads.
    assert.equal(
      resolve(worktree, readFileSync(redirect, 'utf8').trim()),
      resolve(join(repo, '.beads')),
    );
    // bd's .gitignore keeps it out of git.
    const status = spawnSync('git', ['status', '--short'], { cwd: worktree, encoding: 'utf8' });
    assert.equal(status.stdout.includes('redirect'), false, status.stdout);
  });

  test('repo without .beads/ gets no redirect', () => {
    const { worktree } = setupRepo({ handle: 'nobeads', withBeads: false });
    const r = spawnSync(BIN, ['nobeads'], { encoding: 'utf8' });
    assert.equal(r.status, 0, r.stderr);
    assert.equal(existsSync(join(worktree, '.beads')), false);
  });
});

describe('worktree-checkout.sh .env copying', () => {
  test('copies the root .env and the default api/.env', () => {
    const { worktree } = setupRepo({ handle: 'envdefault', envDirs: ['api'] });
    const r = spawnSync(BIN, ['envdefault'], { encoding: 'utf8' });
    assert.equal(r.status, 0, r.stderr);

    assert.equal(readFileSync(join(worktree, '.env'), 'utf8'), 'ROOT=1\n');
    assert.equal(readFileSync(join(worktree, 'api', '.env'), 'utf8'), 'DIR=api\n');
  });

  test('ENV_DIRS overrides the default and copies nested dirs', () => {
    const { worktree } = setupRepo({
      handle: 'envdirs',
      envDirs: ['api', 'packages/web'],
      conf: "ENV_DIRS='packages/web'\n",
    });
    const r = spawnSync(BIN, ['envdirs'], { encoding: 'utf8' });
    assert.equal(r.status, 0, r.stderr);

    assert.equal(readFileSync(join(worktree, 'packages', 'web', '.env'), 'utf8'), 'DIR=packages/web\n');
    // api is not in ENV_DIRS, so its .env is left behind even though it exists.
    assert.equal(existsSync(join(worktree, 'api', '.env')), false);
  });
});
