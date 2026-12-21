#!/usr/bin/env node
/**
 * release-cleanup.cjs
 * CI script: deletes old GitHub Releases (and their binary assets) to free
 * storage, keeping only the most recent ones.
 *
 * Deletes the Release object only — never passes `--cleanup-tag` to
 * `gh release delete`, so git tags are never removed. Drafts are left alone
 * (not real releases yet, no assets to reclaim from a scheduled sweep), and so
 * are releases whose tag `parseReleaseTag` refuses.
 *
 * Stable and RC releases are counted apart:
 *   - stable: the newest keepStable are kept, the rest are deleted.
 *   - RC whose base is at or below the highest stable version: deleted (the
 *     series is closed, also when its own final release was pruned earlier).
 *   - RC of an open series: the newest keepRc are kept, the rest are deleted.
 *
 * Usage:
 *   node .github/scripts/release-cleanup.cjs [keepStable] [keepRc]
 *   keepStable defaults to 10, keepRc defaults to 5.
 *
 * Requires the `gh` CLI, authenticated (GH_TOKEN/GITHUB_TOKEN in env).
 * Uses only Node.js built-in modules. No npm install required.
 */

'use strict';

const { execFileSync } = require('node:child_process');
const { parseReleaseTag, compareReleaseVersions } = require('./release-tags.cjs');

const DEFAULT_KEEP_COUNT = 10;
const DEFAULT_KEEP_RC_COUNT = 5;

const newestFirst = (a, b) => new Date(b.createdAt) - new Date(a.createdAt);

/**
 * Pick which releases to delete. Drafts and tags that parseReleaseTag refuses
 * are kept. Stable releases and RC releases of open series are each trimmed to
 * their own newest-N pool; RC releases of closed series are all deleted.
 * @param {{tagName: string, createdAt: string, isDraft: boolean}[]} releases
 * @param {{keepStable: number, keepRc: number}} keep
 * @returns {{tagName: string, createdAt: string, isDraft: boolean}[]}
 */
function selectReleasesToDelete(releases, { keepStable, keepRc }) {
  const stable = [];
  const rc = [];
  for (const r of releases) {
    if (r.isDraft) continue;
    const parsed = parseReleaseTag(r.tagName);
    if (!parsed) continue;
    (parsed.rc === null ? stable : rc).push({ release: r, base: parsed.base });
  }

  let highestStable = null;
  for (const { base } of stable) {
    if (highestStable === null || compareReleaseVersions(base, highestStable) > 0) highestStable = base;
  }

  const stableReleases = stable.map(e => e.release).sort(newestFirst);
  const closedRc = [];
  const openRc = [];
  for (const { release, base } of rc) {
    const closed = highestStable !== null && compareReleaseVersions(base, highestStable) <= 0;
    (closed ? closedRc : openRc).push(release);
  }
  openRc.sort(newestFirst);

  return [...stableReleases.slice(keepStable), ...closedRc, ...openRc.slice(keepRc)];
}

function listReleases() {
  const out = execFileSync(
    'gh', ['release', 'list', '--json', 'tagName,createdAt,isDraft', '--limit', '1000'],
    { encoding: 'utf8' }
  );
  return JSON.parse(out);
}

function deleteRelease(tagName) {
  execFileSync('gh', ['release', 'delete', tagName, '--yes'], { stdio: 'inherit' });
}

function main() {
  const keepStable = process.argv[2] ? Number(process.argv[2]) : DEFAULT_KEEP_COUNT;
  if (!Number.isInteger(keepStable) || keepStable < 0) {
    process.stderr.write(`Invalid keepCount: ${process.argv[2]}\n`);
    process.exit(1);
  }
  const keepRc = process.argv[3] ? Number(process.argv[3]) : DEFAULT_KEEP_RC_COUNT;
  if (!Number.isInteger(keepRc) || keepRc < 1) {
    process.stderr.write('Invalid keepRc: expected a whole number of 1 or more\n');
    process.exit(1);
  }

  const releases = listReleases();
  const toDelete = selectReleasesToDelete(releases, { keepStable, keepRc });
  const summary = `${releases.length} release(s) found, keeping ${keepStable} stable and ${keepRc} open-series RC.`;

  if (toDelete.length === 0) {
    console.log(`${summary} Nothing to delete.`);
    return;
  }

  console.log(`${summary} Deleting ${toDelete.length}:`);
  for (const r of toDelete) {
    console.log(`  ${r.tagName} (created ${r.createdAt})`);
    deleteRelease(r.tagName);
  }
  console.log('Done. Git tags were not touched.');
}

// Only run when executed directly (`node release-cleanup.cjs`) — requiring
// this file as a module (e.g. from tests) must not trigger a live CI run.
if (require.main === module) { main(); }

module.exports = { selectReleasesToDelete, DEFAULT_KEEP_COUNT, DEFAULT_KEEP_RC_COUNT };
