'use strict';

/**
 * Rules that the three release scripts share. Each script is standalone, so
 * the code is copied. These tests keep the copies the same:
 *   - One RC tag rule (rows in internal/tools/testdata/rc-next.json, which the
 *     Go test TestPrReleaseFindNextRC also runs).
 *   - One final tag rule in release-on-main.cjs and promote-release.cjs.
 *   - A git or gh failure is reported with its cause. It never reads as
 *     "tag absent" or "no merged PR".
 *   - The release-commit helpers have the same source text in
 *     release-on-main.cjs and promote-release.cjs.
 */

const { test, describe } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync, spawnSync } = require('node:child_process');

const release = require('../release-on-main.cjs');
const verify = require('../verify-release-intent.cjs');
const promote = require('../promote-release.cjs');
const { parseReleaseTag } = require('../release-tags.cjs');

const ROWS = JSON.parse(fs.readFileSync(
  path.join(__dirname, '..', '..', '..', 'internal', 'tools', 'testdata', 'rc-next.json'), 'utf8'));

function mkTmpDir() {
  return fs.mkdtempSync(path.join(os.tmpdir(), 'release-rules-'));
}

function git(cwd, ...args) {
  return execFileSync('git', args, { cwd, encoding: 'utf8', stdio: 'pipe' }).trim();
}

function makeRepo(tags = []) {
  const dir = mkTmpDir();
  git(dir, 'init', '-q');
  git(dir, '-c', 'user.name=t', '-c', 'user.email=t@example.com', 'commit', '-q', '--allow-empty', '-m', 'init');
  for (const t of tags) git(dir, 'tag', '--no-sign', t);
  return dir;
}

/** Run fn and return { result, log } with log = the console.log lines. */
function withLog(fn) {
  const original = console.log;
  const log = [];
  console.log = (...args) => log.push(args.join(' '));
  try {
    return { result: fn(), log };
  } finally {
    console.log = original;
  }
}

/** Write a fake gh with the given shell body. Returns its directory. */
function fakeGh(body) {
  const binDir = mkTmpDir();
  fs.writeFileSync(path.join(binDir, 'gh'), `#!/bin/sh\n${body}\n`);
  fs.chmodSync(path.join(binDir, 'gh'), 0o755);
  return binDir;
}

function runScript(name, cwd, binDir, env = {}) {
  return spawnSync(process.execPath, [path.join(__dirname, '..', name)], {
    cwd,
    encoding: 'utf8',
    env: {
      ...process.env,
      PATH: `${binDir}${path.delimiter}${process.env.PATH}`,
      GITHUB_REF_NAME: 'main',
      GITHUB_EVENT_PATH: '',
      ...env,
    },
  });
}

function writeConfig(dir) {
  fs.mkdirSync(path.join(dir, '.sdlc-v2'));
  fs.writeFileSync(path.join(dir, '.sdlc-v2', 'config.toml'),
    '[version]\n[version.tag]\nenabled = true\nprefix = "v"\n');
}

describe('release-commit helpers are the same in release-on-main and promote-release', () => {
  const source = (name) => fs.readFileSync(path.join(__dirname, '..', name), 'utf8');

  /** The one block that starts with `start` at a line start and ends with `end`. */
  function block(script, start, end) {
    const parts = source(script).split(`\n${start}`);
    assert.equal(parts.length, 2, `${script}: want one "${start}", got ${parts.length - 1}`);
    const stop = parts[1].indexOf(end);
    assert.notEqual(stop, -1, `${script}: no end of "${start}"`);
    return start + parts[1].slice(0, stop + end.length);
  }

  for (const [start, end] of [
    ['const RELEASE_SOURCE_TRAILER = ', ';\n'],
    ['const RELEASE_CHAIN_MAX_HOPS = ', ';\n'],
    ['const VERSION_FILE_TYPES = ', ';\n'],
    ['function replaceVersion(', '\n}\n'],
    ['function createReleaseCommit(', '\n}\n'],
    ['function resolveSourceCommit(', '\n}\n'],
  ]) {
    test(start.trim(), () => {
      assert.equal(block('promote-release.cjs', start, end), block('release-on-main.cjs', start, end));
    });
  }
});

describe('one RC tag rule', () => {
  assert.ok(ROWS.length > 0);
  for (const row of ROWS) {
    test(row.name, () => {
      const dir = makeRepo(row.tags);
      withLog(() => {
        assert.equal(release.findNextRCNumber(dir, row.prefix, row.base), row.next, 'release-on-main');
        assert.equal(verify.findNextRCNumber(dir, row.prefix, row.base), row.next, 'verify-release-intent');
        const series = promote.findActiveRCSeries(dir, row.prefix);
        const latest = series && series.baseVersion === row.base
          ? parseInt(/-rc(\d+)$/.exec(series.tags[series.tags.length - 1])[1], 10)
          : 0;
        assert.equal(latest + 1, row.next, 'promote-release');
      });
    });

    test(`${row.name}: findRcTagForSource and parseReleaseTag`, () => {
      const dir = makeRepo();
      const source = git(dir, 'rev-parse', 'HEAD');
      git(dir, '-c', 'user.name=t', '-c', 'user.email=t@example.com', 'commit', '-q', '--allow-empty',
        '-m', `release: x\n\n${release.RELEASE_SOURCE_TRAILER}: ${source}`);
      for (const t of row.tags) git(dir, 'tag', '--no-sign', t);
      const found = release.findRcTagForSource(dir, row.prefix, row.base, source);
      assert.equal(found ? parseInt(/-rc(\d+)$/.exec(found)[1], 10) + 1 : 1, row.next, 'findRcTagForSource');

      // release-tags.cjs knows only the prefix "v" of this repo.
      if (row.prefix !== 'v') return;
      const numbers = row.tags.filter((t) => t.startsWith('v')).map(parseReleaseTag)
        .filter((p) => p && p.rc !== null && p.base === row.base).map((p) => p.rc);
      assert.equal(Math.max(0, ...numbers) + 1, row.next, 'parseReleaseTag');
    });
  }

  test('each script names the ignored tags in one log line', () => {
    const dir = makeRepo(['v1.3.0-rc1', 'v1.3.0-rc7-test', 'v1.3.0-rc9x']);
    const want = ['Ignored tags (not an exact RC tag): v1.3.0-rc7-test, v1.3.0-rc9x'];
    assert.deepEqual(withLog(() => release.findNextRCNumber(dir, 'v', '1.3.0')).log, want);
    assert.deepEqual(withLog(() => verify.findNextRCNumber(dir, 'v', '1.3.0')).log, want);
    assert.deepEqual(withLog(() => promote.findActiveRCSeries(dir, 'v')).log, want);
  });

  test('no log line when every RC tag is exact', () => {
    const dir = makeRepo(['v1.3.0-rc1', 'v1.3.0']);
    assert.deepEqual(withLog(() => release.findNextRCNumber(dir, 'v', '1.3.0')).log, []);
  });
});

describe('one final tag rule', () => {
  for (const [name, prefix, tags, want] of [
    ['prefix v', 'v', ['v1.2.0', 'v1.10.0', 'v2.0.0-rc1'], '1.10.0'],
    ['empty prefix ignores a v tag', '', ['1.2.0', 'v1.3.0'], '1.2.0'],
    ['empty prefix with v tags only', '', ['v1.3.0'], null],
    ['a second v after the prefix', 'v', ['v1.2.0', 'vv1.3.0'], '1.2.0'],
    ['text after the version', 'v', ['v1.2.0', 'v1.3.0-test'], '1.2.0'],
  ]) {
    test(name, () => {
      const dir = makeRepo(tags);
      assert.equal(release.findLastFinalTag(dir, prefix), want, 'release-on-main');
      assert.equal(promote.findLatestStableTag(dir, prefix), want === null ? null : prefix + want, 'promote-release');
    });
  }
});

describe('a git failure never reads as "tag absent"', () => {
  test('absent tag, present tag and a git failure are three results', () => {
    const dir = makeRepo(['v1.0.0']);
    const noRepo = mkTmpDir();

    assert.equal(verify.tagExists(dir, 'v1.0.0'), true);
    assert.equal(verify.tagExists(dir, 'v9.9.9'), false);
    assert.throws(() => verify.tagExists(noRepo, 'v1.0.0'), /not a git repository/);

    assert.equal(release.checkTagState('v1.0.0', dir), 'reachable');
    assert.equal(release.checkTagState('v9.9.9', dir), 'missing');
    assert.throws(() => release.checkTagState('v1.0.0', noRepo), /not a git repository/);

    assert.equal(promote.tagCommit('v1.0.0', dir), git(dir, 'rev-parse', 'HEAD'));
    assert.equal(promote.tagCommit('v9.9.9', dir), null);
    assert.throws(() => promote.tagCommit('v1.0.0', noRepo), /not a git repository/);
  });

  test('checkTagState: an unrelated history is unreachable, a failed ancestor check throws', () => {
    const dir = makeRepo(['v1.0.0']);
    git(dir, 'checkout', '-q', '--orphan', 'other');
    // HEAD has no commit yet, so git merge-base fails with status 128.
    assert.throws(() => release.checkTagState('v1.0.0', dir), /Not a valid object name|not a valid object name/);
    git(dir, '-c', 'user.name=t', '-c', 'user.email=t@example.com', 'commit', '-q', '--allow-empty', '-m', 'other');
    assert.equal(release.checkTagState('v1.0.0', dir), 'unreachable');
  });

  test('findNextRCNumber throws when git tag --list fails', () => {
    const noRepo = mkTmpDir();
    assert.throws(() => release.findNextRCNumber(noRepo, 'v', '1.3.0'), /not a git repository/);
    assert.throws(() => verify.findNextRCNumber(noRepo, 'v', '1.3.0'), /not a git repository/);
  });

  test('verify-release-intent exits 1 with the cause when git fetch fails', () => {
    const dir = makeRepo(['v1.0.0']);
    writeConfig(dir);
    git(dir, 'remote', 'add', 'origin', path.join(dir, 'no-such-repo.git'));
    const body = '<!-- release-notes-start -->\nFix.\n<!-- release-notes-end -->\n<!-- release-level:patch -->';
    const binDir = fakeGh(`case "$*" in
  *"--json labels"*) printf '%s' '{"labels":[{"name":"release:patch"}]}' ;;
  *) printf '%s' "$FAKE_BODY" ;;
esac`);
    const r = runScript('verify-release-intent.cjs', dir, binDir, { PR_NUMBER: '5', FAKE_BODY: JSON.stringify({ body }) });
    assert.equal(r.status, 1, r.stdout + r.stderr);
    assert.match(r.stderr, /Could not fetch tags/);
    assert.match(r.stderr, /no-such-repo\.git/);
    assert.doesNotMatch(r.stdout, /is available/);
  });
});

describe('a gh failure is reported with its cause', () => {
  test('release-on-main exits 1 when gh pr list fails', () => {
    const dir = makeRepo();
    writeConfig(dir);
    const r = runScript('release-on-main.cjs', dir, fakeGh('echo "HTTP 401: Bad credentials" >&2; exit 1'));
    assert.equal(r.status, 1, r.stdout);
    assert.match(r.stderr, /cannot look up the merged PR/);
    assert.match(r.stderr, /HTTP 401: Bad credentials/);
    assert.doesNotMatch(r.stdout, /Skipping release/);
  });

  test('release-on-main still skips with exit 0 when gh finds no PR', () => {
    const dir = makeRepo();
    writeConfig(dir);
    const r = runScript('release-on-main.cjs', dir, fakeGh("echo '[]'"));
    assert.equal(r.status, 0, r.stderr);
    assert.match(r.stdout, /No merged PR found for HEAD/);
  });

  test('verify-release-intent prints the gh error', () => {
    const r = runScript('verify-release-intent.cjs', makeRepo(), fakeGh('echo "HTTP 401: Bad credentials" >&2; exit 1'), { PR_NUMBER: '5' });
    assert.equal(r.status, 1);
    assert.match(r.stderr, /HTTP 401: Bad credentials[\s\S]*Could not read labels for PR #5/);
  });

  test('promote-release prints a gh error for RC notes, but not the normal "release not found"', () => {
    const dir = makeRepo();
    git(dir, '-c', 'user.name=t', '-c', 'user.email=t@example.com', 'tag', '--no-sign', '-a', 'v1.3.0-rc1', '-m', 'tag notes');
    const script = path.join(__dirname, '..', 'promote-release.cjs');
    const readNotes = (message) => spawnSync(process.execPath,
      ['-e', `console.log(require(${JSON.stringify(script)}).readAllRCNotes(['v1.3.0-rc1'], process.cwd()))`], {
        cwd: dir,
        encoding: 'utf8',
        env: { ...process.env, PATH: `${fakeGh(`echo "${message}" >&2; exit 1`)}${path.delimiter}${process.env.PATH}` },
      });

    const absent = readNotes('release not found');
    assert.match(absent.stdout, /tag notes/);
    assert.equal(absent.stderr, '');

    const broken = readNotes('HTTP 401: Bad credentials');
    assert.match(broken.stdout, /tag notes/);
    assert.match(broken.stderr, /HTTP 401: Bad credentials/);
  });

  test('a failed auto-merge request prints the cause and does not fail the release PR', () => {
    const base = mkTmpDir();
    git(base, 'init', '-q', '--bare', 'origin.git');
    const dir = makeRepo();
    git(dir, 'remote', 'add', 'origin', path.join(base, 'origin.git'));
    const binDir = fakeGh('if [ "$2" = merge ]; then echo "Pull request is in clean status" >&2; exit 1; fi');
    const originalPath = process.env.PATH;
    process.env.PATH = `${binDir}${path.delimiter}${originalPath}`;
    try {
      const { log } = withLog(() => release.pushFilesViaPR(dir, 'main', 'release/v1.2.3', 'chore(release): 1.2.3'));
      assert.match(log.join('\n'), /auto-merge not enabled for release\/v1\.2\.3:[\s\S]*Pull request is in clean status/);
    } finally {
      process.env.PATH = originalPath;
    }
  });
});
