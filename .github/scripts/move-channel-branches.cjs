#!/usr/bin/env node
/**
 * move-channel-branches.cjs
 * CI helper for release.yml: moves the channel branches to a published release
 * tag. It runs after goreleaser, so a branch never names a version whose binary
 * is absent.
 *
 *   - A final tag (v1.2.3) moves `stable` and `rc`.
 *   - An RC tag (v1.2.3-rc4) moves `rc` only.
 *
 * Each move must raise the version in plugin.json, or Claude Code keeps the old
 * cache. A branch whose version is equal or higher is skipped with a notice.
 * One failed check stops the run before the push, so no branch moves.
 *
 * Usage:
 *   node .github/scripts/move-channel-branches.cjs <tag>
 *
 * Exit code is 0 when each branch moved or was skipped, else 1.
 * Git prints its own errors to stderr. The messages of this script hold no text
 * that it read from the repo: a bad plugin.json gives only the kind of problem.
 *
 * Uses only Node.js built-in modules. No npm install required.
 */

'use strict';

const { execFileSync } = require('node:child_process');
const { parseReleaseTag, compareReleaseVersions } = require('./release-tags.cjs');

const PLUGIN_JSON = 'plugins/sdlc/.claude-plugin/plugin.json';
const DOCS_URL = 'https://github.com/rnagrodzki/sdlc-plugin/blob/main/docs/versioning.md#channel-branches';

/** Run git in the current directory. Git's stderr goes to the job log. */
function git(args) {
  return execFileSync('git', args, {
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'inherit'],
  }).trim();
}

/** The branches that a parsed tag moves. */
function targetBranches(parsedTag) {
  return parsedTag && parsedTag.rc !== null ? ['rc'] : ['stable', 'rc'];
}

/**
 * Decide what happens to each channel branch. Pure.
 * A problem with the tag itself gives one 'fail' row for each target branch.
 * The caller must move nothing when any row is 'fail'.
 * @param {object} input
 * @param {string} input.tag e.g. 'v1.2.3' or 'v1.2.3-rc4'
 * @param {string|null} input.treeVersion plugin.json version at the tag, null when unreadable
 * @param {string} [input.treeProblem] why treeVersion is null
 * @param {object} input.branchVersions { stable: Branch, rc: Branch }, where Branch is
 *   { state: 'ok', version } | { state: 'missing' } |
 *   { state: 'unreadable', problem?: string }.
 *   Only the branches that the tag moves are read.
 * @returns {Array<{branch: 'stable'|'rc', action: 'move'|'skip'|'fail', reason: string}>}
 */
function planMoves({ tag, treeVersion, treeProblem, branchVersions }) {
  const parsedTag = parseReleaseTag(tag);
  const branches = targetBranches(parsedTag);
  const because = (problem) => (problem ? `: ${problem}` : '');
  const failAll = (reason) => branches.map((branch) => ({ branch, action: 'fail', reason }));

  if (!parsedTag) return failAll('Not a release tag');
  if (!treeVersion) return failAll(`Cannot read the version of ${tag}${because(treeProblem)}`);
  if (treeVersion !== tag.replace(/^v/, '')) {
    return failAll(`The plugin.json version at ${tag} is not the tag version`);
  }

  return branches.map((branch) => {
    const current = branchVersions[branch];
    if (current.state === 'missing') {
      return {
        branch,
        action: 'fail',
        reason: `Branch ${branch} does not exist. Create and protect it first. See ${DOCS_URL}`,
      };
    }
    const problem = current.state !== 'ok' ? current.problem
      : parseReleaseTag(current.version) ? null : 'the version is not a release version';
    if (current.state !== 'ok' || problem) {
      return { branch, action: 'fail', reason: `Cannot read the version on branch ${branch}${because(problem)}` };
    }
    if (compareReleaseVersions(treeVersion, current.version) <= 0) {
      return {
        branch,
        action: 'skip',
        reason: `Branch ${branch} has an equal or higher version than ${tag}`,
      };
    }
    return { branch, action: 'move', reason: `${tag} raises the version on branch ${branch}` };
  });
}

/**
 * The plugin.json version at a rev, or the problem that hides it.
 * @returns {{version: string} | {version: null, problem: string}}
 */
function readVersion(rev) {
  const failed = (problem) => ({ version: null, problem });
  let text;
  try {
    text = git(['show', `${rev}:${PLUGIN_JSON}`]);
  } catch {
    return failed(`git cannot read ${PLUGIN_JSON}. See the git error above`);
  }
  let manifest;
  try {
    manifest = JSON.parse(text);
  } catch {
    return failed(`${PLUGIN_JSON} is not valid JSON`);
  }
  const version = manifest?.version;
  return typeof version === 'string' && version ? { version } : failed(`${PLUGIN_JSON} has no version text`);
}

/** The SHA of a branch on origin, or null when the branch does not exist. */
function remoteBranchSha(branch) {
  // The full ref name: a bare `rc` also matches a branch such as `feature/rc`.
  const ref = `refs/heads/${branch}`;
  const line = git(['ls-remote', '--heads', 'origin', ref])
    .split('\n')
    .find((l) => l.split('\t')[1] === ref);
  return line ? line.split('\t')[0] : null;
}

function fail(reason) {
  process.stderr.write(`::error::${reason}\n`);
  process.exit(1);
}

function main() {
  const tag = (process.argv[2] || '').trim();
  const parsedTag = parseReleaseTag(tag);
  const tree = parsedTag ? readVersion(`refs/tags/${tag}`) : { version: null };

  const branchVersions = {};
  const oldShas = {};
  // A bad tag fails in planMoves, so there is no need to read the branches.
  for (const branch of tree.version ? targetBranches(parsedTag) : []) {
    try {
      oldShas[branch] = remoteBranchSha(branch);
      if (oldShas[branch]) {
        git(['fetch', '--no-tags', 'origin', `+refs/heads/${branch}:refs/remotes/origin/${branch}`]);
      }
    } catch {
      fail(`Cannot read branch ${branch} from origin. No branch moved. See the git error above.`);
    }
    if (!oldShas[branch]) {
      branchVersions[branch] = { state: 'missing' };
      continue;
    }
    const { version, problem } = readVersion(`refs/remotes/origin/${branch}`);
    branchVersions[branch] = version ? { state: 'ok', version } : { state: 'unreadable', problem };
  }

  const plan = planMoves({ tag, treeVersion: tree.version, treeProblem: tree.problem, branchVersions });

  const failures = new Set(plan.filter((row) => row.action === 'fail').map((row) => row.reason));
  if (failures.size > 0) fail([...failures].join(' | '));

  for (const row of plan.filter((r) => r.action === 'skip')) {
    process.stdout.write(`::notice::${row.reason}. Skipped.\n`);
  }

  const moves = plan.filter((row) => row.action === 'move').map((row) => row.branch);
  if (moves.length === 0) return;

  try {
    // A branch must point at a commit, so peel an annotated tag.
    const commit = git(['rev-parse', '--verify', `refs/tags/${tag}^{commit}`]);
    // Release commits are side commits, so a move is not a fast-forward. The
    // lease refuses the push when the branch changed after it was read.
    git([
      'push',
      '--atomic',
      ...moves.map((branch) => `--force-with-lease=${branch}:${oldShas[branch]}`),
      'origin',
      ...moves.map((branch) => `${commit}:refs/heads/${branch}`),
    ]);
  } catch {
    fail(`Cannot push ${moves.join(' and ')} to ${tag}. No branch moved. See the git error above.`);
  }
  process.stdout.write(`Moved ${moves.join(' and ')} to ${tag}\n`);
}

// Only run when executed directly — requiring this file as a module (from the
// tests) must not run git.
if (require.main === module) { main(); }

module.exports = { planMoves };
