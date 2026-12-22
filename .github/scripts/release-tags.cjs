#!/usr/bin/env node
/**
 * release-tags.cjs
 * Shared release-tag parser for the repo-only CI scripts (release-cleanup and
 * the RC dispatch / branch-move scripts). The scaffolded scripts keep their own
 * parsers because they are copied as single files.
 *
 * Tag forms: `v1.2.3` (stable) and `v1.2.3-rc4` (release candidate), as built
 * by release-on-main.cjs (`v${base}-rc${N}`). The leading `v` is optional.
 *
 * Usage:
 *   node .github/scripts/release-tags.cjs <tag>
 *   Prints the parsed `{ base, rc }` as JSON, or `null` for an invalid tag.
 *
 * Uses only Node.js built-in modules. No npm install required.
 */

'use strict';

const RELEASE_TAG_RE = /^v?(\d+\.\d+\.\d+)(?:-rc(\d+))?$/;

/**
 * Parse a release tag.
 * @param {string} tag e.g. 'v1.2.3' or 'v1.2.3-rc4'
 * @returns {{base: string, rc: number|null}|null} null when the tag is not a release tag
 */
function parseReleaseTag(tag) {
  if (typeof tag !== 'string') return null;
  const match = RELEASE_TAG_RE.exec(tag);
  if (!match) return null;
  return { base: match[1], rc: match[2] === undefined ? null : Number(match[2]) };
}

/**
 * Compare two release versions. An RC sorts before its final release.
 * @param {string} a '1.2.3' or '1.2.3-rc4' (a leading `v` is accepted)
 * @param {string} b same forms as `a`
 * @returns {-1|0|1}
 * @throws {TypeError} when either argument is not a release version
 */
function compareReleaseVersions(a, b) {
  const pa = parseReleaseTag(a);
  const pb = parseReleaseTag(b);
  if (!pa || !pb) {
    throw new TypeError(`Invalid release version: ${pa ? JSON.stringify(b) : JSON.stringify(a)}`);
  }
  const na = pa.base.split('.').map(Number);
  const nb = pb.base.split('.').map(Number);
  for (let i = 0; i < 3; i++) {
    if (na[i] !== nb[i]) return na[i] < nb[i] ? -1 : 1;
  }
  if (pa.rc === pb.rc) return 0;
  if (pa.rc === null) return 1;
  if (pb.rc === null) return -1;
  return pa.rc < pb.rc ? -1 : 1;
}

function main() {
  console.log(JSON.stringify(parseReleaseTag(process.argv[2])));
}

// Only run when executed directly — requiring this file as a module (from the
// other scripts or tests) must not print anything.
if (require.main === module) { main(); }

module.exports = { RELEASE_TAG_RE, parseReleaseTag, compareReleaseVersions };
