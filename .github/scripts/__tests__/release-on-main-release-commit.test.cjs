'use strict';

/**
 * Release commits of release-on-main.cjs: the releaseCommit switch, the
 * helpers that build and follow a release commit, and the chain rule of
 * checkTagState and collectNotesSinceTag, and the tag target of each release
 * kind. The git tests use real repos.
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
  findRcTagForSource,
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
      assert.throws(() => replaceVersion('1.0.0\n', type, '2.0.0'),
        /unknown version file type.*version\.versionFile\.fileType to one of: package\.json, .*version-file$/);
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

  test('throws with the path, the cause and the config key when the path is not a regular file', () => {
    const dir = makeRepo();
    fs.symlinkSync('plugin.json', path.join(dir, 'pkg', 'link.json'));
    git(dir, 'add', '-A');
    git(dir, 'update-index', '--add', '--cacheinfo', `160000,${git(dir, 'rev-parse', 'HEAD')},sub`);
    commit(dir, 'link and submodule');
    for (const [filePath, cause] of [
      ['nope.json', 'does not exist in commit'],
      ['pkg', 'is a folder, not a regular file, in commit'],
      ['pkg/link.json', 'is a symlink, not a regular file, in commit'],
      ['sub', 'is a submodule, not a regular file, in commit'],
    ]) {
      assert.throws(() => releaseCommit(dir, 'HEAD', '1.1.0', { filePath }), (err) => {
        assert.ok(err.message.includes(`"${filePath}" ${cause}`), err.message);
        assert.match(err.message, /version\.versionFile\.path/);
        return true;
      });
    }
  });

  for (const [name, content, cause] of [
    ['no version', '{"name":"x"}', /no version found/],
    ['a nested first version', '{"a":{"version":"1"}}', /not the top-level one/],
    ['bad JSON', '{"version":"1.0.0"', /JSON/],
  ]) {
    test(`names the path and the config keys for content with ${name}`, () => {
      const dir = makeRepo('pkg/plugin.json', content);
      assert.throws(() => releaseCommit(dir, 'HEAD', '1.1.0'), (err) => {
        assert.match(err.message, /cannot set the version in "pkg\/plugin\.json" of commit [0-9a-f]{40}/);
        assert.match(err.message, /version\.versionFile\.path and version\.versionFile\.fileType/);
        assert.match(err.message, cause);
        return true;
      });
    });
  }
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
    assert.throws(() => resolveSourceCommit(sha, dir), { code: 'TOO_MANY_HOPS', message: /more than 5 hops.*Check the Sdlc-Release-Source trailer/ });
  });

  test('throws for a trailer that is not exactly one full sha', () => {
    const dir = makeRepo();
    const full = git(dir, 'rev-parse', 'HEAD');
    for (const values of [['abc123'], ['--output=x'], [full, full]]) {
      const trailers = values.map((v) => `${RELEASE_SOURCE_TRAILER}: ${v}`).join('\n');
      const sha = commit(dir, `release: v1\n\n${trailers}\n`);
      assert.throws(() => resolveSourceCommit(sha, dir), { code: 'BAD_TRAILER', message: /bad Sdlc-Release-Source trailer/ });
    }
  });

  test('throws when git fails, also for a source commit that is not in the repo', () => {
    const dir = makeRepo();
    const sha = commit(dir, `release: v1\n\n${RELEASE_SOURCE_TRAILER}: ${'a'.repeat(40)}\n`);
    assert.throws(() => resolveSourceCommit(sha, dir), (err) => {
      assert.match(err.message, /bad object/);
      assert.ok(!['BAD_TRAILER', 'TOO_MANY_HOPS'].includes(err.code), `code ${err.code}`);
      return true;
    });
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

describe('a tag with a bad release chain is named in the error', () => {
  function badTag(dir, tag) {
    git(dir, 'tag', '-a', tag, '-m', 'x', commit(dir, `release: ${tag}\n\n${RELEASE_SOURCE_TRAILER}: abc\n`));
  }

  test('checkTagState and collectNotesSinceTag', () => {
    const dir = makeRepo();
    badTag(dir, 'v1.1.0');
    const want = /source commit of tag v1\.1\.0: .*bad Sdlc-Release-Source trailer.*Check the/;
    assert.throws(() => checkTagState('v1.1.0', dir), want);
    assert.throws(() => collectNotesSinceTag(dir, 'v1.1.0'), want);
  });

  test('collectNotesSinceTag tells an absent tag from a git failure', () => {
    assert.throws(() => collectNotesSinceTag(makeRepo(), 'v9.9.9'), /cannot read date of tag v9\.9\.9: the tag does not exist/);
    assert.throws(() => collectNotesSinceTag(mkTmpDir(), 'v9.9.9'), /not a git repository/);
  });
});

describe('findRcTagForSource', () => {
  /** Tag a new release commit on parent. Returns its SHA. */
  function tagRc(dir, parent, version, tag = `v${version}`) {
    const sha = releaseCommit(dir, parent, version, { tag });
    git(dir, 'tag', '-a', tag, '-m', 'rc', sha);
    return sha;
  }

  test('finds the RC tag made from the merge commit, and null for another merge', () => {
    const dir = makeRepo();
    const first = git(dir, 'rev-parse', 'HEAD');
    tagRc(dir, first, '1.0.1-rc1');
    const second = commit(dir, 'second');
    tagRc(dir, second, '1.0.1-rc2');
    const third = commit(dir, 'third');
    assert.equal(findRcTagForSource(dir, 'v', '1.0.1', first), 'v1.0.1-rc1');
    assert.equal(findRcTagForSource(dir, 'v', '1.0.1', second), 'v1.0.1-rc2');
    assert.equal(findRcTagForSource(dir, 'v', '1.0.1', third), null);
  });

  test('ignores another base, another prefix, a final tag and a name that is not an exact RC tag', () => {
    const dir = makeRepo();
    const head = git(dir, 'rev-parse', 'HEAD');
    assert.equal(findRcTagForSource(dir, 'v', '1.0.1', head), null, 'no tags');
    for (const tag of ['v1.0.10-rc1', 'x1.0.1-rc1', 'v1.0.1', 'v1.0.1-rc7-test', 'v1.0.1-rc']) {
      tagRc(dir, head, '1.0.1-rc1', tag);
    }
    assert.equal(findRcTagForSource(dir, 'v', '1.0.1', head), null);
  });

  test('ignores a tag directly on the merge commit', () => {
    const dir = makeRepo();
    git(dir, 'tag', '-a', 'v1.0.1-rc1', '-m', 'rc');
    assert.equal(findRcTagForSource(dir, 'v', '1.0.1', git(dir, 'rev-parse', 'HEAD')), null);
  });

  test('skips a tag with a bad trailer, names it, and still finds the good one', () => {
    const dir = makeRepo();
    const head = git(dir, 'rev-parse', 'HEAD');
    tagRc(dir, head, '1.0.1-rc1');
    git(dir, 'tag', '-a', 'v1.0.1-rc2', '-m', 'x', commit(dir, `release: x\n\n${RELEASE_SOURCE_TRAILER}: abc\n`));
    const log = [];
    const original = console.log;
    console.log = (line) => log.push(line);
    try {
      assert.equal(findRcTagForSource(dir, 'v', '1.0.1', head), 'v1.0.1-rc1');
    } finally {
      console.log = original;
    }
    assert.equal(log.length, 1);
    assert.match(log[0], /^WARNING: skipped an RC tag: .*tag v1\.0\.1-rc2: .*bad Sdlc-Release-Source trailer/);
  });

  test('a git failure in the chain throws: a null would make a second RC for the merge', () => {
    const dir = makeRepo();
    const head = git(dir, 'rev-parse', 'HEAD');
    git(dir, 'tag', '-a', 'v1.0.1-rc1', '-m', 'x', commit(dir, `release: x\n\n${RELEASE_SOURCE_TRAILER}: ${'a'.repeat(40)}\n`));
    assert.throws(() => findRcTagForSource(dir, 'v', '1.0.1', head), /v1\.0\.1-rc1[\s\S]*bad object/);
  });

  test('returns the highest RC number', () => {
    const dir = makeRepo();
    const head = git(dir, 'rev-parse', 'HEAD');
    for (const n of [2, 10, 9]) tagRc(dir, head, `1.0.1-rc${n}`);
    assert.equal(findRcTagForSource(dir, 'v', '1.0.1', head), 'v1.0.1-rc10');
  });
});

describe('tag target in the release flow', () => {
  /** A clone at version 1.0.0 with a bare origin and a release config. */
  function makeReleaseRepo({ method = 'push', releaseCommit: rc = true, fileType = 'plugin.json', content = '{"version":"1.0.0"}\n' } = {}) {
    const dir = makeRepo('pkg/plugin.json', content);
    fs.mkdirSync(path.join(dir, '.sdlc-v2'));
    fs.writeFileSync(path.join(dir, '.sdlc-v2', 'config.toml'), [
      '[version]', `method = "${method}"`,
      '[version.tag]', 'enabled = true', 'prefix = "v"',
      '[version.versionFile]', 'enabled = true', 'path = "pkg/plugin.json"',
      ...(fileType ? [`fileType = "${fileType}"`] : []), `releaseCommit = ${rc}`, '',
    ].join('\n'));
    git(dir, 'add', '-A');
    const mergeSha = commit(dir, 'merge');
    const origin = mkTmpDir();
    git(origin, 'init', '-q', '--bare');
    git(dir, 'remote', 'add', 'origin', origin);
    git(dir, 'push', '-q', 'origin', 'main');
    git(dir, 'fetch', '-q', 'origin');
    return { dir, origin, mergeSha };
  }

  /** Run the script as CI does. The fake gh returns one merged PR with the label. */
  function runScript(dir, label) {
    const binDir = mkTmpDir();
    const prs = JSON.stringify([{ number: 7, body: '', labels: [{ name: label }] }]);
    fs.writeFileSync(path.join(binDir, 'gh'), `#!/bin/sh\n[ "$1 $2" = "pr list" ] && echo '${prs}'\nexit 0\n`);
    fs.chmodSync(path.join(binDir, 'gh'), 0o755);
    return spawnSync(process.execPath, [SCRIPT_PATH], {
      cwd: dir,
      encoding: 'utf8',
      env: { ...process.env, GITHUB_REF_NAME: 'main', PATH: `${binDir}${path.delimiter}${process.env.PATH}` },
    });
  }

  function refs(dir) {
    return git(dir, 'for-each-ref', '--format=%(refname) %(objectname)').split('\n');
  }

  function assertReleaseCommit(origin, tag, mergeSha, content) {
    assert.equal(git(origin, 'log', '-1', '--format=%P', tag), mergeSha);
    assert.equal(git(origin, 'log', '-1', '--format=%B', tag), `release: ${tag}\n\n${RELEASE_SOURCE_TRAILER}: ${mergeSha}`);
    assert.equal(gitRaw(origin, ['show', `${tag}:pkg/plugin.json`]), content);
  }

  for (const method of ['push', 'pr']) {
    test(`on, RC, method ${method}: the tag goes on a release commit, and only the tag is pushed`, () => {
      const { dir, origin, mergeSha } = makeReleaseRepo({ method });
      const before = refs(origin);

      const r = runScript(dir, 'release:patch-rc');

      assert.equal(r.status, 0, r.stderr);
      assertReleaseCommit(origin, 'v1.0.1-rc1', mergeSha, '{"version":"1.0.1-rc1"}\n');
      assert.deepEqual(refs(origin).filter((l) => !before.includes(l)).map((l) => l.split(' ')[0]), ['refs/tags/v1.0.1-rc1']);
      assert.equal(git(origin, 'rev-parse', 'main'), mergeSha);
      assert.equal(git(dir, 'rev-parse', 'HEAD'), mergeSha);
      assert.equal(git(dir, 'status', '--porcelain'), '');
    });
  }

  test('on, RC re-run for the same merge: no new tag. The next merge gets the next rcN', () => {
    const { dir, origin, mergeSha } = makeReleaseRepo();
    assert.equal(runScript(dir, 'release:patch-rc').status, 0);
    const after = refs(origin);

    const again = runScript(dir, 'release:patch-rc');
    assert.equal(again.status, 0, again.stderr);
    assert.match(again.stdout, /v1\.0\.1-rc1 was already made from/);
    assert.deepEqual(refs(origin), after);
    assert.equal(git(dir, 'tag', '--list'), 'v1.0.1-rc1');

    const next = commit(dir, 'next merge');
    git(dir, 'push', '-q', 'origin', 'main');
    assert.equal(runScript(dir, 'release:patch-rc').status, 0);
    assertReleaseCommit(origin, 'v1.0.1-rc2', next, '{"version":"1.0.1-rc2"}\n');
    assertReleaseCommit(origin, 'v1.0.1-rc1', mergeSha, '{"version":"1.0.1-rc1"}\n');
  });

  test('on, direct final, method push: the tag goes on the bump commit', () => {
    const { dir, origin, mergeSha } = makeReleaseRepo();
    const r = runScript(dir, 'release:patch');
    assert.equal(r.status, 0, r.stderr);
    const tagSha = git(origin, 'rev-parse', 'v1.0.1^{commit}');
    assert.equal(tagSha, git(origin, 'rev-parse', 'main'));
    assert.equal(git(origin, 'log', '-1', '--format=%P %B', tagSha), `${mergeSha} chore(release): 1.0.1`);
    assert.equal(gitRaw(origin, ['show', 'v1.0.1:pkg/plugin.json']), '{"version":"1.0.1"}\n');
  });

  test('on, direct final, method pr: the tag goes on a release commit on top of the merge commit', () => {
    const { dir, origin, mergeSha } = makeReleaseRepo({ method: 'pr' });
    const r = runScript(dir, 'release:patch');
    assert.equal(r.status, 0, r.stderr);
    assertReleaseCommit(origin, 'v1.0.1', mergeSha, '{"version":"1.0.1"}\n');
    assert.equal(git(origin, 'rev-parse', 'main'), mergeSha);
  });

  test('on, direct final, method pr: a bump commit already on origin does not take the tag', () => {
    const { dir, origin, mergeSha } = makeReleaseRepo({ method: 'pr' });
    commit(dir, 'chore(release): 1.0.1');
    git(dir, 'push', '-q', 'origin', 'main');
    git(dir, 'reset', '-q', '--hard', mergeSha);
    const r = runScript(dir, 'release:patch');
    assert.equal(r.status, 0, r.stderr);
    assertReleaseCommit(origin, 'v1.0.1', mergeSha, '{"version":"1.0.1"}\n');
  });

  test('on, no fileType: the version file is plain text', () => {
    const { dir, origin, mergeSha } = makeReleaseRepo({ fileType: '', content: '1.0.0\n' });
    const r = runScript(dir, 'release:patch-rc');
    assert.equal(r.status, 0, r.stderr);
    assertReleaseCommit(origin, 'v1.0.1-rc1', mergeSha, '1.0.1-rc1\n');
  });

  test('a failed bump commit lookup writes nothing: no second bump commit and no tag', () => {
    const { dir, origin, mergeSha } = makeReleaseRepo({ releaseCommit: false });
    // git log fails: origin/main does not resolve.
    git(dir, 'update-ref', '-d', 'refs/remotes/origin/main');
    const before = refs(origin);
    const r = runScript(dir, 'release:patch');
    assert.equal(r.status, 1);
    assert.match(r.stderr, /Phase 2 failed: cannot look up the bump commit of 1\.0\.1 on origin\/main:[\s\S]*unknown revision/);
    assert.match(r.stderr, /Phase 3 \(tag\) failed:[\s\S]*unknown revision/);
    assert.match(r.stdout, /Path status: tag=failed versionFile=failed changelog=skipped/);
    assert.deepEqual(refs(origin), before);
    assert.equal(git(dir, 'rev-parse', 'HEAD'), mergeSha);
    assert.equal(git(dir, 'tag', '--list'), '');
  });

  test('on, method pr: a failed bump commit lookup does not block the tag', () => {
    const { dir, origin, mergeSha } = makeReleaseRepo({ method: 'pr' });
    git(dir, 'update-ref', '-d', 'refs/remotes/origin/main');
    const r = runScript(dir, 'release:patch');
    assert.equal(r.status, 1);
    assert.match(r.stdout, /Path status: tag=ok versionFile=failed/);
    assertReleaseCommit(origin, 'v1.0.1', mergeSha, '{"version":"1.0.1"}\n');
  });

  test('on, an unknown fileType: the run fails before it reads the PR and makes no tag', () => {
    const { dir, origin } = makeReleaseRepo({ fileType: 'go.mod', content: '1.0.0\n' });
    const r = runScript(dir, 'release:patch-rc');
    assert.equal(r.status, 1);
    assert.match(r.stderr, /^config: unknown version file type "go\.mod"\. Set version\.versionFile\.fileType to one of: package\.json,/);
    assert.equal(r.stdout, '');
    assert.equal(git(dir, 'tag', '--list'), '');
    assert.equal(git(origin, 'tag', '--list'), '');
  });

  test('off, RC: the tag goes on the merge commit', () => {
    const { dir, origin, mergeSha } = makeReleaseRepo({ releaseCommit: false });
    const r = runScript(dir, 'release:patch-rc');
    assert.equal(r.status, 0, r.stderr);
    assert.equal(git(origin, 'rev-parse', 'v1.0.1-rc1^{commit}'), mergeSha);
  });
});
