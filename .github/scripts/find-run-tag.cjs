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
 * Only tags that parseReleaseTag accepts count (v1.2.3 and v1.2.3-rc4). Another
 * tag on these commits is skipped and named in a notice.
 *
 * Usage:
 *   node .github/scripts/find-run-tag.cjs <head-sha>
 *
 * Stdout carries the tag name only (one line; empty when no tag matches).
 * Every notice goes to stderr as a `::notice::` line. Git errors go there too.
 * Exit code is 0, or 1 when <head-sha> is missing, when it is not a commit of
 * the repo, or when git fails. "No tag" is never the answer to a git failure.
 *
 * Uses only Node.js built-in modules. No npm install required.
 */

'use strict';

const { execFileSync } = require('node:child_process');
const { parseReleaseTag, compareReleaseVersions } = require('./release-tags.cjs');

/** Run git. Its stderr goes to the job log. */
function git(repoRoot, args) {
  return execFileSync('git', args, {
    cwd: repoRoot,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'inherit'],
  }).trim();
}

/**
 * Resolve a rev to a commit SHA, or null when git cannot resolve it. A null is
 * normal for `<tag>^{commit}^1`: a root commit has no parent, and a tag can
 * name a file or a tree.
 */
function resolveCommit(repoRoot, rev) {
  try {
    return git(repoRoot, ['rev-parse', '--verify', '--quiet', rev]) || null;
  } catch {
    return null;
  }
}

/**
 * Every tag that belongs to the run: the release tags, highest version first,
 * and the skipped tags that parseReleaseTag refuses.
 * @param {string} repoRoot
 * @param {string} headSha
 * @returns {{tags: string[], skipped: string[]}}
 * @throws {Error} when headSha is not a commit of the repo, or when git fails
 */
function findRunTags(repoRoot, headSha) {
  const head = resolveCommit(repoRoot, `${headSha}^{commit}`);
  if (!head) throw new Error(`cannot resolve the head commit ${headSha}. Check that the checkout fetched it`);

  const matches = git(repoRoot, ['for-each-ref', '--format=%(refname:strip=2)', 'refs/tags'])
    .split('\n')
    .filter((tag) => tag && (
      resolveCommit(repoRoot, `refs/tags/${tag}^{commit}`) === head ||
      resolveCommit(repoRoot, `refs/tags/${tag}^{commit}^1`) === head
    ));

  return {
    tags: matches.filter((tag) => parseReleaseTag(tag) !== null).sort((a, b) => compareReleaseVersions(b, a)),
    skipped: matches.filter((tag) => parseReleaseTag(tag) === null),
  };
}

/**
 * The release tag that the run made, or null.
 * Reads `git for-each-ref refs/tags` and `git rev-parse <tag>^{commit}^1`.
 * With two or more matches it returns the highest by compareReleaseVersions.
 * @param {string} repoRoot
 * @param {string} headSha
 * @returns {string|null}
 * @throws {Error} as findRunTags
 */
function findRunTag(repoRoot, headSha) {
  return findRunTags(repoRoot, headSha).tags[0] ?? null;
}

function main() {
  const headSha = (process.argv[2] || '').trim();
  if (!headSha) {
    process.stderr.write('Usage: find-run-tag.cjs <head-sha>\n');
    process.exit(1);
  }

  let found;
  try {
    found = findRunTags(process.cwd(), headSha);
  } catch (err) {
    process.stderr.write(`::error::find-run-tag: ${err.message.split('\n')[0]}\n`);
    process.exit(1);
  }
  const { tags, skipped } = found;
  if (skipped.length > 0) {
    process.stderr.write(`::notice::skipped tags that are not release tags: ${skipped.join(', ')}\n`);
  }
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
