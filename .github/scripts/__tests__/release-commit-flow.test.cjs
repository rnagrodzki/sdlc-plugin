'use strict';

/**
 * End-to-end proof of versionFile.releaseCommit: the release flow, run in
 * order, leaves no tag whose version file disagrees with the tag.
 *
 * The test runs the real release-on-main.cjs and promote-release.cjs in a
 * clone of a real bare remote. git is real. `gh` is a fake executable: it
 * returns the merged PR from a JSON file, an empty list for the notes search,
 * and logs every other call.
 *
 * Flow (one repo, in this order):
 *   RC merge 1 -> v0.2.0-rc1      RC merge 2 -> v0.2.0-rc2
 *   feature merge (no label)      promote    -> v0.2.0
 *   RC merge   -> v0.2.1-rc1      direct final, method push -> v0.3.0
 *   direct final, method pr -> v0.4.0
 */

const { test, describe, before } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync, spawnSync } = require('node:child_process');

const { checkTagState } = require('../release-on-main.cjs');

const RELEASE_SCRIPT = path.join(__dirname, '..', 'release-on-main.cjs');
const PROMOTE_SCRIPT = path.join(__dirname, '..', 'promote-release.cjs');

function git(cwd, ...args) {
  return execFileSync('git', args, { cwd, encoding: 'utf8', stdio: 'pipe' }).trim();
}

function configToml(method) {
  return [
    '[version]',
    `method = "${method}"`,
    '[version.tag]',
    'enabled = true',
    'prefix = "v"',
    '[version.versionFile]',
    'enabled = true',
    'path = "plugin.json"',
    'fileType = "plugin.json"',
    'releaseCommit = true',
    '',
  ].join('\n');
}

function pluginJson(version) {
  return `{\n  "name": "x",\n  "version": "${version}"\n}\n`;
}

/** Bare remote, clone on main at 0.1.0 with stable tag v0.1.0, and a fake gh. */
function setup() {
  const base = fs.mkdtempSync(path.join(os.tmpdir(), 'release-commit-flow-'));
  const bare = path.join(base, 'origin.git');
  const repo = path.join(base, 'work');
  git(base, 'init', '-q', '--bare', bare);
  git(bare, 'symbolic-ref', 'HEAD', 'refs/heads/main');
  git(base, 'clone', '-q', bare, repo);
  git(repo, 'checkout', '-q', '-B', 'main');
  for (const [k, v] of [['user.email', 'test@example.com'], ['user.name', 'Test'],
    ['commit.gpgsign', 'false'], ['tag.gpgsign', 'false']]) git(repo, 'config', k, v);

  fs.mkdirSync(path.join(repo, '.sdlc-v2'));
  fs.writeFileSync(path.join(repo, '.sdlc-v2', 'config.toml'), configToml('push'));
  fs.writeFileSync(path.join(repo, 'plugin.json'), pluginJson('0.1.0'));
  git(repo, 'add', '-A');
  git(repo, 'commit', '-q', '-m', 'initial');
  git(repo, 'tag', '-a', 'v0.1.0', '-m', 'v0.1.0');
  git(repo, 'push', '-q', 'origin', 'main', '--tags');

  const ghLog = path.join(base, 'gh.log');
  const prFile = path.join(base, 'pr.json');
  const bin = path.join(base, 'bin');
  fs.mkdirSync(bin);
  fs.writeFileSync(path.join(bin, 'gh'), `#!/bin/sh
echo "$@" >> "${ghLog}"
case "$*" in
  *number,body,labels*) cat "${prFile}" ;;
  "release view"*) printf '%s\\n' "- notes of the RC" ;;
  "pr list"*) echo '[]' ;;
esac
exit 0
`);
  fs.chmodSync(path.join(bin, 'gh'), 0o755);
  return { base, bare, repo, bin, ghLog, prFile };
}

let prNumber = 0;

/**
 * Commit one change on main (with an optional new config) and push it, as a
 * merge would. The fake gh reports a merged PR with these labels. Returns the SHA.
 */
function merge(ctx, { labels = [], method } = {}) {
  prNumber += 1;
  fs.writeFileSync(path.join(ctx.repo, `change-${prNumber}.txt`), `${prNumber}\n`);
  if (method) fs.writeFileSync(path.join(ctx.repo, '.sdlc-v2', 'config.toml'), configToml(method));
  git(ctx.repo, 'add', '-A');
  git(ctx.repo, 'commit', '-q', '-m', `feat: change ${prNumber}`);
  git(ctx.repo, 'push', '-q', 'origin', 'HEAD:main');
  fs.writeFileSync(ctx.prFile, JSON.stringify([{
    number: prNumber, body: '', labels: labels.map((name) => ({ name })),
  }]));
  return git(ctx.repo, 'rev-parse', 'HEAD');
}

function run(ctx, script, args, env = {}) {
  const r = spawnSync(process.execPath, [script, ...args], {
    cwd: ctx.repo,
    encoding: 'utf8',
    env: {
      ...process.env,
      PATH: `${ctx.bin}${path.delimiter}${process.env.PATH}`,
      GITHUB_REF_NAME: 'main',
      RELEASE_BRANCH: 'main',
      LEVEL: '',
      ...env,
    },
  });
  assert.equal(r.status, 0, `${path.basename(script)} exit ${r.status}\n${r.stdout}\n${r.stderr}`);
  return r;
}

function tagList(ctx) {
  return git(ctx.bare, 'tag', '--list').split('\n').filter(Boolean).sort();
}

/**
 * Run one flow step and record what it made: the new tags, the commit the tag
 * points at, the version file in that commit, and whether that commit is on main.
 */
function step(ctx, name, action) {
  const before = tagList(ctx);
  const result = action() || {};
  const made = tagList(ctx).filter((t) => !before.includes(t));
  const rec = { name, made, ...result };
  if (made.length === 1) {
    const tag = made[0];
    rec.tag = tag;
    rec.tagSha = git(ctx.bare, 'rev-parse', `${tag}^{commit}`);
    rec.treeVersion = JSON.parse(git(ctx.bare, 'show', `${tag}:plugin.json`)).version;
    rec.onMain = spawnSync('git', ['merge-base', '--is-ancestor', rec.tagSha, 'main'], { cwd: ctx.bare }).status === 0;
    rec.state = checkTagState(tag, ctx.repo);
  }
  return rec;
}

describe('release flow with versionFile.releaseCommit', () => {
  let ctx;
  const steps = {};

  before(() => {
    ctx = setup();

    steps.rc1 = step(ctx, 'RC merge 1', () => {
      const sha = merge(ctx, { labels: ['release:minor-rc'] });
      run(ctx, RELEASE_SCRIPT, []);
      return { mergeSha: sha };
    });

    steps.rc2 = step(ctx, 'RC merge 2', () => {
      const sha = merge(ctx, { labels: ['release:minor-rc'] });
      run(ctx, RELEASE_SCRIPT, []);
      return { mergeSha: sha };
    });

    steps.feature = step(ctx, 'feature merge', () => {
      const sha = merge(ctx, { labels: [] });
      const r = run(ctx, RELEASE_SCRIPT, []);
      return { mergeSha: sha, stdout: r.stdout, mainAfter: git(ctx.bare, 'rev-parse', 'main') };
    });

    steps.promote = step(ctx, 'promote', () => {
      run(ctx, PROMOTE_SCRIPT, ['minor'], { FAKE_RC_BODY: '- notes' });
      return { mainFileVersion: JSON.parse(git(ctx.bare, 'show', 'main:plugin.json')).version };
    });

    steps.rcAfterPromote = step(ctx, 'next RC merge', () => {
      const sha = merge(ctx, { labels: ['release:patch-rc'] });
      run(ctx, RELEASE_SCRIPT, []);
      return { mergeSha: sha, mainFileVersion: JSON.parse(git(ctx.bare, 'show', 'main:plugin.json')).version };
    });

    steps.directPush = step(ctx, 'direct final, push', () => {
      const sha = merge(ctx, { labels: ['release:minor'], method: 'push' });
      run(ctx, RELEASE_SCRIPT, []);
      return { mergeSha: sha };
    });

    steps.directPr = step(ctx, 'direct final, pr', () => {
      const sha = merge(ctx, { labels: ['release:minor'], method: 'pr' });
      run(ctx, RELEASE_SCRIPT, []);
      return { mergeSha: sha, releaseBranch: git(ctx.bare, 'branch', '--list', 'release/v0.4.0') };
    });
  });

  test('each step makes the tag of the table and no other tag', () => {
    assert.deepEqual(
      ['rc1', 'rc2', 'feature', 'promote', 'rcAfterPromote', 'directPush', 'directPr'].map((k) => steps[k].made),
      [['v0.2.0-rc1'], ['v0.2.0-rc2'], [], ['v0.2.0'], ['v0.2.1-rc1'], ['v0.3.0'], ['v0.4.0']],
    );
  });

  test('the version file in each tag tree equals the tag version', () => {
    for (const rec of Object.values(steps)) {
      if (!rec.tag) continue;
      assert.equal(rec.treeVersion, rec.tag.slice(1), `${rec.name}: ${rec.tag}`);
    }
    assert.deepEqual(
      ['rc1', 'rc2', 'promote', 'rcAfterPromote', 'directPush', 'directPr'].map((k) => steps[k].treeVersion),
      ['0.2.0-rc1', '0.2.0-rc2', '0.2.0', '0.2.1-rc1', '0.3.0', '0.4.0'],
    );
  });

  test('the second RC is rc2, and the RC after promote starts at rc1 of the next version', () => {
    assert.equal(steps.rc2.tag, 'v0.2.0-rc2');
    assert.equal(steps.rcAfterPromote.tag, 'v0.2.1-rc1');
  });

  test('a merge with no release label makes no tag and leaves main as it was', () => {
    assert.match(steps.feature.stdout, /has no release:\* label/);
    assert.equal(steps.feature.mainAfter, steps.feature.mergeSha);
  });

  test('no RC release commit is an ancestor of origin/main', () => {
    for (const key of ['rc1', 'rc2', 'rcAfterPromote']) {
      assert.equal(steps[key].onMain, false, steps[key].tag);
    }
    for (const tag of tagList(ctx).filter((t) => t.includes('-rc'))) {
      const sha = git(ctx.bare, 'rev-parse', `${tag}^{commit}`);
      const status = spawnSync('git', ['merge-base', '--is-ancestor', sha, 'main'], { cwd: ctx.bare }).status;
      assert.equal(status, 1, `${tag} is on main`);
    }
  });

  test('promote tags one release commit on the rc2 release commit, and main keeps the final version', () => {
    const rc2Sha = steps.rc2.tagSha;
    assert.equal(git(ctx.bare, 'log', '-1', '--format=%P', steps.promote.tagSha), rc2Sha);
    assert.equal(steps.promote.onMain, false);
    assert.equal(steps.promote.mainFileVersion, '0.2.0');
    assert.equal(steps.rcAfterPromote.mainFileVersion, '0.2.0');
  });

  test('checkTagState returns reachable for every tag made in the run', () => {
    for (const rec of Object.values(steps)) {
      if (rec.tag) assert.equal(rec.state, 'reachable', `${rec.name}: ${rec.tag}`);
    }
    for (const tag of tagList(ctx).filter((t) => t !== 'v0.1.0')) {
      assert.equal(checkTagState(tag, ctx.repo), 'reachable', tag);
    }
  });

  test('a direct final with method push tags the bump commit on main', () => {
    assert.equal(steps.directPush.onMain, true);
    assert.equal(git(ctx.bare, 'log', '-1', '--format=%s', steps.directPush.tagSha), 'chore(release): 0.3.0');
    assert.equal(git(ctx.bare, 'log', '-1', '--format=%P', steps.directPush.tagSha), steps.directPush.mergeSha);
  });

  test('a direct final with method pr tags a release commit on the merge commit', () => {
    assert.equal(steps.directPr.onMain, false);
    assert.equal(git(ctx.bare, 'log', '-1', '--format=%P', steps.directPr.tagSha), steps.directPr.mergeSha);
    assert.equal(git(ctx.bare, 'log', '-1', '--format=%s', steps.directPr.tagSha), 'release: v0.4.0');
    assert.match(steps.directPr.releaseBranch, /release\/v0\.4\.0/);
  });
});
