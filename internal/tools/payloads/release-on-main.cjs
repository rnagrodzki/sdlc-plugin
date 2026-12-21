#!/usr/bin/env node
/**
 * release-on-main.cjs
 * CI script: creates a release (tag + GitHub Release) when a PR with a
 * release:* label is merged to main. Three independently toggleable paths
 * (tag, versionFile, changelog) share only the bump policy.
 *
 * Designed to be copied into user projects under `.github/scripts/`.
 *
 * Usage (GitHub Actions — runs on push to main):
 *   node .github/scripts/release-on-main.cjs
 *
 * Reads: .sdlc-v2/config.toml  (sdlc versioning config)
 *
 * Config shape (nested sub-objects under version):
 *   version.tag       { enabled, prefix }
 *   version.versionFile  { enabled, path, fileType, releaseCommit }
 *   version.changelog { enabled, file }
 *   version.method    "push" | "pr" (governs file-writing paths)
 *
 * 4-phase execution:
 *   Phase 1: Read-only — config, PR, label, metadata, version resolution
 *   Phase 2: File writes — versionFile + changelog share one commit (skip for RC).
 *            With versionFile.releaseCommit, an RC and a pr-method final tag go on
 *            a release commit off main that sets the version file to the tag version.
 *   Phase 3: Tag — create tag + GitHub Release (NEVER blocked by phase 2)
 *   Phase 4: PR delivery — open PR when method=="pr" (skip for RC)
 *   EXIT: per-path status, exit 1 if any failed
 *
 * Tag creation never depends on file-write success. Each path checks
 * idempotency independently — no early return from the whole script.
 *
 * Decision: RC releases skip phase 2 — no changelog write and no commit on
 * main. With versionFile.releaseCommit, the RC version goes only into the
 * release commit. This differs from v6 which delivered RC changelog entries.
 *
 * Releases off: when version.tag.enabled and version.versionFile.enabled are
 * both false (and changelog is not on), the script prints one line and exits 0.
 *
 * Exit codes: 0 = success / no-op (no release label, releases off), 1 = any path failed
 *
 * Uses only Node.js built-in modules + gh CLI. No npm install required.
 */

'use strict';

/** @version 13 — release-on-main script version. Bump when behavior changes. */
const RELEASE_ON_MAIN_SCRIPT_VERSION = 13;

/** Max PRs fetched for release notes; hitting it means the notes may be incomplete. */
const PR_NOTES_LIMIT = 1000;

/** Trailer of a release commit. It names the commit that the release commit was made from. */
const RELEASE_SOURCE_TRAILER = 'Sdlc-Release-Source';

/** Max release commits between a tag and its source commit. */
const RELEASE_CHAIN_MAX_HOPS = 5;

/** Valid values of version.versionFile.fileType. */
const VERSION_FILE_TYPES = ['package.json', 'cargo.toml', 'pyproject.toml', 'pubspec.yaml', 'plugin.json', 'version-file'];

/** Allowed characters in a branch name passed to git push. */
const SAFE_REF = /^[A-Za-z0-9._\/-]+$/;

const fs   = require('node:fs');
const path = require('node:path');
const os   = require('node:os');
const { execFileSync } = require('node:child_process');

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// Every command runs as a program plus an argument list. No shell parses
// the arguments, so a tag, branch, or path with shell syntax stays plain text.
// On failure exec prints the error (with the program's stderr) and returns null.
function exec(file, args, opts = {}) {
  try {
    return execFileSync(file, args, { encoding: 'utf8', stdio: 'pipe', ...opts }).trim();
  } catch (err) {
    process.stderr.write(`${err.message.trim()}\n`);
    return null;
  }
}

/** Same as exec, but a failure throws (err.message holds the program's stderr). */
function execOrThrow(file, args, opts = {}) {
  return execFileSync(file, args, { encoding: 'utf8', stdio: 'pipe', ...opts }).trim();
}

/**
 * Build the hint shown when a push is rejected by a branch/tag ruleset.
 * Kept byte-for-byte identical (copy-pasted, not imported — payloads are
 * standalone scripts) in promote-release.cjs.
 *   secretName — configured version.pushAuth.secretName, i.e. the secret the
 *                scaffolded workflow actually reads (default RELEASE_TOKEN).
 *   tagPush    — true when the rejected ref is a tag. method = "pr" only
 *                reroutes the version-bump commit, so it is not offered then.
 *   prBranchPush — true when the rejected ref is the release/<tag> branch of
 *                method = "pr". That method is already in use, so it is not
 *                offered then.
 */
function rulesetPushHint({ secretName, tagPush, prBranchPush } = {}) {
  const secret = secretName || 'RELEASE_TOKEN';
  const lines = [
    'Push rejected by a branch/tag ruleset: the pushing identity is not on its bypass list',
    '(GITHUB_TOKEN can never bypass rulesets).',
    'If a GitHub App or PAT is already configured: add that App or user to the bypass list of',
    'every ruleset covering this ref, and check that the PAT has not expired.',
    'Otherwise fix one of:',
    '  1. Set repo variable RELEASE_APP_CLIENT_ID + secret RELEASE_APP_PRIVATE_KEY for a GitHub App',
    '     that is on the ruleset bypass list.',
    `  2. Set secret ${secret} to a fine-grained PAT of a user on the bypass list.`,
  ];
  if (!tagPush && !prBranchPush) lines.push('  3. Use version.method = "pr" (release commits go through a PR).');
  lines.push('Docs: https://github.com/rnagrodzki/sdlc-plugin/blob/main/docs/versioning.md#protected-branches-and-rulesets');
  return lines.join('\n');
}

/** Hint for a branch push with the default RELEASE_TOKEN secret. */
const RULESET_PUSH_HINT = rulesetPushHint();

/** @returns {string|null} hint when stderr is a ruleset rejection, else null */
function classifyPushError(stderr, hintOpts) {
  return /GH013|Repository rule violations|protected branch/i.test(String(stderr || ''))
    ? rulesetPushHint(hintOpts) : null;
}

/**
 * Tolerant read of version.pushAuth.secretName from .sdlc-v2/config.toml.
 * Returns '' on any failure — it only words an error hint, so it must never
 * throw or exit on the error path.
 */
function readPushAuthSecretName(repoRoot) {
  try {
    const raw = parseSimpleToml(fs.readFileSync(path.join(repoRoot, '.sdlc-v2', 'config.toml'), 'utf8'));
    const s = raw.version && raw.version.pushAuth && raw.version.pushAuth.secretName;
    return typeof s === 'string' ? s : '';
  } catch (_) {
    return '';
  }
}

/**
 * Like execOrThrow, but for `git push` calls: rewrites a ruleset-rejected
 * push's error message to lead with the ruleset hint before rethrowing.
 * hintOpts is passed on to rulesetPushHint.
 */
function execPushOrThrow(file, args, opts = {}, hintOpts = {}) {
  try {
    return execOrThrow(file, args, opts);
  } catch (err) {
    const hint = classifyPushError(err.stderr, {
      secretName: readPushAuthSecretName(opts.cwd || process.cwd()),
      tagPush: args.some((a) => /refs\/tags\//.test(a)),
      ...hintOpts,
    });
    if (hint) throw new Error(`${hint}\n\n${String(err.stderr).trim()}`);
    throw err;
  }
}

/**
 * Write content to a temp file, execute fn(tmpPath), then clean up.
 * Avoids shell injection by never interpolating user content into commands.
 */
function withTmpFile(content, fn) {
  const tmp = path.join(os.tmpdir(), `release-on-main-${Date.now()}-${Math.random().toString(36).slice(2)}.txt`);
  try {
    fs.writeFileSync(tmp, content, 'utf8');
    return fn(tmp);
  } finally {
    try { fs.unlinkSync(tmp); } catch (_) {}
  }
}

// ---------------------------------------------------------------------------
// Config (self-contained — no external lib dependency)
// ---------------------------------------------------------------------------

/**
 * Minimal TOML reader for the fixed `.sdlc-v2/config.toml` schema. Only
 * supports what that schema actually uses: `[table]` / `[table.sub]`
 * headers and `key = value` lines where value is a double- or
 * single-quoted string, `true`/`false`, or a bare number — no arrays,
 * inline tables, or multi-line strings. Not a general-purpose TOML parser;
 * scoped to the known-fixed `[version]` table shape this script reads.
 * Values keep their parsed type (string/boolean/number), so the old-flat-
 * shape validation below (typeof checks against a hand-edited config)
 * still works exactly as it did against a parsed JSON object.
 */
function parseTomlValue(raw) {
  let s = raw.trim();
  if (s.startsWith('"')) {
    let out = '';
    for (let i = 1; i < s.length; i++) {
      const c = s[i];
      if (c === '\\' && i + 1 < s.length) {
        const n = s[i + 1];
        out += n === 'n' ? '\n' : n === 't' ? '\t' : n;
        i++;
        continue;
      }
      if (c === '"') break;
      out += c;
    }
    return out;
  }
  if (s.startsWith("'")) {
    const end = s.indexOf("'", 1);
    return end >= 0 ? s.slice(1, end) : s.slice(1);
  }
  const hashIdx = s.indexOf('#');
  if (hashIdx >= 0) s = s.slice(0, hashIdx).trim();
  if (s === 'true') return true;
  if (s === 'false') return false;
  if (s !== '' && !Number.isNaN(Number(s))) return Number(s);
  return s;
}

function parseSimpleToml(content) {
  const root = {};
  let current = root;
  for (const rawLine of content.split('\n')) {
    const line = rawLine.trim();
    if (!line || line.startsWith('#')) continue;
    const tableMatch = line.match(/^\[([A-Za-z0-9_.-]+)\]$/);
    if (tableMatch) {
      current = root;
      for (const part of tableMatch[1].split('.')) {
        if (typeof current[part] !== 'object' || current[part] === null || Array.isArray(current[part])) {
          current[part] = {};
        }
        current = current[part];
      }
      continue;
    }
    const kvMatch = line.match(/^([A-Za-z0-9_-]+)\s*=\s*(.+)$/);
    if (!kvMatch) continue;
    current[kvMatch[1]] = parseTomlValue(kvMatch[2]);
  }
  return root;
}

// Same rule as config.VersionReleasesOff (internal/config/config.go).
// Reads the raw version table: an absent key or a text value never counts as false.
function releasesOff(version) {
  return version?.tag?.enabled === false &&
    version?.versionFile?.enabled === false &&
    version?.changelog?.enabled !== true;
}

/**
 * Read the version section from .sdlc-v2/config.toml and validate the
 * nested config shape. Old flat config shape triggers a hard error.
 *
 * Returns the validated config object with normalized sub-objects, or null
 * if no config file exists. The returned object has releasesOff: true when
 * both switches are written as false; that case skips the "at least one" check.
 * versionFile.releaseCommit = true needs both switches on and a known fileType
 * (or none), or the script exits 1.
 */
function readVersionConfig(repoRoot) {
  const currentPath = path.join(repoRoot, '.sdlc-v2', 'config.toml');
  if (!fs.existsSync(currentPath)) return null;
  let config;
  try {
    const raw = parseSimpleToml(fs.readFileSync(currentPath, 'utf8'));
    config = raw.version;
  } catch (err) {
    process.stderr.write(`Error parsing .sdlc-v2/config.toml: ${err.message}\n`);
    process.exit(1);
  }
  if (!config) return null;

  // Reject old flat config shape — no backward compat, no migration.
  if (typeof config.versionFile === 'string' ||
      'mode' in config ||
      'changelogMethod' in config ||
      typeof config.changelog === 'boolean' ||
      'rcAutoContinue' in config) {
    process.stderr.write(
      'Error: version config uses the old flat shape. ' +
      'Run `/setup --only version` to migrate to the new nested format.\n'
    );
    process.exit(1);
  }

  // Normalize sub-objects — missing sub-object = {enabled: false}. Only the
  // boolean true turns a switch on, as in the config check of the plugin: a
  // text value such as "false" must not count as on.
  const tag = config.tag && typeof config.tag === 'object'
    ? { enabled: config.tag.enabled === true, prefix: config.tag.prefix || '' }
    : { enabled: false, prefix: '' };

  const versionFile = config.versionFile && typeof config.versionFile === 'object'
    ? { enabled: config.versionFile.enabled === true, path: config.versionFile.path || '', fileType: config.versionFile.fileType || '', releaseCommit: config.versionFile.releaseCommit === true }
    : { enabled: false, path: '', fileType: '', releaseCommit: false };

  const changelog = config.changelog && typeof config.changelog === 'object'
    ? { enabled: config.changelog.enabled === true, file: config.changelog.file || 'CHANGELOG.md' }
    : { enabled: false, file: 'CHANGELOG.md' };

  // Same rule and text as the Go config check (internal/config/config.go).
  // Runs before the releases-off exemption, so both switches false is refused too.
  if (versionFile.releaseCommit && (!versionFile.enabled || !tag.enabled)) {
    process.stderr.write(
      'config: version.versionFile.releaseCommit = true needs version.versionFile.enabled = true ' +
      'and version.tag.enabled = true. Set both to true, or set releaseCommit to false\n'
    );
    process.exit(1);
  }

  // An unknown fileType reads as plain text everywhere else, so without this
  // check a typo fails only when the release commit is made.
  if (versionFile.releaseCommit && versionFile.fileType &&
      !VERSION_FILE_TYPES.includes(String(versionFile.fileType).toLowerCase())) {
    process.stderr.write(
      `config: unknown version file type "${versionFile.fileType}". ` +
      `Set version.versionFile.fileType to one of: ${VERSION_FILE_TYPES.join(', ')}\n`
    );
    process.exit(1);
  }

  const off = releasesOff(config);

  // Validate: at least one of tag or versionFile must be enabled, unless
  // both are explicitly false (releases off).
  if (!off && !tag.enabled && !versionFile.enabled) {
    process.stderr.write('Error: at least one of version.tag.enabled or version.versionFile.enabled must be true.\n');
    process.exit(1);
  }

  const method = config.method === 'push-with-secret' ? 'push' : (config.method || 'push');

  return {
    preRelease: config.preRelease || '',
    preReleasePolicy: config.preReleasePolicy || 'continue-rc',
    method,
    tag,
    versionFile,
    changelog,
    releasesOff: off,
  };
}

// ---------------------------------------------------------------------------
// PR discovery
// ---------------------------------------------------------------------------

/**
 * Find the merged PR that introduced HEAD, and extract its labels and body.
 * Returns null when no merged PR matches HEAD's SHA. Throws when gh fails or
 * prints invalid JSON: a skipped release must mean "no PR", never "gh failed".
 */
function findMergedPR(repoRoot) {
  const headSha = exec('git', ['rev-parse', 'HEAD'], { cwd: repoRoot });
  if (!headSha) {
    process.stderr.write('Could not determine HEAD SHA.\n');
    process.exit(1);
  }

  let prs;
  try {
    prs = JSON.parse(execOrThrow(
      'gh',
      ['pr', 'list', '--state', 'merged', '--search', headSha, '--json', 'number,body,labels', '--limit', '1'],
      { cwd: repoRoot }
    ));
  } catch (err) {
    throw new Error(`cannot look up the merged PR for ${headSha}: ${err.message.trim()}`);
  }

  return prs.length > 0 ? prs[0] : null;
}

/**
 * Extract the release label from PR labels.
 * Labels are objects: [{name: "release:minor"}, ...].
 * Returns the matched label string or null.
 */
function findReleaseLabel(labels) {
  if (!Array.isArray(labels)) return null;
  const re = /^release:(major|minor|patch)(-rc)?$/;
  for (const lbl of labels) {
    const name = typeof lbl === 'string' ? lbl : lbl.name;
    if (name && re.test(name)) return name;
  }
  return null;
}

/**
 * Parse the release label into { level, isRC }.
 * E.g. "release:minor-rc" → { level: "minor", isRC: true }
 */
function parseReleaseLabel(label) {
  const m = label.match(/^release:(major|minor|patch)(-rc)?$/);
  return { level: m[1], isRC: !!m[2] };
}

// ---------------------------------------------------------------------------
// PR body marker extraction
// ---------------------------------------------------------------------------

/**
 * Extract release notes from PR body markers injected by pr_apply.
 * Markers: <!-- release-notes-start --> ... <!-- release-notes-end -->
 * The notes block may start with a "## [version]" heading — strip it,
 * because we recompute the version at merge time.
 */
function extractNotesFromBody(body) {
  if (!body) return '';
  const startTag = '<!-- release-notes-start -->';
  const endTag = '<!-- release-notes-end -->';
  const si = body.indexOf(startTag);
  const ei = body.indexOf(endTag);
  if (si < 0 || ei < 0 || ei <= si) return '';

  let notes = body.slice(si + startTag.length, ei).trim();

  // Strip stale version heading (## [x.y.z] or ## [x.y.z-rcN]) that
  // prReleaseInjectMarkers may have inserted — we regenerate it.
  notes = notes.replace(/^##\s*\[[^\]]+\]\s*\n*/, '').trim();
  return notes;
}

/**
 * Check for the <!-- release-pre:rc --> marker in the body.
 */
function hasPreReleaseMarker(body) {
  return body && body.includes('<!-- release-pre:rc -->');
}

// ---------------------------------------------------------------------------
// Version resolution (same patterns as sibling scripts)
// ---------------------------------------------------------------------------

function readVersionFromFile(config, repoRoot) {
  const vf = config.versionFile || {};
  if (!vf.path) {
    process.stderr.write('config.versionFile.path is not set.\n');
    process.exit(1);
  }

  const versionFilePath = path.join(repoRoot, vf.path);
  if (!fs.existsSync(versionFilePath)) {
    process.stderr.write(`Version file not found: ${vf.path}\n`);
    process.exit(1);
  }

  const content = fs.readFileSync(versionFilePath, 'utf8');
  const fileType = (vf.fileType || '').toLowerCase();
  let version = null;

  if (fileType === 'package.json' || fileType === 'plugin.json') {
    try {
      version = JSON.parse(content).version || null;
    } catch (err) {
      process.stderr.write(`Error parsing ${vf.path}: ${err.message}\n`);
      process.exit(1);
    }
  } else if (fileType === 'cargo.toml' || fileType === 'pyproject.toml') {
    const match = content.match(/^\s*version\s*=\s*"([^"]+)"/m);
    version = match ? match[1] : null;
  } else if (fileType === 'pubspec.yaml') {
    const match = content.match(/^\s*version\s*:\s*(\S+)/m);
    version = match ? match[1] : null;
  } else {
    // version-file: plain text
    version = content.trim().split('\n')[0].trim() || null;
  }

  if (!version) {
    process.stderr.write(`Could not read version from ${vf.path}\n`);
    process.exit(1);
  }

  return version;
}

/**
 * Highest final X.Y.Z tag, without prefix, or null when the repo has none.
 * A failed git call throws, so it never reads as "no tags".
 */
function highestSemverTag(repoRoot, tagPrefix) {
  const out = execOrThrow('git', ['tag', '--list', '--sort=-v:refname'], { cwd: repoRoot });
  if (!out) return null;

  for (const t of out.split('\n')) {
    let v = t;
    if (tagPrefix && v.startsWith(tagPrefix)) {
      v = v.slice(tagPrefix.length);
    } else if (tagPrefix) {
      continue; // doesn't match prefix
    }
    v = v.replace(/^v/, '');
    if (/^\d+\.\d+\.\d+$/.test(v)) return v;
  }
  return null;
}

// ---------------------------------------------------------------------------
// Semver helpers
// ---------------------------------------------------------------------------

function parseSemver(s) {
  s = s.replace(/^v/, '');
  // Strip pre-release suffix for core comparison.
  const core = s.split('-')[0];
  const parts = core.split('.');
  if (parts.length !== 3) return null;
  const nums = parts.map(Number);
  if (nums.some(isNaN)) return null;
  return { major: nums[0], minor: nums[1], patch: nums[2] };
}

function semverGreater(a, b) {
  const sa = parseSemver(a);
  const sb = parseSemver(b);
  if (!sa || !sb) return false;
  if (sa.major !== sb.major) return sa.major > sb.major;
  if (sa.minor !== sb.minor) return sa.minor > sb.minor;
  return sa.patch > sb.patch;
}

function bumpSemver(version, level) {
  const sv = parseSemver(version);
  if (!sv) {
    process.stderr.write(`Invalid semver: ${version}\n`);
    process.exit(1);
  }
  switch (level) {
    case 'major': return `${sv.major + 1}.0.0`;
    case 'minor': return `${sv.major}.${sv.minor + 1}.0`;
    case 'patch': return `${sv.major}.${sv.minor}.${sv.patch + 1}`;
    default:
      process.stderr.write(`Unknown bump level: ${level}\n`);
      process.exit(1);
  }
}

// ---------------------------------------------------------------------------
// Version file write (regex-based, format-preserving for top-level "version")
// ---------------------------------------------------------------------------

/**
 * Write a new version into the version file, preserving surrounding formatting.
 * Only the first match of the version pattern is replaced.
 */
function writeVersionToFile(config, repoRoot, newVer) {
  const vf = config.versionFile || {};
  const versionFilePath = path.join(repoRoot, vf.path);
  const content = fs.readFileSync(versionFilePath, 'utf8');
  const fileType = (vf.fileType || '').toLowerCase();
  let updated;

  if (fileType === 'package.json' || fileType === 'plugin.json') {
    // Regex-based: replace the first "version": "..." keeping surrounding whitespace.
    updated = content.replace(
      /("version"\s*:\s*")([^"]*?)(")/,
      `$1${newVer}$3`
    );
  } else if (fileType === 'cargo.toml' || fileType === 'pyproject.toml') {
    updated = content.replace(
      /(^\s*version\s*=\s*")([^"]*?)(")/m,
      `$1${newVer}$3`
    );
  } else if (fileType === 'pubspec.yaml') {
    updated = content.replace(
      /(^\s*version\s*:\s*)(\S+)/m,
      `$1${newVer}`
    );
  } else {
    // Plain text version file — replace entire content.
    updated = newVer + '\n';
  }

  if (updated === content && !content.includes(newVer)) {
    process.stderr.write(`Warning: version pattern not matched in ${vf.path}; file unchanged.\n`);
  }
  fs.writeFileSync(versionFilePath, updated, 'utf8');
}

// ---------------------------------------------------------------------------
// Release commit — a commit off the branch whose version file names the tag
// ---------------------------------------------------------------------------

/**
 * Return content with its version set to `version`. Pure: reads and writes no
 * file. Throws for an unknown or empty fileType and for content with no
 * version, so a release commit never holds a wrong version.
 */
function replaceVersion(content, fileType, version) {
  const type = String(fileType || '').toLowerCase();
  const noVersion = () => new Error(`replaceVersion: no version found in the ${type} content`);

  if (type === 'version-file') {
    if (!content.trim()) throw noVersion();
    return `${version}\n`;
  }

  const isJson = type === 'package.json' || type === 'plugin.json';
  let pattern;
  if (isJson) {
    pattern = /("version"\s*:\s*")[^"]+/;
  } else if (type === 'cargo.toml' || type === 'pyproject.toml') {
    pattern = /(^[ \t]*version[ \t]*=[ \t]*")[^"\n]+/m;
  } else if (type === 'pubspec.yaml') {
    pattern = /(^[ \t]*version[ \t]*:[ \t]*)\S+/m;
  } else {
    throw new Error(`replaceVersion: unknown version file type "${fileType}". ` +
      `Set version.versionFile.fileType to one of: ${VERSION_FILE_TYPES.join(', ')}`);
  }

  if (!pattern.test(content)) throw noVersion();
  const updated = content.replace(pattern, (_, before) => before + version);
  // The first "version" key of a JSON file can belong to a nested object.
  if (isJson && JSON.parse(updated).version !== version) {
    throw new Error(`replaceVersion: the first "version" key of the ${type} content is not the top-level one`);
  }
  return updated;
}

/**
 * Create a commit on top of parentSha that changes only the version file.
 * Uses git plumbing with a temporary index, so HEAD, the index and the working
 * tree do not change. The commit is local: the caller tags and pushes it.
 * Returns the SHA of the new commit. Each error of the version file names its
 * path and the config key to check.
 */
function createReleaseCommit({ repoRoot, parentSha, filePath, fileType, version, tag }) {
  const parent = execOrThrow('git', ['rev-parse', '--verify', `${parentSha}^{commit}`], { cwd: repoRoot });

  // One entry: "<mode> blob <sha>\t<path>". The path is the one git stores.
  const entry = execOrThrow('git', ['ls-tree', '-z', '--full-tree', parent, '--', filePath], { cwd: repoRoot });
  const m = entry.match(/^(100\d{3}) blob ([0-9a-f]+)\t([^\0]+)\0?$/);
  if (!m) {
    const kind = { '040000': 'a folder', '120000': 'a symlink', '160000': 'a submodule' }[entry.slice(0, 6)];
    throw new Error(`createReleaseCommit: "${filePath}" ${kind ? `is ${kind}, not a regular file,` : 'does not exist'} in commit ${parent}. ` +
      'Set version.versionFile.path to a regular file, relative to the repo root');
  }
  const [, mode, blob, storedPath] = m;

  let updated;
  try {
    // Not execOrThrow: it trims the output, and the file content must stay exact.
    const content = execFileSync('git', ['cat-file', 'blob', blob], { cwd: repoRoot, encoding: 'utf8', stdio: 'pipe' });
    updated = replaceVersion(content, fileType, version);
  } catch (err) {
    throw new Error(`createReleaseCommit: cannot set the version in "${filePath}" of commit ${parent}: ${err.message.trim()}. ` +
      'Check version.versionFile.path and version.versionFile.fileType, and the version in that file', { cause: err });
  }
  const newBlob = execOrThrow('git', ['hash-object', '-w', '--stdin'], { cwd: repoRoot, input: updated });

  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'release-commit-'));
  try {
    const opts = { cwd: repoRoot, env: { ...process.env, GIT_INDEX_FILE: path.join(tmpDir, 'index') } };
    execOrThrow('git', ['read-tree', parent], opts);
    execOrThrow('git', ['update-index', '--cacheinfo', `${mode},${newBlob},${storedPath}`], opts);
    const tree = execOrThrow('git', ['write-tree'], opts);
    return execOrThrow('git', ['commit-tree', tree, '-p', parent, '-F', '-'],
      { cwd: repoRoot, input: `release: ${tag}\n\n${RELEASE_SOURCE_TRAILER}: ${parent}\n` });
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
}

/**
 * Follow the release-commit trailers from sha to the first commit with no
 * trailer. Returns sha when that commit has no trailer. Throws when git fails
 * (no err.code of this function), when a trailer does not hold exactly one full
 * SHA (err.code 'BAD_TRAILER'), and when the chain has more than
 * RELEASE_CHAIN_MAX_HOPS hops (err.code 'TOO_MANY_HOPS').
 */
function resolveSourceCommit(sha, repoRoot) {
  const chainError = (code, text) => Object.assign(new Error(
    `resolveSourceCommit: ${text}. Check the ${RELEASE_SOURCE_TRAILER} trailer of each commit from the tag down`
  ), { code });
  let current = sha;
  for (let hops = 0; ; hops++) {
    const source = execOrThrow(
      'git',
      ['log', '-1', `--format=%(trailers:key=${RELEASE_SOURCE_TRAILER},valueonly)`, current],
      { cwd: repoRoot }
    );
    if (!source) return current;
    if (!/^[0-9a-f]{40}$/.test(source)) {
      throw chainError('BAD_TRAILER', `commit ${current} has a bad ${RELEASE_SOURCE_TRAILER} trailer: "${source}"`);
    }
    if (hops === RELEASE_CHAIN_MAX_HOPS) {
      throw chainError('TOO_MANY_HOPS', `the release chain has more than ${RELEASE_CHAIN_MAX_HOPS} hops (stopped at ${current})`);
    }
    current = source;
  }
}

/** resolveSourceCommit for the commit of a tag. A failure names the tag. */
function tagSourceCommit(tag, tagSha, repoRoot) {
  try {
    return resolveSourceCommit(tagSha, repoRoot);
  } catch (err) {
    throw Object.assign(new Error(
      `cannot find the source commit of tag ${tag}: ${err.message.trim()}`, { cause: err }
    ), { code: err.code });
  }
}

// ---------------------------------------------------------------------------
// Changelog
// ---------------------------------------------------------------------------

/**
 * Prepend a changelog entry. Format matches internal/version/changelog.go:
 *   ## [version] - YYYY-MM-DD
 *
 *   notes
 *
 * Creates the file with a "# Changelog" heading if it doesn't exist.
 */
function prependChangelog(repoRoot, changelogFile, version, notes) {
  const clPath = path.join(repoRoot, changelogFile);
  const date = new Date().toISOString().slice(0, 10);
  const header = `## [${version}] - ${date}`;
  const section = header + '\n\n' + (notes || '').replace(/\n+$/, '') + '\n';

  if (!fs.existsSync(clPath)) {
    fs.writeFileSync(clPath, '# Changelog\n\n' + section, 'utf8');
    return clPath;
  }

  const old = fs.readFileSync(clPath, 'utf8');
  let content;
  if (old.startsWith('# ')) {
    const idx = old.indexOf('\n');
    if (idx < 0) {
      content = old + '\n\n' + section;
    } else {
      const rest = old.slice(idx).replace(/^\n+/, '');
      content = old.slice(0, idx) + '\n\n' + section + '\n' + rest;
    }
  } else {
    content = section + '\n' + old;
  }
  fs.writeFileSync(clPath, content, 'utf8');
  return clPath;
}

/**
 * Check if a changelog heading for the given version already exists.
 */
function changelogHeadingExists(repoRoot, changelogFile, version) {
  const clPath = path.join(repoRoot, changelogFile);
  if (!fs.existsSync(clPath)) return false;
  const content = fs.readFileSync(clPath, 'utf8');
  return content.includes(`## [${version}]`);
}

/**
 * Find the last non-RC semver tag by scanning git tags and filtering out
 * anything matching *-rc*.  Returns the version string (without prefix) or
 * null if no final tag exists. A failed git call throws: a null here would
 * drop the notes of every PR since the last release.
 */
function findLastFinalTag(repoRoot, tagPrefix) {
  const out = execOrThrow('git', ['tag', '--list', '--sort=-v:refname'], { cwd: repoRoot });
  if (!out) return null;

  for (const t of out.split('\n')) {
    if (!t.trim()) continue;
    // Filter out RC tags
    if (t.includes('-rc')) continue;

    let v = t;
    if (tagPrefix && v.startsWith(tagPrefix)) {
      v = v.slice(tagPrefix.length);
    } else if (tagPrefix) {
      continue; // doesn't match prefix
    }
    // Match semver format: x.y.z. The tag is exactly <prefix>x.y.z, as in
    // findLatestStableTag of promote-release.cjs: the caller builds the tag name
    // back from the prefix and this version.
    if (/^\d+\.\d+\.\d+$/.test(v)) return v;
  }
  return null;
}

/**
 * Collect release notes from all PRs merged since a given tag.
 * Uses gh pr list to get merged PRs, then extracts release notes from
 * each PR body. PRs without release notes contribute their title as a
 * single bullet point.
 */
function collectNotesSinceTag(repoRoot, tag) {
  if (!tag) return [];

  // Get the date of the source commit of the tag. A release commit is newer:
  // its date would drop the PRs merged between the source commit and the release.
  const tagSha = tagCommit(tag, repoRoot);
  if (!tagSha) throw new Error(`collectNotesSinceTag: cannot read date of tag ${tag}: the tag does not exist`);
  const srcSha = tagSourceCommit(tag, tagSha, repoRoot);
  let tagDate;
  try {
    tagDate = execOrThrow('git', ['log', '-1', '--format=%cI', srcSha], { cwd: repoRoot });
  } catch (err) {
    throw new Error(`collectNotesSinceTag: cannot read date of tag ${tag}: ${err.message.trim()}`, { cause: err });
  }

  // Find all merged PRs since this date
  const searchQuery = `merged:>=${tagDate}`;
  const out = exec(
    'gh',
    ['pr', 'list', '--state', 'merged', '--base', 'main', '--search', searchQuery,
     '--json', 'number,title,body', '--limit', String(PR_NOTES_LIMIT)],
    { cwd: repoRoot }
  );
  if (out === null) {
    throw new Error('collectNotesSinceTag: gh pr list failed — release notes would be incomplete');
  }
  if (!out) return [];

  let prList = [];
  try {
    prList = JSON.parse(out);
  } catch (e) {
    throw new Error(`collectNotesSinceTag: cannot parse gh pr list output: ${e.message}`);
  }
  if (prList.length >= PR_NOTES_LIMIT) {
    throw new Error(`collectNotesSinceTag: reached the ${PR_NOTES_LIMIT} PR limit — notes may be incomplete`);
  }

  const notes = [];
  for (const pr of prList) {
    const prNotes = extractNotesFromBody(pr.body);
    if (prNotes) {
      notes.push(prNotes);
    } else {
      // Fallback to PR title as bullet
      notes.push(`- ${pr.title}`);
    }
  }
  return notes;
}

/**
 * Aggregate notes from multiple PRs by keep-a-changelog category.
 * Parses ### Added/Changed/Fixed/Removed headings and deduplicates
 * identical items within each category. Returns a single string with
 * merged sections.
 */
function aggregateNotesByCategory(notesList) {
  if (!notesList || notesList.length === 0) return '';

  const categories = {
    'Added': new Set(),
    'Changed': new Set(),
    'Fixed': new Set(),
    'Removed': new Set(),
    'Other': new Set(),
  };

  // Parse each notes block and extract items by category
  for (const notes of notesList) {
    if (!notes) continue;

    // Split by category headers
    const lines = notes.split('\n');
    let currentCategory = 'Other';

    for (const line of lines) {
      const trimmed = line.trim();

      // Check if this line is a category header
      if (trimmed.startsWith('### Added')) {
        currentCategory = 'Added';
        continue;
      }
      if (trimmed.startsWith('### Changed')) {
        currentCategory = 'Changed';
        continue;
      }
      if (trimmed.startsWith('### Fixed')) {
        currentCategory = 'Fixed';
        continue;
      }
      if (trimmed.startsWith('### Removed')) {
        currentCategory = 'Removed';
        continue;
      }

      // If it's a bullet point or non-empty content, add to current category
      if (trimmed.startsWith('- ') || trimmed.startsWith('* ')) {
        categories[currentCategory].add(trimmed);
      } else if (trimmed && !trimmed.startsWith('#')) {
        // Non-heading, non-bullet content — wrap as bullet if not empty
        categories[currentCategory].add(`- ${trimmed}`);
      }
    }
  }

  // Build output, only including categories with content
  const result = [];
  for (const cat of ['Added', 'Changed', 'Fixed', 'Removed']) {
    if (categories[cat].size > 0) {
      result.push(`### ${cat}`);
      for (const item of Array.from(categories[cat]).sort()) {
        result.push(item);
      }
      result.push('');
    }
  }

  // Add Other if any uncategorized items
  if (categories['Other'].size > 0) {
    for (const item of Array.from(categories['Other']).sort()) {
      result.push(item);
    }
  }

  return result.join('\n').trim();
}

// ---------------------------------------------------------------------------
// PR-based file delivery — pushes staged commit on HEAD to a dedicated
// branch and opens a PR back into the release branch.
// ---------------------------------------------------------------------------

/**
 * Push HEAD to `prBranch` on origin and open a PR into `baseBranch` with
 * the given title. Auto-merge is requested; non-fatal if unavailable.
 */
function pushFilesViaPR(repoRoot, baseBranch, prBranch, prTitle) {
  execPushOrThrow('git', ['push', 'origin', `HEAD:${prBranch}`], { cwd: repoRoot }, { prBranchPush: true });

  const body = `Auto-generated file updates for ${prTitle}.\n\nThis PR was created by the release workflow.`;
  withTmpFile(body, (tmpPath) => {
    execOrThrow(
      'gh',
      ['pr', 'create', '--base', baseBranch, '--head', prBranch,
       '--title', prTitle, '--body-file', tmpPath, '--label', 'no-release'],
      { cwd: repoRoot }
    );
  });
  console.log(`Release PR opened: ${prBranch} -> ${baseBranch}`);

  try {
    execOrThrow('gh', ['pr', 'merge', prBranch, '--auto', '--squash', '--delete-branch'], { cwd: repoRoot });
    console.log('Auto-merge enabled for release PR.');
  } catch (err) {
    console.log(`WARNING: auto-merge not enabled for ${prBranch}: ${err.message.trim()}. Merge it manually.`);
  }
}

// ---------------------------------------------------------------------------
// RC helpers
// ---------------------------------------------------------------------------

/**
 * The RC tags of a base version. Format: <prefix><base>-rc<N> (no dot), e.g.
 * v1.3.0-rc1, v1.3.0-rc2. Only an exact tag counts: the text after "-rc" must
 * be digits only. Other tags of the base, such as v1.3.0-rc7-test, are ignored.
 * This is the only RC tag filter of the script.
 * @returns {{exact: Array<{tag: string, num: number}>, ignored: string[]}}
 */
function rcTagsOfBase(repoRoot, tagPrefix, base) {
  const needle = `${tagPrefix}${base}-rc`;
  const exact = [];
  const ignored = [];
  for (const t of execOrThrow('git', ['tag', '--list'], { cwd: repoRoot }).split('\n')) {
    if (!t.startsWith(needle)) continue;
    const suffix = t.slice(needle.length);
    if (/^\d+$/.test(suffix)) exact.push({ tag: t, num: parseInt(suffix, 10) });
    else ignored.push(t);
  }
  return { exact, ignored };
}

/**
 * Find the next RC number for a given base version by scanning existing tags.
 * The log names the ignored tags. Same rule as findNextRCNumber in
 * verify-release-intent.cjs: release-scripts-rules.test.cjs runs both on one table.
 */
function findNextRCNumber(repoRoot, tagPrefix, targetBase) {
  const { exact, ignored } = rcTagsOfBase(repoRoot, tagPrefix, targetBase);
  if (ignored.length > 0) console.log(`Ignored tags (not an exact RC tag): ${ignored.join(', ')}`);
  return exact.reduce((max, { num }) => Math.max(max, num), 0) + 1;
}

/**
 * Returns the RC tag of `base` whose release commit has source `mergeSha`, or null.
 * A re-run for the same merge reuses this tag. A tag directly on mergeSha does
 * not count: that commit is no release commit, so it does not name the RC version.
 * The highest RC number wins. A tag with a bad release chain is skipped with a
 * warning, so one bad tag does not block the next RC. Throws when git fails: a
 * null then would make a second RC for the same merge.
 */
function findRcTagForSource(repoRoot, tagPrefix, base, mergeSha) {
  const { exact } = rcTagsOfBase(repoRoot, tagPrefix, base);
  for (const { tag } of exact.sort((a, b) => b.num - a.num)) {
    const tagSha = tagCommit(tag, repoRoot);
    if (tagSha === mergeSha) continue;
    try {
      if (tagSourceCommit(tag, tagSha, repoRoot) === mergeSha) return tag;
    } catch (err) {
      if (err.code !== 'BAD_TRAILER' && err.code !== 'TOO_MANY_HOPS') throw err;
      console.log(`WARNING: skipped an RC tag: ${err.message}`);
    }
  }
  return null;
}

// ---------------------------------------------------------------------------
// Idempotency
// ---------------------------------------------------------------------------

/**
 * Resolve a tag to its commit SHA. Returns null when the tag is absent (git
 * exit status 1). Any other git failure throws, so it never reads as "absent".
 */
function tagCommit(tag, repoRoot) {
  try {
    return execOrThrow('git', ['rev-parse', '--verify', '--quiet', `${tag}^{commit}`], { cwd: repoRoot });
  } catch (err) {
    if (err.status === 1) return null;
    throw err;
  }
}

/**
 * Check if a commit is an ancestor of (or equal to) another. Git answers "no"
 * with exit status 1. Any other git failure throws, so it never reads as "no".
 */
function isAncestor(ancestor, descendant, repoRoot) {
  try {
    execOrThrow('git', ['merge-base', '--is-ancestor', ancestor, descendant], { cwd: repoRoot });
    return true;
  } catch (err) {
    if (err.status === 1) return false;
    throw err;
  }
}

/**
 * Check if a tag already exists and is reachable from HEAD (ancestor or equal).
 * A tag on a release commit is off the branch, so its source commit is checked.
 * Returns 'reachable' | 'unreachable' | 'missing'. Throws when git fails.
 */
function checkTagState(tag, repoRoot) {
  const tagSha = tagCommit(tag, repoRoot);
  if (!tagSha) return 'missing';

  const srcSha = tagSourceCommit(tag, tagSha, repoRoot);
  if (isAncestor(srcSha, 'HEAD', repoRoot)) return 'reachable';
  // Also check the reverse: HEAD is an ancestor of tag commit (re-run after
  // version-bump commit was made).
  return isAncestor('HEAD', srcSha, repoRoot) ? 'reachable' : 'unreachable';
}

// ---------------------------------------------------------------------------
// Tag target resolution
// ---------------------------------------------------------------------------

/**
 * SHA of the chore(release) bump commit of `version` on origin, or null when
 * origin has none. A failed git call throws: a null there would make a second
 * bump commit, or put the tag on the merge commit.
 */
function findBumpCommitOnOrigin(branch, version, repoRoot) {
  return execOrThrow(
    'git',
    ['log', `origin/${branch}`, `--grep=chore(release): ${version}`, '--format=%H', '-1'],
    { cwd: repoRoot }
  ) || null;
}

/**
 * Resolve the SHA to tag. Priority:
 *   1. bumpCommitSHA — SHA of the chore(release) commit pushed in phase 2
 *   2. grep origin — find existing chore(release) commit on origin (re-run)
 *   3. mergeSha — the merge commit that triggered this workflow
 *
 * Never uses git rev-parse HEAD at phase 3 time — that could be a local
 * bump commit not yet on origin. Throws when git fails.
 */
function resolveTagTarget(bumpCommitSHA, branch, version, mergeSha, repoRoot) {
  return bumpCommitSHA || findBumpCommitOnOrigin(branch, version, repoRoot) || mergeSha;
}

// ---------------------------------------------------------------------------
// Phases 2–4: the release executor (extracted for testability)
// ---------------------------------------------------------------------------

/**
 * Execute phases 2–4 of the release flow. Returns per-path status map.
 * Nothing inside this function calls process.exit — errors are caught
 * per-path and recorded as 'failed'.
 *
 * @param {Object} opts
 * @param {string} opts.repoRoot
 * @param {Object} opts.config - validated config from readVersionConfig
 * @param {string} opts.newVersion - e.g. "1.0.1" or "1.0.1-rc2"
 * @param {string} opts.newTag - e.g. "v1.0.1"
 * @param {boolean} opts.isRCRelease
 * @param {string} opts.notes - release notes text
 * @param {string} opts.branch - target branch (e.g. "main")
 * @param {string} opts.mergeSha - SHA of the merge commit (captured before phase 2)
 * @returns {{ versionFile: string, changelog: string, tag: string }}
 */
function runRelease({ repoRoot, config, newVersion, newTag, isRCRelease, notes, branch, mergeSha }) {
  // Per-path status: 'pending' for enabled paths, 'skipped' for disabled.
  const pathStatus = {
    versionFile: config.versionFile.enabled && !isRCRelease ? 'pending' : 'skipped',
    changelog: config.changelog.enabled && !isRCRelease ? 'pending' : 'skipped',
    tag: config.tag.enabled ? 'pending' : 'skipped',
  };

  // Check for an existing bump commit on origin — if found, phase 2 is a
  // no-op and we use that SHA as tag target (handles re-run after partial
  // failure where push succeeded but tag did not). When git cannot answer,
  // phase 2 fails and writes nothing: a guess could push a second bump commit.
  let bumpCommitOnOrigin = null;
  let bumpLookupFailed = false;
  if (!isRCRelease) {
    try {
      bumpCommitOnOrigin = findBumpCommitOnOrigin(branch, newVersion, repoRoot);
    } catch (err) {
      bumpLookupFailed = true;
      process.stderr.write(`Phase 2 failed: cannot look up the bump commit of ${newVersion} on origin/${branch}: ${err.message.trim()}\n`);
      for (const p of ['versionFile', 'changelog']) {
        if (pathStatus[p] === 'pending') pathStatus[p] = 'failed';
      }
    }
    if (bumpCommitOnOrigin) {
      console.log(`Found existing bump commit on origin: ${bumpCommitOnOrigin.slice(0, 8)}`);
      // File writes already landed — skip phase 2.
      if (pathStatus.versionFile === 'pending') pathStatus.versionFile = 'skipped';
      if (pathStatus.changelog === 'pending') pathStatus.changelog = 'skipped';
    }
  }

  // =========================================================================
  // PHASE 2: File writes (skip for RC; skip if the bump commit already exists)
  // =========================================================================

  let bumpCommitSHA = null;

  if (isRCRelease) {
    console.log('RC release: skipping phase 2 (file writes).');
  } else if (bumpCommitOnOrigin) {
    console.log('Bump commit already on origin: skipping phase 2 (file writes).');
  } else if (bumpLookupFailed) {
    console.log('Bump commit lookup failed: skipping phase 2 (file writes).');
  } else if (config.method === 'push') {
    // --- Push method: write files, commit, push to main ---
    try {
      // Version file — write unconditionally; git detects no-op via staging.
      if (pathStatus.versionFile === 'pending') {
        writeVersionToFile(config, repoRoot, newVersion);
        execOrThrow('git', ['add', '--', config.versionFile.path], { cwd: repoRoot });
        console.log(`Version file updated: ${config.versionFile.path} -> ${newVersion}`);
        pathStatus.versionFile = 'ok';
      }

      // Changelog
      if (pathStatus.changelog === 'pending') {
        const changelogFile = config.changelog.file;
        if (changelogHeadingExists(repoRoot, changelogFile, newVersion)) {
          console.log(`Changelog heading for ${newVersion} already exists — skipping.`);
          pathStatus.changelog = 'skipped';
        } else {
          prependChangelog(repoRoot, changelogFile, newVersion, notes);
          execOrThrow('git', ['add', '--', changelogFile], { cwd: repoRoot });
          console.log(`Changelog updated: ${changelogFile}`);
          pathStatus.changelog = 'ok';
        }
      }

      // Commit and push if there are staged changes.
      let hasStagedChanges;
      try {
        execFileSync('git', ['diff', '--cached', '--quiet'], { cwd: repoRoot, stdio: 'pipe' });
        hasStagedChanges = false;
      } catch (err) {
        if (err.status === 1) {
          hasStagedChanges = true;
        } else {
          throw new Error(`git diff --cached --quiet failed (exit ${err.status}): ${err.message}`);
        }
      }

      if (hasStagedChanges) {
        const commitMsg = `chore(release): ${newVersion}`;
        withTmpFile(commitMsg, (tmpPath) => {
          execOrThrow('git', ['commit', '-F', tmpPath], { cwd: repoRoot });
        });
        execPushOrThrow('git', ['push', 'origin', `HEAD:${branch}`], { cwd: repoRoot });
        bumpCommitSHA = execOrThrow('git', ['rev-parse', 'HEAD'], { cwd: repoRoot });
        console.log(`Committed and pushed bump commit to ${branch}.`);
      } else {
        console.log('No staged changes after file writes — files already at target.');
        // Writes produced no diff: mark as skipped (idempotent).
        if (pathStatus.versionFile === 'ok') pathStatus.versionFile = 'skipped';
        if (pathStatus.changelog === 'ok') pathStatus.changelog = 'skipped';
      }
    } catch (err) {
      process.stderr.write(`Phase 2 (push) failed: ${err.message}\n`);
      for (const p of ['versionFile', 'changelog']) {
        if (pathStatus[p] === 'pending' || pathStatus[p] === 'ok') pathStatus[p] = 'failed';
      }
    }
  } else if (config.method === 'pr') {
    // --- PR method: write files locally, commit (push in phase 4) ---
    try {
      let anyFileWritten = false;

      // Version file
      if (pathStatus.versionFile === 'pending') {
        writeVersionToFile(config, repoRoot, newVersion);
        execOrThrow('git', ['add', '--', config.versionFile.path], { cwd: repoRoot });
        console.log(`Version file updated: ${config.versionFile.path} -> ${newVersion}`);
        pathStatus.versionFile = 'ok';
        anyFileWritten = true;
      }

      // Changelog
      if (pathStatus.changelog === 'pending') {
        const changelogFile = config.changelog.file;
        if (changelogHeadingExists(repoRoot, changelogFile, newVersion)) {
          console.log(`Changelog heading for ${newVersion} already exists — skipping.`);
          pathStatus.changelog = 'skipped';
        } else {
          prependChangelog(repoRoot, changelogFile, newVersion, notes);
          execOrThrow('git', ['add', '--', changelogFile], { cwd: repoRoot });
          console.log(`Changelog updated: ${changelogFile}`);
          pathStatus.changelog = 'ok';
          anyFileWritten = true;
        }
      }

      // Commit locally (push happens in phase 4).
      if (anyFileWritten) {
        const commitMsg = `chore(release): ${newVersion}`;
        withTmpFile(commitMsg, (tmpPath) => {
          execOrThrow('git', ['commit', '-F', tmpPath], { cwd: repoRoot });
        });
        console.log('Local commit created for PR delivery.');
      }
    } catch (err) {
      process.stderr.write(`Phase 2 (pr) failed: ${err.message}\n`);
      for (const p of ['versionFile', 'changelog']) {
        if (pathStatus[p] === 'pending' || pathStatus[p] === 'ok') pathStatus[p] = 'failed';
      }
    }
  }

  // =========================================================================
  // PHASE 3: Tag — NEVER blocked by phase 2 failures
  // =========================================================================

  if (pathStatus.tag === 'pending') {
    try {
      const tagState = checkTagState(newTag, repoRoot);
      if (tagState === 'reachable') {
        console.log(`Tag ${newTag} already exists and is reachable. Skipping.`);
        pathStatus.tag = 'skipped';
      } else if (tagState === 'unreachable') {
        process.stderr.write(`Tag ${newTag} exists but is NOT reachable from HEAD. Refusing to overwrite.\n`);
        pathStatus.tag = 'failed';
      } else {
        // Tag is missing — create it.
        // With releaseCommit on, an RC and a pr-method final have no pushed bump
        // commit that names the version, so the tag goes on a release commit. A
        // failure here fails the tag path: the merge commit is no fallback.
        const needsReleaseCommit = config.versionFile.releaseCommit === true &&
          (isRCRelease || config.method === 'pr');
        const tagTarget = needsReleaseCommit
          ? createReleaseCommit({
            repoRoot,
            parentSha: mergeSha,
            filePath: config.versionFile.path,
            // No fileType means plain text, as in readVersionFromFile and writeVersionToFile.
            fileType: config.versionFile.fileType || 'version-file',
            version: newVersion,
            tag: newTag,
          })
          : resolveTagTarget(bumpCommitSHA, branch, newVersion, mergeSha, repoRoot);
        const tagMessage = notes || `Release ${newTag}`;
        withTmpFile(tagMessage, (tmpPath) => {
          execOrThrow('git', ['tag', '-a', newTag, '-F', tmpPath, tagTarget], { cwd: repoRoot });
        });
        try {
          execPushOrThrow('git', ['push', 'origin', `refs/tags/${newTag}`], { cwd: repoRoot });
        } catch (err) {
          // Drop the local tag so a re-run does not trip on a tag that never
          // reached the remote.
          if (exec('git', ['tag', '-d', newTag], { cwd: repoRoot }) === null) {
            console.log(`WARNING: could not delete local tag ${newTag} after the failed push. Delete it by hand before a re-run.`);
          }
          throw err;
        }
        console.log(`Tag ${newTag} created at ${tagTarget.slice(0, 8)} and pushed.`);

        if (!isRCRelease) {
          // Create GitHub Release only for final releases.
          withTmpFile(notes || `Release ${newTag}`, (tmpPath) => {
            execOrThrow(
              'gh',
              ['release', 'create', newTag, '--title', newTag, '--notes-file', tmpPath],
              { cwd: repoRoot }
            );
          });
          console.log(`GitHub release created for ${newTag}.`);
        } else {
          console.log(`RC release: skipping GitHub Release creation for ${newTag}.`);
        }
        pathStatus.tag = 'ok';
      }
    } catch (err) {
      process.stderr.write(`Phase 3 (tag) failed: ${err.message}\n`);
      pathStatus.tag = 'failed';
    }
  }

  // =========================================================================
  // PHASE 4: PR delivery — open PR when method=="pr" (skip for RC)
  // =========================================================================

  if (!isRCRelease && config.method === 'pr' &&
      (pathStatus.versionFile === 'ok' || pathStatus.changelog === 'ok')) {
    try {
      const releaseBranch = `release/${newTag}`;
      pushFilesViaPR(repoRoot, branch, releaseBranch, `chore(release): ${newVersion}`);
    } catch (err) {
      process.stderr.write(`Phase 4 (PR delivery) failed: ${err.message}\n`);
      // Mark file-writing paths as failed since delivery failed.
      for (const p of ['versionFile', 'changelog']) {
        if (pathStatus[p] === 'ok') pathStatus[p] = 'failed';
      }
    }
  }

  // =========================================================================
  // EXIT: log per-path status, treat leftover 'pending' as 'failed'
  // =========================================================================

  for (const p of ['versionFile', 'changelog', 'tag']) {
    if (pathStatus[p] === 'pending') pathStatus[p] = 'failed';
  }

  console.log(`Path status: tag=${pathStatus.tag} versionFile=${pathStatus.versionFile} changelog=${pathStatus.changelog}`);
  return pathStatus;
}

// ---------------------------------------------------------------------------
// Main — phase 1 + orchestration
// ---------------------------------------------------------------------------

function main() {
  // KEEP: CI script invoked at repo root — do not change to resolveSdlcRoot()
  const repoRoot = process.cwd();
  const branch = process.env.GITHUB_REF_NAME || 'main';
  // The branch name is interpolated into git push commands in Phases 2–4.
  if (!SAFE_REF.test(branch)) {
    throw new Error(`invalid branch name "${branch}" (allowed: A-Z a-z 0-9 . _ / -)`);
  }

  // =========================================================================
  // PHASE 1: Read-only — config, PR, label, metadata, version resolution
  // =========================================================================

  const config = readVersionConfig(repoRoot);
  if (!config) {
    console.log('No version config found. Skipping release.');
    process.exit(0);
  }

  if (config.releasesOff) {
    console.log('Releases are off in .sdlc-v2/config.toml. Skipping release.');
    process.exit(0);
  }

  const pr = findMergedPR(repoRoot);
  if (!pr) {
    console.log('No merged PR found for HEAD. Skipping release.');
    process.exit(0);
  }

  const releaseLabel = findReleaseLabel(pr.labels);
  if (!releaseLabel) {
    console.log(`PR #${pr.number} has no release:* label. Skipping release.`);
    process.exit(0);
  }

  console.log(`PR #${pr.number} merged with label: ${releaseLabel}`);

  const { level, isRC } = parseReleaseLabel(releaseLabel);
  const isRCRelease = isRC || hasPreReleaseMarker(pr.body);

  // Resolve tag prefix early — needed for version resolution and notes aggregation.
  const tagPrefix = config.tag.prefix;

  // For final releases, collect notes from all PRs since last final tag.
  // For RC releases, use only the triggering PR's notes.
  let notes;
  if (isRCRelease) {
    notes = extractNotesFromBody(pr.body);
  } else {
    const lastFinal = findLastFinalTag(repoRoot, tagPrefix);
    const allNotes = lastFinal
        ? collectNotesSinceTag(repoRoot, `${tagPrefix}${lastFinal}`)
        : [];
    // Always include current PR notes
    const currentNotes = extractNotesFromBody(pr.body);
    if (currentNotes && !allNotes.includes(currentNotes)) {
      allNotes.push(currentNotes);
    }
    notes = aggregateNotesByCategory(allNotes);
  }

  // Resolve current version.
  let currentVersion;
  if (!config.versionFile.enabled) {
    // Tag-only mode: derive version from existing tags.
    currentVersion = highestSemverTag(repoRoot, tagPrefix);
    if (!currentVersion) currentVersion = '0.0.0';
  } else {
    currentVersion = readVersionFromFile(config, repoRoot);
  }

  const bumped = bumpSemver(currentVersion, level);

  // Capture merge SHA before any local commits change HEAD.
  const mergeSha = execOrThrow('git', ['rev-parse', 'HEAD'], { cwd: repoRoot });

  // RC: compute RC-specific version and tag.
  let newVersion, newTag;
  if (isRCRelease) {
    // Re-run for the same merge: reuse its RC tag, so no second rcN is made.
    const existingTag = config.versionFile.releaseCommit
      ? findRcTagForSource(repoRoot, tagPrefix, bumped, mergeSha)
      : null;
    if (existingTag) {
      newTag = existingTag;
      newVersion = existingTag.slice(tagPrefix.length);
      console.log(`RC release: ${newTag} was already made from ${mergeSha.slice(0, 8)}. Reusing it.`);
    } else {
      const rcNum = findNextRCNumber(repoRoot, tagPrefix, bumped);
      newVersion = `${bumped}-rc${rcNum}`;
      newTag = `${tagPrefix}${newVersion}`;
      console.log(`RC release: ${newTag} (base ${currentVersion} -> ${bumped}, RC #${rcNum})`);
    }
  } else {
    newVersion = bumped;
    newTag = `${tagPrefix}${newVersion}`;
    console.log(`Direct release: ${newTag} (base ${currentVersion} -> ${newVersion})`);
  }

  // =========================================================================
  // Phases 2–4: execute release
  // =========================================================================

  const pathStatus = runRelease({
    repoRoot, config, newVersion, newTag, isRCRelease, notes, branch, mergeSha,
  });

  const anyFailed = Object.values(pathStatus).some(s => s === 'failed');
  if (anyFailed) {
    process.stderr.write('One or more release paths failed.\n');
    process.exit(1);
  }
}

// Only run when executed directly (`node release-on-main.cjs`) — requiring
// this file as a module (e.g. from tests) must not trigger a live CI run.
if (require.main === module) {
  try {
    main();
  } catch (err) {
    process.stderr.write(`Unexpected error in release-on-main.cjs: ${err.message}\n${err.stack}\n`);
    process.exit(1);
  }
}

module.exports = {
  RELEASE_ON_MAIN_SCRIPT_VERSION,
  PR_NOTES_LIMIT,
  RELEASE_SOURCE_TRAILER,
  RELEASE_CHAIN_MAX_HOPS,
  SAFE_REF,
  releasesOff,
  readVersionConfig,
  runRelease,
  replaceVersion,
  createReleaseCommit,
  resolveSourceCommit,
  prependChangelog,
  checkTagState,
  pushFilesViaPR,
  changelogHeadingExists,
  findLastFinalTag,
  highestSemverTag,
  collectNotesSinceTag,
  findNextRCNumber,
  findRcTagForSource,
  aggregateNotesByCategory,
  classifyPushError,
  rulesetPushHint,
  RULESET_PUSH_HINT,
};
