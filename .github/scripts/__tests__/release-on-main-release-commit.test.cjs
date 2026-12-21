'use strict';

/**
 * Release commits of release-on-main.cjs: the releaseCommit switch, the
 * helpers that build and follow a release commit, and the chain rule of
 * checkTagState and collectNotesSinceTag. The git tests use real repos.
 */

const { test, describe } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync, spawnSync } = require('node:child_process');

const {
  RELEASE_SOURCE_TRAILER,
  RELEASE_CHAIN_MAX_HOPS,
  checkTagState,
  collectNotesSinceTag,
  createReleaseCommit,
  readVersionConfig,
  replaceVersion,
  resolveSourceCommit,
} = require('../release-on-main.cjs');

const SCRIPT_PATH = path.join(__dirname, '..', 'release-on-main.cjs');

const BAD_PAIR = 'config: version.versionFile.releaseCommit = true needs version.versionFile.enabled = true ' +
  'and version.tag.enabled = true. Set both to true, or set releaseCommit to false';

function mkTmpDir() {
  return fs.mkdtempSync(path.join(os.tmpdir(), 'rom-release-commit-'));
}

function gitRaw(cwd, args, opts = {}) {
  return execFileSync('git', args, { cwd, encoding: 'utf8', stdio: 'pipe', ...opts });
}

function git(cwd, ...args) {
  return gitRaw(cwd, args).trim();
}

/** A repo on main with one commit: file.txt and an executable version file. */
function makeRepo(versionFile = 'pkg/plugin.json', content = '{\n  "name": "x",\n  "version": "1.0.0"\n}') {
  const dir = mkTmpDir();
  git(dir, 'init', '-q');
  git(dir, 'checkout', '-q', '-b', 'main');
  git(dir, 'config', 'user.email', 'test@example.com');
  git(dir, 'config', 'user.name', 'Test');
  fs.writeFileSync(path.join(dir, 'file.txt'), 'x\n');
  fs.mkdirSync(path.dirname(path.join(dir, versionFile)), { recursive: true });
  fs.writeFileSync(path.join(dir, versionFile), content);
  fs.chmodSync(path.join(dir, versionFile), 0o755);
  git(dir, 'add', '-A');
  git(dir, 'commit', '-q', '-m', 'initial');
  return dir;
}

function commit(dir, message, opts) {
  gitRaw(dir, ['commit', '-q', '--allow-empty', '-F', '-'], { input: message, ...opts });
  return git(dir, 'rev-parse', 'HEAD');
}

function releaseCommit(dir, parentSha, version, over = {}) {
  return createReleaseCommit({
    repoRoot: dir, parentSha, filePath: 'pkg/plugin.json', fileType: 'plugin.json',
    version, tag: `v${version}`, ...over,
  });
}

/** Run fn with a fake gh that logs one argument per line and prints []. Returns the arguments. */
function ghArgs(fn) {
  const binDir = mkTmpDir();
  const log = path.join(binDir, 'gh.log');
  fs.writeFileSync(path.join(binDir, 'gh'), `#!/bin/sh\nprintf '%s\\n' "$@" >> "${log}"\necho '[]'\n`);
  fs.chmodSync(path.join(binDir, 'gh'), 0o755);
  const originalPath = process.env.PATH;
  process.env.PATH = `${binDir}${path.delimiter}${originalPath}`;
  try {
    fn();
  } finally {
    process.env.PATH = originalPath;
  }
  return fs.readFileSync(log, 'utf8').split('\n');
}

function writeConfig({ tag = true, versionFile = true, releaseCommit: rc }) {
  const dir = mkTmpDir();
  fs.mkdirSync(path.join(dir, '.sdlc-v2'));
  const lines = [
    '[version]', '[version.tag]', `enabled = ${tag}`,
    '[version.versionFile]', `enabled = ${versionFile}`, 'path = "package.json"', 'fileType = "package.json"',
  ];
  if (rc !== undefined) lines.push(`releaseCommit = ${rc}`);
  fs.writeFileSync(path.join(dir, '.sdlc-v2', 'config.toml'), `${lines.join('\n')}\n`);
  return dir;
}

describe('versionFile.releaseCommit', () => {
  for (const [name, value, want] of [
    ['the bool true', 'true', true],
    ['the bool false', 'false', false],
    ['the string "true"', '"true"', false],
    ['the number 1', '1', false],
    ['an absent key', undefined, false],
  ]) {
    test(`${name} reads as ${want}`, () => {
      assert.equal(readVersionConfig(writeConfig({ releaseCommit: value })).versionFile.releaseCommit, want);
    });
  }

  test('an absent versionFile table reads as false', () => {
    const dir = mkTmpDir();
    fs.mkdirSync(path.join(dir, '.sdlc-v2'));
    fs.writeFileSync(path.join(dir, '.sdlc-v2', 'config.toml'), '[version.tag]\nenabled = true\n');
    assert.equal(readVersionConfig(dir).versionFile.releaseCommit, false);
  });

  for (const [name, pair] of [
    ['versionFile off', { versionFile: false }],
    ['tag off', { tag: false }],
    ['releases off', { tag: false, versionFile: false }],
  ]) {
    test(`the script exits 1 for true with ${name}`, () => {
      const cwd = writeConfig({ ...pair, releaseCommit: 'true' });
      const r = spawnSync(process.execPath, [SCRIPT_PATH], {
        cwd, encoding: 'utf8', env: { ...process.env, GITHUB_REF_NAME: 'main' },
      });
      assert.equal(r.status, 1);
      assert.equal(r.stderr.trim(), BAD_PAIR);
      assert.equal(r.stdout, '');
    });
  }
});

describe('replaceVersion', () => {
  for (const [name, type, before, after] of [
    ['package.json', 'package.json', '{\n  "version": "1.0.0",\n  "name": "x"\n}\n', '{\n  "version": "2.0.0-rc1",\n  "name": "x"\n}\n'],
    ['plugin.json, version last, no final newline', 'plugin.json', '{"name":"x","version":"1.0.0"}', '{"name":"x","version":"2.0.0-rc1"}'],
    ['cargo.toml, only the first version', 'cargo.toml', '[package]\nversion = "1.0.0"\n[dependencies.a]\nversion = "3"\n', '[package]\nversion = "2.0.0-rc1"\n[dependencies.a]\nversion = "3"\n'],
    ['cargo.toml, version last, no final newline', 'cargo.toml', '[package]\nname = "x"\nversion = "1.0.0"', '[package]\nname = "x"\nversion = "2.0.0-rc1"'],
    ['pyproject.toml, version last, no final newline', 'pyproject.toml', '[project]\nversion = "1.0.0"', '[project]\nversion = "2.0.0-rc1"'],
    ['pubspec.yaml', 'pubspec.yaml', 'version: 1.0.0+3\nname: x\n', 'version: 2.0.0-rc1\nname: x\n'],
    ['pubspec.yaml, version last, no final newline', 'pubspec.yaml', 'name: x\nversion: 1.0.0', 'name: x\nversion: 2.0.0-rc1'],
    ['version-file', 'version-file', '1.0.0\n', '2.0.0-rc1\n'],
    ['version-file, no final newline', 'version-file', '1.0.0', '2.0.0-rc1\n'],
    ['a file type in upper case', 'Cargo.toml', 'version = "1.0.0"\n', 'version = "2.0.0-rc1"\n'],
    ['content that already has the version', 'package.json', '{"version":"2.0.0-rc1"}', '{"version":"2.0.0-rc1"}'],
  ]) {
    test(name, () => assert.equal(replaceVersion(before, type, '2.0.0-rc1'), after));
  }

  for (const type of ['go.mod', '', undefined, 'constructor']) {
    test(`throws for the file type ${JSON.stringify(type)}`, () => {
      assert.throws(() => replaceVersion('1.0.0\n', type, '2.0.0'), /unknown version file type/);
    });
  }

  for (const [type, content] of [
    ['package.json', '{"name":"x"}'],
    ['plugin.json', '{"version":""}'],
    ['cargo.toml', '[package]\nname = "x"\n'],
    ['pyproject.toml', '[project]\ndynamic = ["version"]\n'],
    ['pubspec.yaml', 'version:\nname: x\n'],
    ['version-file', ' \n'],
  ]) {
    test(`throws for ${type} content with no version`, () => {
      assert.throws(() => replaceVersion(content, type, '2.0.0'), /no version found/);
    });
  }

  test('throws when the first JSON version key is nested', () => {
    for (const content of ['{"a":{"version":"1"}}', '{"a":{"version":"1"},"version":"1.0.0"}']) {
      assert.throws(() => replaceVersion(content, 'package.json', '2.0.0'), /not the top-level one/);
    }
  });
});

describe('createReleaseCommit', () => {
  test('changes only the version file on top of parentSha, with the same mode', () => {
    const dir = makeRepo();
    const parent = git(dir, 'rev-parse', 'HEAD');
    // main moves on, and the checkout is dirty: neither may reach the commit.
    fs.writeFileSync(path.join(dir, 'later.txt'), 'y\n');
    git(dir, 'add', 'later.txt');
    const head = commit(dir, 'later');
    fs.writeFileSync(path.join(dir, 'file.txt'), 'staged\n');
    git(dir, 'add', 'file.txt');
    fs.writeFileSync(path.join(dir, 'pkg', 'plugin.json'), 'dirty');
    const status = gitRaw(dir, ['status', '--porcelain']);

    const sha = releaseCommit(dir, parent, '1.1.0-rc1');

    assert.equal(git(dir, 'log', '-1', '--format=%P', sha), parent);
    assert.equal(git(dir, 'log', '-1', '--format=%B', sha), `release: v1.1.0-rc1\n\nSdlc-Release-Source: ${parent}`);
    assert.match(git(dir, 'diff-tree', '-r', parent, sha), /^:100755 100755 \w+ \w+ M\tpkg\/plugin\.json$/);
    assert.equal(gitRaw(dir, ['show', `${sha}:pkg/plugin.json`]), '{\n  "name": "x",\n  "version": "1.1.0-rc1"\n}');

    assert.equal(git(dir, 'rev-parse', 'HEAD'), head);
    assert.equal(git(dir, 'symbolic-ref', 'HEAD'), 'refs/heads/main');
    assert.equal(gitRaw(dir, ['status', '--porcelain']), status);
    assert.equal(fs.readFileSync(path.join(dir, 'pkg', 'plugin.json'), 'utf8'), 'dirty');
  });

  test('writes the full sha in the trailer for a short parentSha', () => {
    const dir = makeRepo();
    const parent = git(dir, 'rev-parse', 'HEAD');
    const sha = releaseCommit(dir, parent.slice(0, 10), '1.1.0');
    assert.equal(resolveSourceCommit(sha, dir), parent);
  });

  test('takes special characters in the path as plain text', () => {
    for (const filePath of ['-p$(touch PWNED).json', 'a,b "é*.json', './pkg/plugin.json']) {
      const dir = makeRepo(filePath, '{"version":"1.0.0"}\n');
      const sha = releaseCommit(dir, 'HEAD', '1.1.0', { filePath });
      const changed = gitRaw(dir, ['diff-tree', '-r', '-z', '--name-only', 'HEAD', sha]);
      assert.equal(changed, `${path.posix.normalize(filePath)}\0`);
      assert.equal(fs.existsSync(path.join(dir, 'PWNED')), false);
    }
  });

  test('throws when the parent has no such file', () => {
    const dir = makeRepo();
    for (const filePath of ['nope.json', 'pkg']) {
      assert.throws(() => releaseCommit(dir, 'HEAD', '1.1.0', { filePath }), /is not a regular file in commit/);
    }
  });
});

describe('resolveSourceCommit', () => {
  test('returns the input sha for a commit with no trailer', () => {
    const dir = makeRepo();
    const sha = git(dir, 'rev-parse', 'HEAD');
    assert.equal(resolveSourceCommit(sha, dir), sha);
  });

  test('follows the maximum number of hops, and throws for one more', () => {
    const dir = makeRepo();
    const source = git(dir, 'rev-parse', 'HEAD');
    let sha = source;
    for (let i = 1; i <= RELEASE_CHAIN_MAX_HOPS; i++) {
      sha = releaseCommit(dir, sha, `1.1.0-rc${i}`);
      assert.equal(resolveSourceCommit(sha, dir), source, `${i} hops`);
    }
    sha = releaseCommit(dir, sha, '1.1.0');
    assert.throws(() => resolveSourceCommit(sha, dir), /more than 5 hops/);
  });

  test('throws for a trailer that is not exactly one full sha', () => {
    const dir = makeRepo();
    const full = git(dir, 'rev-parse', 'HEAD');
    for (const values of [['abc123'], ['--output=x'], [full, full]]) {
      const trailers = values.map((v) => `${RELEASE_SOURCE_TRAILER}: ${v}`).join('\n');
      const sha = commit(dir, `release: v1\n\n${trailers}\n`);
      assert.throws(() => resolveSourceCommit(sha, dir), /bad Sdlc-Release-Source trailer/);
    }
  });

  test('throws when git fails, also for a source commit that is not in the repo', () => {
    const dir = makeRepo();
    const sha = commit(dir, `release: v1\n\n${RELEASE_SOURCE_TRAILER}: ${'a'.repeat(40)}\n`);
    assert.throws(() => resolveSourceCommit(sha, dir), /bad object/);
    assert.throws(() => resolveSourceCommit(sha, mkTmpDir()), /not a git repository/);
  });
});

describe('chain rule', () => {
  test('checkTagState: a tag on a release commit off main is reachable', () => {
    const dir = makeRepo();
    const rc = releaseCommit(dir, 'HEAD', '1.1.0-rc1');
    git(dir, 'tag', '-a', 'v1.1.0-rc1', '-m', 'rc', rc);
    git(dir, 'tag', '-a', 'v1.1.0', '-m', 'final', releaseCommit(dir, rc, '1.1.0'));
    // main moves on, so HEAD is not an ancestor of the tag commit either.
    commit(dir, 'later');
    assert.equal(checkTagState('v1.1.0-rc1', dir), 'reachable');
    assert.equal(checkTagState('v1.1.0', dir), 'reachable');
  });

  test('checkTagState: a release commit whose source is off main is unreachable', () => {
    const dir = makeRepo();
    git(dir, 'checkout', '-q', '-b', 'side');
    const side = commit(dir, 'side');
    git(dir, 'checkout', '-q', 'main');
    commit(dir, 'later');
    git(dir, 'tag', '-a', 'v1.1.0', '-m', 'final', releaseCommit(dir, side, '1.1.0'));
    assert.equal(checkTagState('v1.1.0', dir), 'unreachable');
  });

  test('collectNotesSinceTag dates the window from the source commit', () => {
    const dir = makeRepo();
    const source = commit(dir, 'merge', {
      env: { ...process.env, GIT_COMMITTER_DATE: '2020-01-02T03:04:05+00:00' },
    });
    git(dir, 'tag', '-a', 'v1.1.0', '-m', 'final', releaseCommit(dir, source, '1.1.0'));
    const args = ghArgs(() => collectNotesSinceTag(dir, 'v1.1.0'));
    const search = args.find((a) => a.startsWith('merged:>='));
    assert.equal(Date.parse(search.slice('merged:>='.length)), Date.parse('2020-01-02T03:04:05Z'));
  });
});
