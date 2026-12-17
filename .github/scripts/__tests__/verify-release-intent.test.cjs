'use strict';
/**
 * Tests for verify-release-intent.cjs: no shell between the script and git
 * or gh, strict RC tag counting, and the require.main import guard.
 */
const { test, describe, before, after } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync, execFileSync } = require('node:child_process');

const SCRIPT_PATH = path.join(__dirname, '..', 'verify-release-intent.cjs');
const {
  VERIFY_RELEASE_INTENT_SCRIPT_VERSION,
  findNextRCNumber,
  releasesOff,
} = require(SCRIPT_PATH);

const OFF_CASES = JSON.parse(fs.readFileSync(
  path.join(__dirname, '..', '..', '..', 'internal', 'config', 'testdata', 'releases-off-cases.json'), 'utf8'));

const BODY = [
  '<!-- release-notes-start -->',
  '## [1.0.1]',
  'Fix a bug.',
  '<!-- release-notes-end -->',
  '<!-- release-level:patch -->',
  '<!-- release-pre:rc -->',
].join('\n');

let root;
let binDir;

function git(cwd, args) {
  return execFileSync('git', args, { cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
}

// Creates a git repo in its own directory with one commit and the given tags.
function makeRepo(name, tags, tagPrefix, extraConfig = '') {
  const dir = path.join(root, name);
  fs.mkdirSync(path.join(dir, '.sdlc-v2'), { recursive: true });
  fs.writeFileSync(
    path.join(dir, '.sdlc-v2', 'config.toml'),
    `[version]\n[version.tag]\nprefix = "${tagPrefix}"\n${extraConfig}`,
  );
  git(dir, ['init', '-q']);
  git(dir, ['-c', 'user.name=t', '-c', 'user.email=t@example.com', 'commit', '-q', '--allow-empty', '-m', 'init']);
  for (const t of tags) git(dir, ['tag', t]);
  return dir;
}

// Runs the script as a program with a fake gh on PATH.
function runScript(cwd, labels, body = BODY, extraBinDir = '') {
  return spawnSync(process.execPath, [SCRIPT_PATH], {
    cwd,
    encoding: 'utf8',
    env: {
      ...process.env,
      PATH: [extraBinDir, binDir, process.env.PATH].filter(Boolean).join(path.delimiter),
      PR_NUMBER: '5',
      GITHUB_EVENT_PATH: '',
      FAKE_GH_LABELS: JSON.stringify({ labels: labels.map(name => ({ name })) }),
      FAKE_GH_BODY: JSON.stringify({ body }),
    },
  });
}

before(() => {
  root = fs.mkdtempSync(path.join(os.tmpdir(), 'verify-release-intent-'));
  binDir = path.join(root, 'bin');
  fs.mkdirSync(binDir);
  const gh = path.join(binDir, 'gh');
  fs.writeFileSync(
    gh,
    [
      '#!/bin/sh',
      'case "$*" in',
      '  *"--json labels"*) printf \'%s\' "$FAKE_GH_LABELS" ;;',
      '  *"--json body"*) printf \'%s\' "$FAKE_GH_BODY" ;;',
      '  *) exit 1 ;;',
      'esac',
      '',
    ].join('\n'),
  );
  fs.chmodSync(gh, 0o755);
});

after(() => {
  fs.rmSync(root, { recursive: true, force: true });
});

describe('script version', () => {
  test('is 6', () => {
    assert.equal(VERIFY_RELEASE_INTENT_SCRIPT_VERSION, 6);
  });
});

describe('releasesOff', () => {
  test('gives the expected answer for each shared case, and false for no config', () => {
    assert.ok(OFF_CASES.length > 0);
    for (const c of OFF_CASES) {
      assert.equal(releasesOff(c.version), c.off, c.name);
    }
    assert.equal(releasesOff(null), false);
  });
});

describe('require.main guard', () => {
  test('loading the script as a module does not run main()', () => {
    const r = spawnSync(
      process.execPath,
      ['-e', `require(${JSON.stringify(SCRIPT_PATH)}); console.log('loaded');`],
      { encoding: 'utf8', env: { ...process.env, PR_NUMBER: '', GITHUB_EVENT_PATH: '' } },
    );
    assert.equal(r.status, 0);
    assert.equal(r.stdout.trim(), 'loaded');
  });
});

describe('findNextRCNumber', () => {
  test('ignores tags with text after the RC number', () => {
    const dir = makeRepo('rc-text', ['v1.0.0', 'v1.0.1-rc1', 'v1.0.1-rc2', 'v1.0.1-rc7-test'], 'v');
    assert.equal(findNextRCNumber(dir, 'v', '1.0.1'), 3);
  });

  test('ignores a tag with no RC number', () => {
    const dir = makeRepo('rc-bare', ['v1.0.0', 'v1.0.1-rc'], 'v');
    assert.equal(findNextRCNumber(dir, 'v', '1.0.1'), 1);
  });

  test('compares RC numbers as numbers', () => {
    const dir = makeRepo('rc-two-digits', ['v1.0.0', 'v1.0.1-rc2', 'v1.0.1-rc10'], 'v');
    assert.equal(findNextRCNumber(dir, 'v', '1.0.1'), 11);
  });

  test('returns 1 when no RC tag exists', () => {
    const dir = makeRepo('rc-none', ['v1.0.0'], 'v');
    assert.equal(findNextRCNumber(dir, 'v', '1.0.1'), 1);
  });
});

describe('script run as a program', () => {
  test('prints the next RC tag and ignores text after the RC number', () => {
    const dir = makeRepo('run-rc', ['v1.0.0', 'v1.0.1-rc1', 'v1.0.1-rc2', 'v1.0.1-rc7-test'], 'v');
    const r = runScript(dir, ['release:patch-rc']);
    assert.equal(r.status, 0, r.stderr);
    assert.match(r.stdout, /Target tag "v1\.0\.1-rc3" is available/);
  });

  test('command text in the tag prefix is never run', () => {
    const prefix = 'v$(touch${IFS}PWNED)';
    const dir = makeRepo('run-prefix', [`${prefix}1.0.0`], prefix);
    const r = runScript(dir, ['release:patch-rc']);
    assert.equal(r.status, 0, r.stderr);
    assert.ok(
      r.stdout.includes(`Target tag "${prefix}1.0.1-rc1" is available`),
      `unexpected stdout: ${r.stdout}`,
    );
    assert.equal(fs.existsSync(path.join(dir, 'PWNED')), false);
  });
  test('exits 1 with "already exists" when the target tag exists, and prints no fatal line otherwise', () => {
    const versionFileConfig =
      '\n[version.versionFile]\nenabled = true\npath = "package.json"\nfileType = "package.json"\n';
    const dir = makeRepo('run-exists', ['v1.0.0', 'v1.0.1'], 'v', versionFileConfig);
    fs.writeFileSync(path.join(dir, 'package.json'), '{"version":"1.0.0"}\n');
    const bodyNoRC = BODY.replace('<!-- release-pre:rc -->', '');
    const exists = runScript(dir, ['release:patch'], bodyNoRC);
    assert.equal(exists.status, 1, exists.stdout + exists.stderr);
    assert.match(exists.stdout + exists.stderr, /already exists/);

    const free = makeRepo('run-free', ['v1.0.0'], 'v', versionFileConfig);
    fs.writeFileSync(path.join(free, 'package.json'), '{"version":"1.0.0"}\n');
    const ok = runScript(free, ['release:patch'], bodyNoRC);
    assert.equal(ok.status, 0, ok.stdout + ok.stderr);
    assert.doesNotMatch(ok.stderr, /^fatal:/m);
  });

  test('tag-only mode reads the current version after it fetches the tags', () => {
    const origin = makeRepo('fetch-origin', ['v1.0.0'], 'v');
    git(origin, ['add', '.sdlc-v2']);
    git(origin, ['-c', 'user.name=t', '-c', 'user.email=t@example.com', 'commit', '-q', '-m', 'config']);
    const clone = path.join(root, 'fetch-clone');
    git(root, ['clone', '-q', origin, clone]);
    // This tag exists on the remote only, as in a checkout with stale tags.
    git(origin, ['tag', 'v2.0.0']);
    const r = runScript(clone, ['release:patch-rc']);
    assert.equal(r.status, 0, r.stdout + r.stderr);
    assert.match(r.stdout, /Target tag "v2\.0\.1-rc1" is available \(base 2\.0\.0 -> 2\.0\.1-rc1\)/);
  });

  test('releases off: exits 0 with one line and checks no marker and no tag', () => {
    const off = '\nenabled = false\n\n[version.versionFile]\nenabled = false\n';
    const dir = makeRepo('run-off', ['v1.0.0', 'v1.0.1'], 'v', off);
    // The body has no marker and the target tag exists: both fail with releases on.
    const r = runScript(dir, ['release:patch'], 'no markers');
    assert.equal(r.status, 0, r.stdout + r.stderr);
    assert.match(r.stdout, /Releases are off in \.sdlc-v2\/config\.toml\. Skipping release-intent check\./);
    assert.equal(r.stderr, '');
  });

  test('both switches off with changelog on is not "releases off": the checks run', () => {
    const cfg = '\nenabled = false\n\n[version.versionFile]\nenabled = false\n\n[version.changelog]\nenabled = true\n';
    const dir = makeRepo('run-off-changelog', ['v1.0.0'], 'v', cfg);
    const r = runScript(dir, ['release:patch'], 'no markers');
    assert.equal(r.status, 1, r.stdout + r.stderr);
    assert.match(r.stderr, /Missing <!-- release-level/);
  });

  test('a text value of versionFile.enabled does not turn the version file on', () => {
    const dir = makeRepo('run-text-switch', ['v1.0.0'], 'v', '\n[version.versionFile]\nenabled = "false"\npath = "missing.json"\n');
    const r = runScript(dir, ['release:patch-rc']);
    assert.equal(r.status, 0, r.stdout + r.stderr);
    assert.match(r.stdout, /Target tag "v1\.0\.1-rc1" is available/);
  });

  test('a failed tag listing exits 1 with the git cause', () => {
    const dir = makeRepo('tag-list-fails', ['v1.0.0'], 'v');
    const realGit = execFileSync('sh', ['-c', 'command -v git'], { encoding: 'utf8' }).trim();
    const badGitDir = path.join(root, 'bad-git-bin');
    fs.mkdirSync(badGitDir);
    fs.writeFileSync(
      path.join(badGitDir, 'git'),
      `#!/bin/sh\nif [ "$1" = tag ]; then echo 'fatal: tag listing broke' >&2; exit 128; fi\nexec "${realGit}" "$@"\n`,
    );
    fs.chmodSync(path.join(badGitDir, 'git'), 0o755);
    // A final release, so findNextRCNumber (its own tag listing) does not run.
    const r = runScript(dir, ['release:patch'], BODY.replace('<!-- release-pre:rc -->', ''), badGitDir);
    assert.equal(r.status, 1, r.stdout + r.stderr);
    assert.match(r.stderr, /fatal: tag listing broke/);
    assert.doesNotMatch(r.stdout, /is available/);
  });
});
