'use strict';

/**
 * Release commits of promote-release.cjs: the tag target with
 * versionFile.releaseCommit on and off, the refusal of a bad switch pair, and
 * the RC notes when the RC release has an empty body.
 *
 * Each test runs the real script in a temp clone of a real bare remote. git is
 * real. `gh` is a fake executable that logs its arguments.
 */

const { test, describe } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync, spawnSync } = require('node:child_process');

const release = require('../release-on-main.cjs');
const { RELEASE_SOURCE_TRAILER, resolveSourceCommit } = require('../promote-release.cjs');

const SCRIPT = path.join(__dirname, '..', 'promote-release.cjs');

const BAD_PAIR = 'config: version.versionFile.releaseCommit = true needs version.versionFile.enabled = true ' +
  'and version.tag.enabled = true. Set both to true, or set releaseCommit to false';

const FILES = {
  'plugin.json': (v) => `{\n  "name": "x",\n  "version": "${v}"\n}\n`,
  VERSION: (v) => `${v}\n`,
};

function git(cwd, ...args) {
  return execFileSync('git', args, { cwd, encoding: 'utf8', stdio: 'pipe' }).trim();
}

/**
 * Bare remote and clone with stable tag v1.0.0 and RC tag v1.0.1-rc1. main has
 * one commit after the RC source commit. With rcReleaseCommit, the RC tag is on
 * a release commit, as release-on-main.cjs makes it. `config` holds raw TOML
 * values, and a missing value leaves its line out.
 */
function setup({ config = {}, file = 'plugin.json', fileType = 'plugin.json', rcReleaseCommit = false } = {}) {
  const base = fs.mkdtempSync(path.join(os.tmpdir(), 'promote-release-commit-'));
  const bare = path.join(base, 'origin.git');
  const repo = path.join(base, 'work');
  git(base, 'init', '-q', '--bare', bare);
  git(bare, 'symbolic-ref', 'HEAD', 'refs/heads/main');
  git(base, 'clone', '-q', bare, repo);
  git(repo, 'checkout', '-q', '-B', 'main');
  for (const [k, v] of [['user.email', 'test@example.com'], ['user.name', 'Test'],
    ['commit.gpgsign', 'false'], ['tag.gpgsign', 'false']]) git(repo, 'config', k, v);

  const { tag = 'true', versionFile = 'true', releaseCommit, method } = config;
  const lines = ['[version]'];
  if (method) lines.push(`method = "${method}"`);
  lines.push('[version.tag]', `enabled = ${tag}`, 'prefix = "v"');
  if (versionFile !== null) {
    lines.push('[version.versionFile]', `enabled = ${versionFile}`, `path = "${file}"`);
    if (fileType) lines.push(`fileType = "${fileType}"`);
    if (releaseCommit !== undefined) lines.push(`releaseCommit = ${releaseCommit}`);
  }
  fs.mkdirSync(path.join(repo, '.sdlc-v2'));
  fs.writeFileSync(path.join(repo, '.sdlc-v2', 'config.toml'), `${lines.join('\n')}\n`);
  fs.writeFileSync(path.join(repo, file), FILES[file]('1.0.0'));
  git(repo, 'add', '-A');
  git(repo, 'commit', '-q', '-m', 'initial');
  git(repo, 'tag', '-a', 'v1.0.0', '-m', 'v1.0.0');

  git(repo, 'commit', '-q', '--allow-empty', '-m', 'feat: x');
  const sourceSha = git(repo, 'rev-parse', 'HEAD');
  const rcSha = rcReleaseCommit
    ? release.createReleaseCommit({
      repoRoot: repo, parentSha: sourceSha, filePath: file,
      fileType: fileType || 'version-file', version: '1.0.1-rc1', tag: 'v1.0.1-rc1',
    })
    : sourceSha;
  git(repo, 'tag', '-a', 'v1.0.1-rc1', '-m', 'rc tag notes', rcSha);
  git(repo, 'commit', '-q', '--allow-empty', '-m', 'docs: after the RC');
  git(repo, 'push', '-q', 'origin', 'main', '--tags');

  const ghLog = path.join(base, 'gh.log');
  const bin = path.join(base, 'bin');
  fs.mkdirSync(bin);
  // `release view` exits 0 and prints FAKE_RC_BODY: a release, empty by default.
  fs.writeFileSync(path.join(bin, 'gh'), `#!/bin/sh
echo "$@" >> "${ghLog}"
if [ "$1 $2" = "release view" ]; then printf '%s\\n' "$FAKE_RC_BODY"; fi
exit 0
`);
  fs.chmodSync(path.join(bin, 'gh'), 0o755);
  return { bare, repo, bin, ghLog, file, sourceSha, rcSha, mainSha: git(bare, 'rev-parse', 'main') };
}

function promote(ctx, env = {}) {
  const r = spawnSync(process.execPath, [SCRIPT, 'patch'], {
    cwd: ctx.repo,
    encoding: 'utf8',
    env: {
      ...process.env,
      PATH: `${ctx.bin}${path.delimiter}${process.env.PATH}`,
      LEVEL: '',
      RELEASE_BRANCH: 'main',
      GITHUB_REF_NAME: 'main',
      FAKE_RC_BODY: '',
      ...env,
    },
  });
  return { ...r, gh: fs.existsSync(ctx.ghLog) ? fs.readFileSync(ctx.ghLog, 'utf8') : '' };
}

/** Assert that the pushed v1.0.1 is one release commit on the RC commit. Returns its SHA. */
function assertReleaseCommit(ctx) {
  const tagSha = git(ctx.bare, 'rev-parse', 'v1.0.1^{commit}');
  assert.equal(git(ctx.bare, 'log', '-1', '--format=%P', tagSha), ctx.rcSha, 'parent');
  assert.equal(git(ctx.bare, 'log', '-1', '--format=%s', tagSha), 'release: v1.0.1');
  assert.equal(
    git(ctx.bare, 'log', '-1', `--format=%(trailers:key=${RELEASE_SOURCE_TRAILER},valueonly)`, tagSha), ctx.rcSha, 'trailer');
  assert.equal(git(ctx.bare, 'diff', '--name-only', ctx.rcSha, tagSha), ctx.file);
  assert.equal(git(ctx.bare, 'show', `${tagSha}:${ctx.file}`), FILES[ctx.file]('1.0.1').trim());
  return tagSha;
}

function assertBookkeeping(ctx, ref = 'main') {
  assert.equal(git(ctx.bare, 'log', '-1', '--format=%s', ref), 'chore(release): promote v1.0.1');
  assert.equal(git(ctx.bare, 'rev-parse', `${ref}^`), ctx.mainSha);
  assert.equal(git(ctx.bare, 'show', `${ref}:${ctx.file}`), FILES[ctx.file]('1.0.1').trim());
}

describe('releaseCommit = true', () => {
  test('RC on a plain commit: the final tag goes on a release commit on top of it', () => {
    const ctx = setup({ config: { releaseCommit: 'true' } });
    const r = promote(ctx);
    assert.equal(r.status, 0, r.stderr);
    const tagSha = assertReleaseCommit(ctx);
    assertBookkeeping(ctx);
    assert.ok(r.stdout.includes(`Tag v1.0.1 created at ${tagSha} and pushed.`), r.stdout);
    assert.equal(git(ctx.repo, 'status', '--porcelain'), '');
  });

  test('RC on a release commit: the chain goes back to the main commit', () => {
    const ctx = setup({ config: { releaseCommit: 'true' }, rcReleaseCommit: true });
    assert.notEqual(ctx.rcSha, ctx.sourceSha);
    const r = promote(ctx);
    assert.equal(r.status, 0, r.stderr);
    assert.equal(resolveSourceCommit(assertReleaseCommit(ctx), ctx.bare), ctx.sourceSha);
    assertBookkeeping(ctx);
  });

  test('no fileType: the version file is plain text', () => {
    const ctx = setup({ config: { releaseCommit: 'true' }, file: 'VERSION', fileType: '' });
    const r = promote(ctx);
    assert.equal(r.status, 0, r.stderr);
    assertReleaseCommit(ctx);
    assertBookkeeping(ctx);
  });

  test('method "pr": main does not change, and the tag still goes on a release commit', () => {
    const ctx = setup({ config: { releaseCommit: 'true', method: 'pr' } });
    const r = promote(ctx);
    assert.equal(r.status, 0, r.stderr);
    assertReleaseCommit(ctx);
    assert.equal(git(ctx.bare, 'rev-parse', 'main'), ctx.mainSha);
    assertBookkeeping(ctx, 'release/v1.0.1');
  });

  test('an unknown fileType exits 1 before any write', () => {
    const ctx = setup({ config: { releaseCommit: 'true' }, file: 'VERSION', fileType: 'other' });
    const r = promote(ctx);
    assert.equal(r.status, 1);
    assert.match(r.stderr, /^config: unknown version file type "other"\. Set version\.versionFile\.fileType to one of: package\.json,/);
    assert.equal(git(ctx.bare, 'rev-parse', 'main'), ctx.mainSha);
    assert.equal(git(ctx.bare, 'tag', '--list', 'v1.0.1'), '');
    assert.equal(git(ctx.repo, 'tag', '--list', 'v1.0.1'), '');
    assert.doesNotMatch(r.gh, /release create/);
  });
});

describe('releaseCommit off', () => {
  for (const [name, config] of [
    ['false', { releaseCommit: 'false' }],
    ['an absent key', {}],
    ['the string "true"', { releaseCommit: '"true"' }],
    ['no versionFile table', { versionFile: null }],
  ]) {
    test(`${name}: the final tag goes on the RC commit`, () => {
      const ctx = setup({ config });
      const r = promote(ctx);
      assert.equal(r.status, 0, r.stderr);
      assert.equal(git(ctx.bare, 'rev-parse', 'v1.0.1^{commit}'), ctx.rcSha);
    });
  }
});

describe('releaseCommit = true with a switch off', () => {
  for (const [name, pair] of [
    ['versionFile off', { versionFile: 'false' }],
    ['tag off', { tag: 'false' }],
    ['releases off', { tag: 'false', versionFile: 'false' }],
  ]) {
    test(`${name}: exits 1 before any write`, () => {
      const ctx = setup({ config: { ...pair, releaseCommit: 'true' } });
      const r = promote(ctx);
      assert.equal(r.status, 1);
      assert.equal(r.stderr.trim(), BAD_PAIR);
      assert.equal(git(ctx.bare, 'rev-parse', 'main'), ctx.mainSha);
      assert.equal(git(ctx.bare, 'tag', '--list', 'v1.0.1'), '');
      assert.equal(git(ctx.repo, 'status', '--porcelain'), '');
      assert.equal(r.gh, '');
    });
  }
});

describe('RC notes', () => {
  test('an RC release with an empty body: the notes come from the tag message', () => {
    const ctx = setup();
    const r = promote(ctx);
    assert.equal(r.status, 0, r.stderr);
    assert.match(r.gh, /release view v1\.0\.1-rc1/);
    assert.match(git(ctx.bare, 'tag', '-l', '--format=%(contents)', 'v1.0.1'), /rc tag notes/);
  });

  test('an RC release with a body: the body wins over the tag message', () => {
    const ctx = setup();
    const r = promote(ctx, { FAKE_RC_BODY: 'release body notes' });
    assert.equal(r.status, 0, r.stderr);
    const message = git(ctx.bare, 'tag', '-l', '--format=%(contents)', 'v1.0.1');
    assert.match(message, /release body notes/);
    assert.doesNotMatch(message, /rc tag notes/);
  });
});
