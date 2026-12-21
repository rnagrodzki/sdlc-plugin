'use strict';

/**
 * release-on-main.cjs runs git and gh with argument lists, never through a
 * shell, and counts RC tags with a strict pattern.
 *
 * Hostile names (a tag with $(...) in it) are real git ref names. A shell
 * would run the command inside them. These tests build such a tag in a real
 * repo and check that the command never runs.
 */

const { test, describe } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync } = require('node:child_process');

const {
  RELEASE_ON_MAIN_SCRIPT_VERSION,
  checkTagState,
  collectNotesSinceTag,
  findLastFinalTag,
  findNextRCNumber,
  highestSemverTag,
  runRelease,
} = require('../release-on-main.cjs');

const SCRIPT_PATH = path.join(__dirname, '..', 'release-on-main.cjs');
const PAYLOAD_PATH = path.join(__dirname, '..', '..', '..', 'internal', 'tools', 'payloads', 'release-on-main.cjs');

function git(cwd, ...args) {
  return execFileSync('git', args, { cwd, encoding: 'utf8', stdio: 'pipe' }).trim();
}

function makeRepo() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'rom-no-shell-'));
  git(dir, 'init', '-q');
  git(dir, 'config', 'user.email', 'test@example.com');
  git(dir, 'config', 'user.name', 'Test');
  fs.writeFileSync(path.join(dir, 'file.txt'), 'x\n');
  git(dir, 'add', 'file.txt');
  git(dir, 'commit', '-q', '-m', 'initial');
  return dir;
}

function withFakeGh(logPath, fn) {
  const binDir = fs.mkdtempSync(path.join(os.tmpdir(), 'fake-gh-bin-'));
  const ghPath = path.join(binDir, 'gh');
  fs.writeFileSync(ghPath, `#!/bin/sh\nfor a in "$@"; do printf '%s\\n' "$a"; done >> "${logPath}"\necho '[]'\nexit 0\n`);
  fs.chmodSync(ghPath, 0o755);
  const originalPath = process.env.PATH;
  process.env.PATH = `${binDir}${path.delimiter}${originalPath}`;
  try {
    return fn();
  } finally {
    process.env.PATH = originalPath;
  }
}

describe('release-on-main script source', () => {
  const src = fs.readFileSync(SCRIPT_PATH, 'utf8');

  test('declares version 13', () => {
    assert.equal(RELEASE_ON_MAIN_SCRIPT_VERSION, 13);
    assert.match(src, /@version 13 /);
  });

  test('uses no shell', () => {
    assert.doesNotMatch(src, /\bexecSync\b/);
    assert.doesNotMatch(src, /\bshell\s*:/);
    assert.doesNotMatch(src, /\bspawnSync\b|\bexec\b\s*\(\s*`/);
  });

  test('payload copy is byte-identical', () => {
    assert.equal(fs.readFileSync(PAYLOAD_PATH, 'utf8'), src);
  });
});

describe('findNextRCNumber (strict RC tag)', () => {
  test('counts only <prefix><base>-rc<digits>', () => {
    const dir = makeRepo();
    for (const t of ['v1.3.0-rc1', 'v1.3.0-rc2', 'v1.3.0-rc7-test', 'v1.3.0-rc9x', 'v1.3.0-rc', 'v1.3.01-rc50', 'v1.3.0-rc2$(true)']) {
      git(dir, 'tag', t);
    }
    assert.equal(findNextRCNumber(dir, 'v', '1.3.0'), 3);
  });

  test('returns 1 when no RC tag matches', () => {
    const dir = makeRepo();
    git(dir, 'tag', 'v1.3.0-rc4-test');
    assert.equal(findNextRCNumber(dir, 'v', '1.3.0'), 1);
  });

  test('treats regex characters in prefix and base as plain text', () => {
    const dir = makeRepo();
    git(dir, 'tag', 'v1x3.0-rc8');
    git(dir, 'tag', 'v1.3.0-rc2');
    assert.equal(findNextRCNumber(dir, 'v', '1.3.0'), 3);
  });
});

describe('a failed tag listing never reads as "no tags"', () => {
  for (const [name, fn] of Object.entries({ highestSemverTag, findLastFinalTag })) {
    test(`${name} throws with the git cause`, () => {
      const notARepo = fs.mkdtempSync(path.join(os.tmpdir(), 'rom-not-a-repo-'));
      assert.throws(() => fn(notARepo, 'v'), /not a git repository/);
    });

    test(`${name} returns null when the repo has no final tag`, () => {
      const dir = makeRepo();
      assert.equal(fn(dir, 'v'), null);
      git(dir, 'tag', 'v1.0.0-rc1');
      assert.equal(fn(dir, 'v'), null);
    });

    test(`${name} returns the highest final tag`, () => {
      const dir = makeRepo();
      for (const t of ['v1.9.0', 'v1.10.0', 'v1.11.0-rc1']) git(dir, 'tag', t);
      assert.equal(fn(dir, 'v'), '1.10.0');
    });
  }
});

describe('git and gh get arguments, not shell text', () => {
  const HOSTILE = 'v1.0.0-rc2$(touch${IFS}PWNED_TAG)';

  test('checkTagState does not run a command inside a tag name', () => {
    const dir = makeRepo();
    git(dir, 'tag', HOSTILE);
    assert.equal(checkTagState(HOSTILE, dir), 'reachable');
    assert.equal(fs.existsSync(path.join(dir, 'PWNED_TAG')), false);
  });

  test('checkTagState reports a missing hostile tag as missing', () => {
    const dir = makeRepo();
    assert.equal(checkTagState(HOSTILE, dir), 'missing');
    assert.equal(fs.existsSync(path.join(dir, 'PWNED_TAG')), false);
  });

  test('collectNotesSinceTag passes the tag date to gh as one argument', () => {
    const dir = makeRepo();
    git(dir, 'tag', HOSTILE);
    const log = path.join(dir, 'gh-args.log');
    withFakeGh(log, () => collectNotesSinceTag(dir, HOSTILE));
    assert.equal(fs.existsSync(path.join(dir, 'PWNED_TAG')), false);
    const args = fs.readFileSync(log, 'utf8').split('\n');
    assert.ok(args.some((a) => /^merged:>=\d{4}-\d{2}-\d{2}T/.test(a)), 'search query is one argument');
    assert.ok(args.includes('--limit'));
  });
});

describe('runRelease passes crafted names as arguments', () => {
  const PREFIX = 'v$(touch${IFS}PWNED)';
  const VERSION_FILE = '-p$(touch PWNED).json';
  const CHANGELOG = 'C$(touch PWNED).md';
  // A work clone with a bare origin, one pushed commit on main, a version
  // file and a changelog under crafted names.
  function setupWithBareOrigin() {
    const base = fs.mkdtempSync(path.join(os.tmpdir(), 'rom-run-'));
    const bare = path.join(base, 'origin.git');
    const work = path.join(base, 'work');
    execFileSync('git', ['init', '-q', '--bare', bare]);
    execFileSync('git', ['clone', '-q', bare, work], { stdio: 'pipe' });
    git(work, 'checkout', '-q', '-b', 'main');
    git(work, 'config', 'user.email', 'test@example.com');
    git(work, 'config', 'user.name', 'Test');
    fs.writeFileSync(path.join(work, VERSION_FILE), JSON.stringify({ version: '1.0.0' }));
    fs.writeFileSync(path.join(work, CHANGELOG), '# Changelog\n');
    git(work, 'add', '--', VERSION_FILE, CHANGELOG);
    git(work, 'commit', '-q', '-m', 'initial');
    git(work, 'push', '-q', 'origin', 'main');
    return { bare, work, mergeSha: git(work, 'rev-parse', 'HEAD') };
  }
  function config(method) {
    return {
      method,
      tag: { enabled: true, prefix: PREFIX },
      versionFile: { enabled: true, path: VERSION_FILE, fileType: 'package.json' },
      changelog: { enabled: true, file: CHANGELOG },
    };
  }
  function run(method, work, mergeSha) {
    const log = path.join(work, '..', 'gh.log');
    return withFakeGh(log, () => runRelease({
      repoRoot: work,
      config: config(method),
      newVersion: '1.0.1',
      newTag: `${PREFIX}1.0.1`,
      isRCRelease: false,
      notes: 'Notes.',
      branch: 'main',
      mergeSha,
    }));
  }
  test('push method: pushes the literal tag and the crafted files, runs no command', () => {
    const { bare, work, mergeSha } = setupWithBareOrigin();
    const status = run('push', work, mergeSha);
    assert.equal(status.versionFile, 'ok');
    assert.equal(status.changelog, 'ok');
    assert.equal(status.tag, 'ok');
    assert.equal(fs.existsSync(path.join(work, 'PWNED')), false);
    assert.equal(fs.existsSync(path.join(bare, 'PWNED')), false);
    assert.ok(git(bare, 'tag', '--list').split('\n').includes(`${PREFIX}1.0.1`));
    const files = git(bare, 'ls-tree', '--name-only', 'main').split('\n');
    assert.ok(files.includes(VERSION_FILE) && files.includes(CHANGELOG));
    const pushed = JSON.parse(git(bare, 'show', `main:${VERSION_FILE}`));
    assert.equal(pushed.version, '1.0.1');
  });
  test('pr method: the local release commit holds the crafted files, runs no command', () => {
    const { work, mergeSha } = setupWithBareOrigin();
    const status = run('pr', work, mergeSha);
    assert.equal(status.versionFile, 'ok');
    assert.equal(status.changelog, 'ok');
    assert.equal(fs.existsSync(path.join(work, 'PWNED')), false);
    const changed = git(work, 'show', '--name-only', '--format=', 'HEAD').split('\n');
    assert.ok(changed.includes(VERSION_FILE) && changed.includes(CHANGELOG), changed.join(','));
  });
});
