'use strict';

/**
 * Tests for move-channel-branches.cjs: each row of the planMoves() table, and
 * the CLI against a real local bare origin in a temporary directory.
 */

const { test, describe, after } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync, spawnSync } = require('node:child_process');

const SCRIPT_PATH = path.join(__dirname, '..', 'move-channel-branches.cjs');
const PLUGIN_JSON = 'plugins/sdlc/.claude-plugin/plugin.json';
const { planMoves } = require(SCRIPT_PATH);

const tmpRoots = [];

after(() => {
  for (const dir of tmpRoots) fs.rmSync(dir, { recursive: true, force: true });
});

const ok = (version) => ({ state: 'ok', version });
const actions = (plan) => plan.map((row) => [row.branch, row.action]);

describe('planMoves', () => {
  const rows = [
    {
      name: 'an RC tag moves rc only',
      input: { tag: 'v0.8.0-rc1', treeVersion: '0.8.0-rc1', branchVersions: { stable: ok('0.7.0'), rc: ok('0.7.0') } },
      want: [['rc', 'move']],
    },
    {
      name: 'a final tag moves stable and rc',
      input: { tag: 'v0.8.0', treeVersion: '0.8.0', branchVersions: { stable: ok('0.7.0'), rc: ok('0.8.0-rc2') } },
      want: [['stable', 'move'], ['rc', 'move']],
    },
    {
      name: 'a tree that does not name the tag version fails',
      input: { tag: 'v0.8.0', treeVersion: '0.7.9', branchVersions: { stable: ok('0.7.0'), rc: ok('0.7.0') } },
      want: [['stable', 'fail'], ['rc', 'fail']],
      reason: /not the tag version/,
    },
    {
      name: 'a lower RC skips rc',
      input: { tag: 'v0.8.0-rc1', treeVersion: '0.8.0-rc1', branchVersions: { rc: ok('0.8.0-rc2') } },
      want: [['rc', 'skip']],
      reason: /equal or higher/,
    },
    {
      name: 'an equal version skips',
      input: { tag: 'v0.8.0', treeVersion: '0.8.0', branchVersions: { stable: ok('0.8.0'), rc: ok('0.8.0') } },
      want: [['stable', 'skip'], ['rc', 'skip']],
      reason: /equal or higher/,
    },
    {
      name: 'a final tag moves stable and skips an rc that is ahead',
      input: { tag: 'v0.8.0', treeVersion: '0.8.0', branchVersions: { stable: ok('0.7.0'), rc: ok('0.9.0-rc1') } },
      want: [['stable', 'move'], ['rc', 'skip']],
    },
    {
      name: 'a missing branch fails',
      input: { tag: 'v0.8.0-rc1', treeVersion: '0.8.0-rc1', branchVersions: { rc: { state: 'missing' } } },
      want: [['rc', 'fail']],
      reason: /^Branch rc does not exist\. Create and protect it first\. See https:\/\/github\.com\/\S+\/docs\/versioning\.md#channel-branches$/,
    },
    {
      name: 'an unreadable branch version fails',
      input: { tag: 'v0.8.0-rc1', treeVersion: '0.8.0-rc1', branchVersions: { rc: { state: 'unreadable' } } },
      want: [['rc', 'fail']],
      reason: /^Cannot read the version on branch rc$/,
    },
    {
      name: 'a branch version that is not a release version fails',
      input: { tag: 'v0.8.0-rc1', treeVersion: '0.8.0-rc1', branchVersions: { rc: ok('next') } },
      want: [['rc', 'fail']],
      reason: /^Cannot read the version on branch rc: the version is not a release version$/,
    },
    {
      name: 'a tag that is not a release tag fails',
      input: { tag: 'v0.8.0-test', treeVersion: '0.8.0-test', branchVersions: {} },
      want: [['stable', 'fail'], ['rc', 'fail']],
      reason: /^Not a release tag$/,
    },
    {
      name: 'an unreadable tree version fails',
      input: { tag: 'v0.8.0', treeVersion: null, branchVersions: {} },
      want: [['stable', 'fail'], ['rc', 'fail']],
      reason: /^Cannot read the version of v0\.8\.0$/,
    },
  ];

  for (const { name, input, want, reason } of rows) {
    test(name, () => {
      const plan = planMoves(input);
      assert.deepEqual(actions(plan), want);
      for (const row of plan) assert.match(row.reason, reason || /./);
    });
  }
});

function git(cwd, ...args) {
  return execFileSync('git', args, { cwd, encoding: 'utf8', stdio: 'pipe' }).trim();
}

/**
 * A bare origin and a clone. `main` has one commit. `branches` maps a branch
 * name to the plugin.json text of its tip. Each release and branch tip is a
 * side commit on main, as in a real release, so no move is a fast-forward.
 */
function makeOrigin(branches) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'move-channel-'));
  tmpRoots.push(root);
  const origin = path.join(root, 'origin.git');
  const clone = path.join(root, 'clone');
  git(root, 'init', '-q', '--bare', '-b', 'main', origin);
  git(root, 'init', '-q', '-b', 'main', clone);
  git(clone, 'config', 'user.email', 'test@example.com');
  git(clone, 'config', 'user.name', 'Test');
  git(clone, 'config', 'commit.gpgsign', 'false');
  git(clone, 'config', 'tag.gpgsign', 'false');
  git(clone, 'remote', 'add', 'origin', origin);
  git(clone, 'commit', '-q', '--allow-empty', '-m', 'init');
  git(clone, 'push', '-q', 'origin', 'main');

  /** Commit plugin.json (null: no file) on a detached child of main. */
  const sideCommit = (text) => {
    git(clone, 'checkout', '-q', '--detach', 'main');
    if (text === null) {
      git(clone, 'commit', '-q', '--allow-empty', '-m', 'no plugin.json');
    } else {
      const file = path.join(clone, PLUGIN_JSON);
      fs.mkdirSync(path.dirname(file), { recursive: true });
      fs.writeFileSync(file, text);
      git(clone, 'add', PLUGIN_JSON);
      git(clone, 'commit', '-q', '-m', 'release');
    }
    return git(clone, 'rev-parse', 'HEAD');
  };

  for (const [branch, text] of Object.entries(branches)) {
    git(clone, 'push', '-q', 'origin', `${sideCommit(text)}:refs/heads/${branch}`);
  }

  return {
    origin,
    clone,
    release(tag, text, ...tagArgs) {
      const sha = sideCommit(text);
      git(clone, 'tag', ...tagArgs, tag, sha);
      return sha;
    },
    tip: (branch) => git(origin, 'rev-parse', `refs/heads/${branch}`),
    run: (tag, env = {}) => spawnSync('node', [SCRIPT_PATH, tag], {
      cwd: clone,
      encoding: 'utf8',
      env: { ...process.env, ...env },
    }),
  };
}

const plugin = (version) => JSON.stringify({ name: 'sdlc', version });

describe('move-channel-branches CLI', () => {
  test('an RC tag moves rc, then the final tag moves stable and rc', () => {
    const repo = makeOrigin({ stable: plugin('0.7.0'), rc: plugin('0.7.0') });
    const oldStable = repo.tip('stable');

    const rcSha = repo.release('v0.8.0-rc1', plugin('0.8.0-rc1'));
    const rcRun = repo.run('v0.8.0-rc1');
    assert.equal(rcRun.status, 0, rcRun.stderr);
    assert.equal(repo.tip('rc'), rcSha);
    assert.equal(repo.tip('stable'), oldStable);

    const finalSha = repo.release('v0.8.0', plugin('0.8.0'));
    const finalRun = repo.run('v0.8.0');
    assert.equal(finalRun.status, 0, finalRun.stderr);
    assert.equal(repo.tip('stable'), finalSha);
    assert.equal(repo.tip('rc'), finalSha);
  });

  test('an annotated tag moves the branch to the commit', () => {
    const repo = makeOrigin({ rc: plugin('0.7.0') });
    const sha = repo.release('v0.8.0-rc1', plugin('0.8.0-rc1'), '-a', '-m', 'release');
    const res = repo.run('v0.8.0-rc1');
    assert.equal(res.status, 0, res.stderr);
    assert.equal(repo.tip('rc'), sha);
  });

  test('a second run for the same tag skips each branch with a notice', () => {
    const repo = makeOrigin({ stable: plugin('0.7.0'), rc: plugin('0.7.0') });
    const sha = repo.release('v0.8.0', plugin('0.8.0'));
    assert.equal(repo.run('v0.8.0').status, 0);
    const res = repo.run('v0.8.0');
    assert.equal(res.status, 0, res.stderr);
    assert.match(res.stdout, /::notice::Branch stable has an equal or higher version/);
    assert.match(res.stdout, /::notice::Branch rc has an equal or higher version/);
    assert.equal(repo.tip('stable'), sha);
  });

  /** Run a tag that must fail. Assert exit 1, the message and unmoved branches. */
  function assertFails(repo, tag, message, branches) {
    const before = branches.map(repo.tip);
    const res = repo.run(tag);
    assert.equal(res.status, 1);
    assert.ok(res.stderr.includes(`::error::${message}`), res.stderr);
    assert.doesNotMatch(res.stderr, /secret-text/, 'no text of the repo file in the message');
    assert.deepEqual(branches.map(repo.tip), before);
  }

  test('an old-style tag (tree 0.6.7) fails and moves nothing', () => {
    const repo = makeOrigin({ stable: plugin('0.6.0'), rc: plugin('0.6.0') });
    repo.release('v0.7.0', plugin('0.6.7'));
    assertFails(repo, 'v0.7.0', 'The plugin.json version at v0.7.0 is not the tag version', ['stable', 'rc']);
  });

  const file = 'plugins/sdlc/.claude-plugin/plugin.json';
  for (const [name, text, problem] of [
    ['absent', null, `git cannot read ${file}`],
    ['bad JSON', '{"secret-text', `${file} is not valid JSON`],
    ['JSON null', 'null', `${file} has no version text`],
    ['without a version', '{}', `${file} has no version text`],
  ]) {
    test(`a tag whose plugin.json is ${name} fails and moves nothing`, () => {
      const repo = makeOrigin({ stable: plugin('0.7.0'), rc: plugin('0.7.0') });
      repo.release('v0.8.0', text);
      assertFails(repo, 'v0.8.0', `Cannot read the version of v0.8.0: ${problem}`, ['stable', 'rc']);
    });

    test(`a branch whose plugin.json is ${name} fails and moves nothing`, () => {
      const repo = makeOrigin({ stable: plugin('0.7.0'), rc: text });
      repo.release('v0.8.0', plugin('0.8.0'));
      assertFails(repo, 'v0.8.0', `Cannot read the version on branch rc: ${problem}`, ['stable', 'rc']);
    });
  }

  test('a tag that is not a release tag fails and moves nothing', () => {
    const repo = makeOrigin({ stable: plugin('0.7.0'), rc: plugin('0.7.0') });
    repo.release('v0.8.0-test', plugin('0.8.0-test'));
    assertFails(repo, 'v0.8.0-test', 'Not a release tag', ['stable', 'rc']);
  });

  test('a missing branch fails and the other branch does not move', () => {
    // feature/rc must not count as rc.
    const repo = makeOrigin({ stable: plugin('0.7.0'), 'feature/rc': plugin('0.7.0') });
    repo.release('v0.8.0', plugin('0.8.0'));
    assertFails(
      repo,
      'v0.8.0',
      'Branch rc does not exist. Create and protect it first. See https://',
      ['stable', 'feature/rc'],
    );
  });

  test('an RC tag does not need the stable branch', () => {
    const repo = makeOrigin({ rc: plugin('0.7.0') });
    const sha = repo.release('v0.8.0-rc1', plugin('0.8.0-rc1'));
    const res = repo.run('v0.8.0-rc1');
    assert.equal(res.status, 0, res.stderr);
    assert.equal(repo.tip('rc'), sha);
  });

  test('an origin that git cannot read fails and does not read as a missing branch', () => {
    const repo = makeOrigin({ rc: plugin('0.7.0') });
    repo.release('v0.8.0-rc1', plugin('0.8.0-rc1'));
    git(repo.clone, 'remote', 'set-url', 'origin', path.join(repo.clone, 'absent.git'));
    const res = repo.run('v0.8.0-rc1');
    assert.equal(res.status, 1);
    assert.match(res.stderr, /::error::Cannot read branch rc from origin/);
    assert.doesNotMatch(res.stderr, /does not exist\. Create and protect/);
  });

  test('the lease refuses the push when a branch changes after it was read', () => {
    const repo = makeOrigin({ stable: plugin('0.7.0'), rc: plugin('0.7.0') });
    repo.release('v0.8.0', plugin('0.8.0'));
    const oldStable = repo.tip('stable');
    const main = repo.tip('main');

    // A git wrapper that moves rc on origin directly before the push.
    const binDir = path.join(repo.clone, '..', 'bin');
    const realGit = execFileSync('which', ['git'], { encoding: 'utf8' }).trim();
    fs.mkdirSync(binDir);
    fs.writeFileSync(path.join(binDir, 'git'), [
      '#!/bin/sh',
      `if [ "$1" = push ]; then "${realGit}" --git-dir="${repo.origin}" update-ref refs/heads/rc ${main}; fi`,
      `exec "${realGit}" "$@"`,
      '',
    ].join('\n'), { mode: 0o755 });

    const res = repo.run('v0.8.0', { PATH: `${binDir}${path.delimiter}${process.env.PATH}` });
    assert.equal(res.status, 1);
    assert.match(res.stderr, /stale info/);
    assert.match(res.stderr, /::error::Cannot push stable and rc to v0\.8\.0/);
    assert.equal(repo.tip('rc'), main);
    assert.equal(repo.tip('stable'), oldStable);
  });
});
