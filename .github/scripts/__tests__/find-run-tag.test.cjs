'use strict';

/**
 * Tests for find-run-tag.cjs: findRunTag() against real temporary git repos,
 * the CLI stdout/stderr contract, and the require.main import guard.
 */

const { test, describe, after } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync, spawnSync } = require('node:child_process');

const SCRIPT_PATH = path.join(__dirname, '..', 'find-run-tag.cjs');
const { findRunTag } = require(SCRIPT_PATH);

const tmpRoots = [];

function git(cwd, ...args) {
  return execFileSync('git', args, { cwd, encoding: 'utf8' }).trim();
}

/** Create a repo with one commit on main; returns { dir, commit() }. */
function makeRepo() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'find-run-tag-'));
  tmpRoots.push(dir);
  git(dir, 'init', '-q', '-b', 'main');
  git(dir, 'config', 'user.email', 'test@example.com');
  git(dir, 'config', 'user.name', 'Test');
  git(dir, 'config', 'commit.gpgsign', 'false');
  git(dir, 'config', 'tag.gpgsign', 'false');
  let n = 0;
  const commit = () => {
    n += 1;
    fs.writeFileSync(path.join(dir, 'f.txt'), `${n}\n`);
    git(dir, 'add', 'f.txt');
    git(dir, 'commit', '-q', '-m', `c${n}`);
    return git(dir, 'rev-parse', 'HEAD');
  };
  return { dir, commit };
}

function runCli(cwd, ...args) {
  return spawnSync('node', [SCRIPT_PATH, ...args], { cwd, encoding: 'utf8' });
}

after(() => {
  for (const dir of tmpRoots) fs.rmSync(dir, { recursive: true, force: true });
});

describe('findRunTag', () => {
  test('returns a tag on the head commit', () => {
    const { dir, commit } = makeRepo();
    const head = commit();
    git(dir, 'tag', 'v1.0.0');
    assert.equal(findRunTag(dir, head), 'v1.0.0');
  });

  test('returns a tag on a child whose first parent is the head commit', () => {
    const { dir, commit } = makeRepo();
    const head = commit();
    commit();
    git(dir, 'tag', 'v1.0.0-rc1');
    assert.equal(findRunTag(dir, head), 'v1.0.0-rc1');
  });

  test('returns an annotated tag on the child', () => {
    const { dir, commit } = makeRepo();
    const head = commit();
    commit();
    git(dir, 'tag', '-a', 'v1.0.0', '-m', 'release');
    assert.equal(findRunTag(dir, head), 'v1.0.0');
  });

  test('returns null when no tag matches', () => {
    const { dir, commit } = makeRepo();
    const head = commit();
    assert.equal(findRunTag(dir, head), null);
  });

  test('ignores a tag on a grandchild', () => {
    const { dir, commit } = makeRepo();
    const head = commit();
    commit();
    commit();
    git(dir, 'tag', 'v1.0.0');
    assert.equal(findRunTag(dir, head), null);
  });

  test('ignores a tag on the parent of the head commit', () => {
    const { dir, commit } = makeRepo();
    commit();
    git(dir, 'tag', 'v0.9.0');
    const head = commit();
    assert.equal(findRunTag(dir, head), null);
  });

  test('skips tags that parseReleaseTag refuses', () => {
    const { dir, commit } = makeRepo();
    const head = commit();
    git(dir, 'tag', 'v1.0.0-rc1-test');
    git(dir, 'tag', 'latest');
    git(dir, 'tag', '1.0.0x');
    assert.equal(findRunTag(dir, head), null);
  });

  test('returns the highest tag when several match', () => {
    const { dir, commit } = makeRepo();
    const head = commit();
    git(dir, 'tag', 'v1.2.0-rc2');
    git(dir, 'tag', 'v1.2.0-rc10');
    commit();
    git(dir, 'tag', 'v1.2.0');
    assert.equal(findRunTag(dir, head), 'v1.2.0');
  });

  test('throws for an unknown sha: it is not "no tag"', () => {
    const { dir, commit } = makeRepo();
    commit();
    assert.throws(() => findRunTag(dir, '0'.repeat(40)), /cannot resolve the head commit 0{40}/);
  });
});

describe('find-run-tag CLI', () => {
  test('one tag: stdout is the tag only, stderr is empty', () => {
    const { dir, commit } = makeRepo();
    const head = commit();
    commit();
    git(dir, 'tag', 'v1.0.0-rc1');
    const r = runCli(dir, head);
    assert.equal(r.status, 0);
    assert.equal(r.stdout, 'v1.0.0-rc1\n');
    assert.equal(r.stderr, '');
  });

  test('two tags: stdout is the highest, stderr has a ::notice:: with the others', () => {
    const { dir, commit } = makeRepo();
    const head = commit();
    git(dir, 'tag', 'v1.0.0-rc1');
    commit();
    git(dir, 'tag', 'v1.0.0');
    const r = runCli(dir, head);
    assert.equal(r.status, 0);
    assert.equal(r.stdout, 'v1.0.0\n');
    assert.match(r.stderr, /^::notice::/);
    assert.match(r.stderr, /v1\.0\.0-rc1/);
  });

  test('no tag: stdout is an empty line, stderr has a ::notice::', () => {
    const { dir, commit } = makeRepo();
    const head = commit();
    const r = runCli(dir, head);
    assert.equal(r.status, 0);
    assert.equal(r.stdout, '\n');
    assert.equal(r.stderr, `::notice::no release tag on ${head} or its child\n`);
  });

  test('an unknown sha exits 1 with an ::error:: line and no tag', () => {
    const { dir, commit } = makeRepo();
    commit();
    git(dir, 'tag', 'v1.0.0');
    const r = runCli(dir, 'f'.repeat(40));
    assert.equal(r.status, 1);
    assert.equal(r.stdout, '');
    assert.match(r.stderr, /^::error::find-run-tag: cannot resolve the head commit f{40}/);
  });

  test('a skipped tag of the run is named, a skipped tag of another commit is not', () => {
    const { dir, commit } = makeRepo();
    commit();
    git(dir, 'tag', 'old-note');
    const head = commit();
    git(dir, 'tag', 'v1.0.0-rc1-test');
    commit();
    git(dir, 'tag', 'v1.0.0-rc1');
    const r = runCli(dir, head);
    assert.equal(r.status, 0);
    assert.equal(r.stdout, 'v1.0.0-rc1\n');
    assert.equal(r.stderr, '::notice::skipped tags that are not release tags: v1.0.0-rc1-test\n');
  });

  test('missing argument exits 1 with a usage line on stderr', () => {
    const { dir } = makeRepo();
    const r = runCli(dir);
    assert.equal(r.status, 1);
    assert.equal(r.stdout, '');
    assert.match(r.stderr, /Usage: find-run-tag\.cjs/);
  });
});

describe('module guard', () => {
  test('requiring the module prints nothing and exports findRunTag', () => {
    const r = spawnSync(
      'node',
      ['-e', `const m = require(${JSON.stringify(SCRIPT_PATH)}); process.stdout.write(typeof m.findRunTag)`],
      { encoding: 'utf8' },
    );
    assert.equal(r.status, 0);
    assert.equal(r.stdout, 'function');
    assert.equal(r.stderr, '');
  });

  test('script source guards main with require.main === module', () => {
    const src = fs.readFileSync(SCRIPT_PATH, 'utf8');
    assert.match(src, /require\.main === module/);
  });
});
