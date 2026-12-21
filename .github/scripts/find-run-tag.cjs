#!/usr/bin/env node
/**
 * find-run-tag.cjs
 * CI helper for release-dispatch.yml: finds the release tag that a
 * "Release on Main" run made, so the workflow can dispatch release.yml at it.
 *
 * A tag belongs to the run when its commit is the run's head commit, or when
 * the head commit is the first parent of its commit:
 *   - an RC tag sits on a child of the merge commit;
 *   - a final tag pushed by the push method sits on the bump commit, which is
 *     also a child of the merge commit.
 * Only tags that parseReleaseTag accepts count (v1.2.3 and v1.2.3-rc4).
 *
 * Usage:
 *   node .github/scripts/find-run-tag.cjs <head-sha>
 *
 * Stdout carries the tag name only (one line; empty when no tag matches).
 * Every notice goes to stderr as a `::notice::` line.
 * Exit code is 0, or 1 when <head-sha> is missing.
 *
 * Uses only Node.js built-in modules. No npm install required.
 */

'use strict';

const { execFileSync } = require('node:child_process');
const { parseReleaseTag, compareReleaseVersions } = require('./release-tags.cjs');

function git(repoRoot, args) {
  return execFileSync('git', args, {
    cwd: repoRoot,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'ignore'],
  }).trim();
}

/** Resolve a rev to a commit SHA, or null when git cannot resolve it. */
function resolveCommit(repoRoot, rev) {
  try {
    return git(repoRoot, ['rev-parse', '--verify', '--quiet', rev]) || null;
  } catch {
    return null;
  }
}

/**
 * Every release tag that belongs to the run, highest version first.
 * @param {string} repoRoot
 * @param {string} headSha
 * @returns {string[]}
 */
function findRunTags(repoRoot, headSha) {
  const head = resolveCommit(repoRoot, `${headSha}^{commit}`);
  if (!head) return [];

  const tags = git(repoRoot, ['for-each-ref', '--format=%(refname:short)', 'refs/tags'])
    .split('\n')
    .filter((tag) => tag && parseReleaseTag(tag) !== null);

  const matches = tags.filter((tag) => {
    const commit = resolveCommit(repoRoot, `${tag}^{commit}`);
    if (commit === head) return true;
    return resolveCommit(repoRoot, `${tag}^{commit}^1`) === head;
  });

  return matches.sort((a, b) => compareReleaseVersions(b, a));
}

/**
 * The release tag that the run made, or null.
 * Reads `git for-each-ref refs/tags` and `git rev-parse <tag>^{commit}^1`.
 * With two or more matches it returns the highest by compareReleaseVersions.
 * @param {string} repoRoot
 * @param {string} headSha
 * @returns {string|null}
 */
function findRunTag(repoRoot, headSha) {
  return findRunTags(repoRoot, headSha)[0] ?? null;
}

function main() {
  const headSha = (process.argv[2] || '').trim();
  if (!headSha) {
    process.stderr.write('Usage: find-run-tag.cjs <head-sha>\n');
    process.exit(1);
  }

  const tags = findRunTags(process.cwd(), headSha);
  if (tags.length === 0) {
    process.stderr.write(`::notice::no release tag on ${headSha} or its child\n`);
    process.stdout.write('\n');
    return;
  }
  if (tags.length > 1) {
    process.stderr.write(
      `::notice::several release tags on ${headSha} or its child; dispatching ${tags[0]}, skipping ${tags.slice(1).join(', ')}\n`,
    );
  }
  process.stdout.write(`${tags[0]}\n`);
}

// Only run when executed directly — requiring this file as a module (from the
// tests) must not print anything.
if (require.main === module) { main(); }

module.exports = { findRunTag, findRunTags };
