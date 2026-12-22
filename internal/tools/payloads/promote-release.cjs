#!/usr/bin/env node
/**
 * promote-release.cjs
 * CI script: promotes the latest release-candidate (RC) tag for a target
 * version to a final release — no rebuild. With versionFile.releaseCommit, the
 * final tag goes on a release commit on top of the RC commit that sets the
 * version file to the final version.
 *
 * Designed to be copied into user projects under `.github/scripts/`.
 *
 * Usage (GitHub Actions — workflow_dispatch):
 *   node .github/scripts/promote-release.cjs patch
 *   (level: major | minor | patch; env LEVEL, when set, wins over the arg)
 *   env RELEASE_BRANCH: branch the bump lands on (default "main"); the run
 *   fails when GITHUB_REF_NAME is set and differs from it.
 *
 * Reads: .sdlc-v2/config.toml  (sdlc versioning config)
 *
 * Flow:
 *   1. Resolve the target version by discovering the active RC series
 *      (highest base version with "-rcN" tags) and bumping the latest
 *      stable tag by the requested level (major | minor | patch). The series
 *      must be above the latest stable tag, and the target must not be below
 *      the series. A target above the series prints a NOTICE line.
 *   2. git fetch --tags --force.
 *   3. Take the latest RC tag of the series: the highest number among tags of
 *      the exact form <prefix><series>-rc<digits>. Any other tag is ignored.
 *   4. Error if no RC exists, or if the final tag already exists.
 *   5. Resolve the RC tag's commit SHA — this exact commit becomes the
 *      final release. The final tag is created AT THE RC's SHA, not at
 *      HEAD: "promote", don't rebuild. What was tested as the RC is what
 *      ships. See DECISIONS below for why this departs from a literal
 *      reading of the step list.
 *   6. Bump the version file to the target version (format-preserving) and
 *      prepend CHANGELOG.md with notes aggregated from ALL RC GitHub Releases
 *      for the active RC series (deduplicated, labeled per-RC).
 *      This bump is committed to the CURRENT branch HEAD (which may have
 *      advanced past the RC) — it is bookkeeping, not part of the tagged
 *      release commit. Without versionFile.releaseCommit, the tagged commit's
 *      version file still reads the pre-promotion version.
 *   7. Commit + push the bump BEFORE creating the tag/release, so a push
 *      failure (branch protection, non-fast-forward) aborts before the
 *      irreversible tag + GitHub Release are created. With version.method
 *      = "pr" the bump goes to release/<tag> and a no-release PR is opened
 *      (auto-merge requested, best-effort) instead of pushing the branch.
 *      A ruleset (GH013) rejection fails with RULESET_PUSH_HINT.
 *   8. Create the final annotated tag at the RC's SHA, push it, and create
 *      a non-pre-release GitHub Release.
 *
 * DECISIONS (flagged for review):
 *   - Tag target: the fact sheet's step 11 reads "git tag -a v1.3.0 -m
 *     <notes> HEAD", but the Acceptance Criteria explicitly requires
 *     "Creates final tag v1.3.0 at same commit as latest RC". Those two
 *     are only consistent if "HEAD" is read as pseudocode shorthand for
 *     "the commit being released", not literal `git rev-parse HEAD`. This
 *     script follows the Acceptance Criteria and tags the RC's SHA, or the
 *     release commit on top of it when versionFile.releaseCommit is true.
 *   - Missing version config is treated as a hard error (exit 1), unlike
 *     sibling push-triggered scripts (release-on-main.cjs,
 *     check-changelog.cjs) which no-op with exit 0
 *     when unconfigured. Those scripts run as passive gates on every push;
 *     this one is a human-dispatched action that cannot do its job
 *     (version bump, changelog) without versionFile/tagPrefix — silently
 *     "succeeding" with nothing done would be a false positive.
 *   - GoReleaser attaching binaries on the pushed final tag was addressed by
 *     adding a dispatch bridge (Step 13) that explicitly runs release.yml at
 *     the final tag. GitHub Actions does not cascade-trigger workflows from
 *     GITHUB_TOKEN-authenticated pushes, so this explicit dispatch via `gh
 *     workflow run` is the solution. The dispatch trigger is allowed even
 *     with GITHUB_TOKEN (proven by release-dispatch.yml:57).
 *
 * Exit codes: 0 = success, 1 = error
 *
 * Uses only Node.js built-in modules + gh CLI. No npm install required.
 */

'use strict';

/** @version 13 — promote-release script version. Bump when behavior changes. */
const PROMOTE_RELEASE_SCRIPT_VERSION = 13;

/** Trailer of a release commit. It names the commit that the release commit was made from. */
const RELEASE_SOURCE_TRAILER = 'Sdlc-Release-Source';

/** Max release commits between a tag and its source commit. */
const RELEASE_CHAIN_MAX_HOPS = 5;

/** Valid values of version.versionFile.fileType. */
const VERSION_FILE_TYPES = ['package.json', 'cargo.toml', 'pyproject.toml', 'pubspec.yaml', 'plugin.json', 'version-file'];

/**
 * Allowlist for a branch name taken from the environment (RELEASE_BRANCH).
 * Every command runs as a program with an argument list and no shell, so the
 * name is never read as command text. The allowlist still rejects anything
 * outside this set (spaces, quotes, $, `, ;, ...) before the name reaches a
 * push target.
 */
const SAFE_REF = /^[A-Za-z0-9._\/-]+$/;

const fs   = require('node:fs');
const path = require('node:path');
const os   = require('node:os');
const { execFileSync } = require('node:child_process');

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

/**
 * Run `file` with an argument list. No shell starts, so no argument has a
 * special meaning. Returns trimmed stdout. On failure prints the error (with
 * the program's stderr) and returns null.
 */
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
 * standalone scripts) in release-on-main.cjs.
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
 * Run `git push <pushArgs>` in repoRoot. On a ruleset rejection, rethrow
 * with the ruleset hint leading the message; otherwise rethrow as-is.
 * hintOpts is passed on to rulesetPushHint.
 */
function pushOrExplain(pushArgs, repoRoot, hintOpts = {}) {
  try {
    return execOrThrow('git', ['push', ...pushArgs], { cwd: repoRoot });
  } catch (err) {
    const hint = classifyPushError(err.stderr, {
      secretName: readPushAuthSecretName(repoRoot),
      tagPush: pushArgs.some((a) => /refs\/tags\//.test(a)),
      ...hintOpts,
    });
    if (hint) throw new Error(`${hint}\n\n${String(err.stderr).trim()}`);
    throw err;
  }
}

/**
 * Deliver the promote bump commit (already committed on HEAD).
 * method 'pr': push to release/<targetTag>, open a PR into `branch` labeled
 * no-release, and request auto-merge (non-fatal when unavailable).
 * Any other method: push HEAD straight to `branch`.
 * @param {{repoRoot:string, method:string, branch:string, targetTag:string}} opts
 * @returns {{delivered:'push'|'pr', prUrl?:string}}
 */
function deliverBump({ repoRoot, method, branch, targetTag }) {
  if (method === 'pr') {
    const prBranch = `release/${targetTag}`;
    pushOrExplain(['origin', `HEAD:refs/heads/${prBranch}`], repoRoot, { prBranchPush: true });
    const prUrl = execOrThrow('gh', [
      'pr', 'create', '--base', branch, '--head', prBranch,
      '--title', `chore(release): promote ${targetTag}`,
      '--body', `Automated version bump for ${targetTag}.`,
      '--label', 'no-release',
    ], { cwd: repoRoot });
    const prRef = prUrl || prBranch;
    console.log(`Release PR opened: ${prRef} (${prBranch} -> ${branch})`);
    try {
      execOrThrow('gh', ['pr', 'merge', prRef, '--auto', '--squash', '--delete-branch'], { cwd: repoRoot });
      console.log(`Auto-merge enabled for ${prRef}.`);
    } catch (err) {
      console.log(`WARNING: auto-merge not enabled for ${prRef}: ${err.message}. Merge it manually.`);
    }
    return { delivered: 'pr', prUrl };
  }
  pushOrExplain(['origin', `HEAD:${branch}`], repoRoot);
  return { delivered: 'push' };
}

/**
 * Write content to a temp file, execute fn(tmpPath), then clean up.
 * Keeps free text (notes, commit message) out of the argument lists.
 */
function withTmpFile(content, fn) {
  const tmp = path.join(os.tmpdir(), `promote-release-${Date.now()}-${Math.random().toString(36).slice(2)}.txt`);
  try {
    fs.writeFileSync(tmp, content, 'utf8');
    return fn(tmp);
  } finally {
    try { fs.unlinkSync(tmp); } catch (_) {}
  }
}

function fail(msg) {
  process.stderr.write(`${msg}\n`);
  process.exit(1);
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
function releasesOff(version) {
  return version?.tag?.enabled === false &&
    version?.versionFile?.enabled === false &&
    version?.changelog?.enabled !== true;
}

/** Only the boolean true turns the switch on, as in the Go config check. */
function usesReleaseCommit(version) {
  return version?.versionFile?.releaseCommit === true;
}

/**
 * Read the version section from .sdlc-v2/config.toml. CI script runs in
 * read-only context — never calls verifyAndMigrate. A repo still on a
 * legacy config layout must run `migrate` first; this script does not
 * fall back to any legacy path.
 * versionFile.releaseCommit = true needs both switches on and a known fileType
 * (or none), or the script exits 1.
 */
function readVersionConfig(repoRoot) {
  const currentPath = path.join(repoRoot, '.sdlc-v2', 'config.toml');
  if (!fs.existsSync(currentPath)) return null;
  let version;
  try {
    version = parseSimpleToml(fs.readFileSync(currentPath, 'utf8')).version;
  } catch (err) {
    fail(`Error parsing .sdlc-v2/config.toml: ${err.message}`);
  }
  if (!version) return null;

  // Same rule and text as the Go config check (internal/config/config.go).
  // Runs before the releases-off check, so both switches false is refused too.
  if (usesReleaseCommit(version) &&
      (version.versionFile.enabled !== true || version.tag?.enabled !== true)) {
    fail(
      'config: version.versionFile.releaseCommit = true needs version.versionFile.enabled = true ' +
      'and version.tag.enabled = true. Set both to true, or set releaseCommit to false'
    );
  }

  // An unknown fileType reads as plain text everywhere else, so without this
  // check a typo fails only when the release commit is made.
  const fileType = version.versionFile?.fileType;
  if (usesReleaseCommit(version) && fileType &&
      !VERSION_FILE_TYPES.includes(String(fileType).toLowerCase())) {
    fail(
      `config: unknown version file type "${fileType}". ` +
      `Set version.versionFile.fileType to one of: ${VERSION_FILE_TYPES.join(', ')}`
    );
  }
  return version;
}

// ---------------------------------------------------------------------------
// Semver helpers
// ---------------------------------------------------------------------------

/**
 * Strict semver parse for a promotion target: exactly X.Y.Z, no pre-release
 * or build metadata suffix. A target with a "-rc"/"-anything" suffix is not
 * a valid promotion target — RCs are the source, not the destination.
 */
function parseStrictSemver(s) {
  const m = /^(\d+)\.(\d+)\.(\d+)$/.exec(s);
  if (!m) return null;
  return { major: Number(m[1]), minor: Number(m[2]), patch: Number(m[3]) };
}

/**
 * Lenient semver parse: strips a leading "v" and any pre-release/build
 * metadata suffix, returning just the numeric core. Used for bump
 * arithmetic and comparisons, where the input may be a stable version or
 * an RC series base version (never a "-rcN" string itself).
 */
function parseSemver(s) {
  s = s.replace(/^v/, '');
  const core = s.split('-')[0];
  const parts = core.split('.');
  if (parts.length !== 3) return null;
  const nums = parts.map(Number);
  if (nums.some(isNaN)) return null;
  return { major: nums[0], minor: nums[1], patch: nums[2] };
}

/**
 * Bump a X.Y.Z version string by the given level, returning the new
 * version string (no prefix). Exits via fail() on an invalid version or
 * an unrecognized level.
 */
function bumpSemver(version, level) {
  const sv = parseSemver(version);
  if (!sv) fail(`Invalid semver: ${version}`);
  switch (level) {
    case 'major': return `${sv.major + 1}.0.0`;
    case 'minor': return `${sv.major}.${sv.minor + 1}.0`;
    case 'patch': return `${sv.major}.${sv.minor}.${sv.patch + 1}`;
    default: fail(`Unknown bump level: ${level}`);
  }
}

/**
 * Find the most recent non-RC (final) semver tag by scanning git tags
 * newest-first and returning the first one matching <prefix>X.Y.Z.
 * Returns the full tag string (with prefix), or null if none exists.
 */
function findLatestStableTag(repoRoot, tagPrefix) {
  const out = execOrThrow('git', ['tag', '--list', '--sort=-v:refname'], { cwd: repoRoot });
  if (!out) return null;
  for (const t of out.split('\n')) {
    if (!t.trim() || t.includes('-rc')) continue;
    let v = t;
    if (tagPrefix && v.startsWith(tagPrefix)) {
      v = v.slice(tagPrefix.length);
    } else if (tagPrefix) {
      continue;
    }
    if (/^\d+\.\d+\.\d+$/.test(v)) return t; // return full tag string
  }
  return null;
}

/**
 * Find the active RC series: groups all "<prefix>X.Y.Z-rc<digits>" tags by
 * their base version and returns the tags for the highest base version. A tag
 * with any other form (text after the number, no number) is not an RC: it is
 * ignored and named in the log. This is the only RC list of the script.
 * Returns { baseVersion, tags } (tags sorted ascending by RC number; two tags
 * with one number, such as rc1 and rc01, keep git name order, so the last one
 * is the latest), or null if no RC tags exist at all.
 */
function findActiveRCSeries(repoRoot, tagPrefix) {
  const out = execOrThrow('git', ['tag', '--list'], { cwd: repoRoot });
  if (!out) return null;
  const rcPattern = /^(\d+\.\d+\.\d+)-rc(.*)$/;
  const ignored = [];
  const series = {};  // baseVersion -> [{tag, num}]
  for (const t of out.split('\n')) {
    if (!t.trim()) continue;
    let v = t;
    if (tagPrefix && v.startsWith(tagPrefix)) {
      v = v.slice(tagPrefix.length);
    } else if (tagPrefix) {
      continue;
    }
    const m = rcPattern.exec(v);
    if (!m) continue;
    const [, base, suffix] = m;
    if (!/^\d+$/.test(suffix)) {
      ignored.push(t);
      continue;
    }
    if (!series[base]) series[base] = [];
    series[base].push({ tag: t, num: parseInt(suffix, 10) });
  }
  if (ignored.length > 0) console.log(`Ignored tags (not an exact RC tag): ${ignored.join(', ')}`);
  let best = null;
  for (const [base, tags] of Object.entries(series)) {
    if (!best || semverGreater(base, best.baseVersion)) {
      tags.sort((a, b) => a.num - b.num);
      best = { baseVersion: base, tags: tags.map(t => t.tag) };
    }
  }
  return best;
}

/**
 * True when semver `a` is strictly greater than semver `b`. Either input
 * failing to parse is treated as "not greater" (false), never throws.
 */
function semverGreater(a, b) {
  const sa = parseSemver(a);
  const sb = parseSemver(b);
  if (!sa || !sb) return false;
  if (sa.major !== sb.major) return sa.major > sb.major;
  if (sa.minor !== sb.minor) return sa.minor > sb.minor;
  return sa.patch > sb.patch;
}

/**
 * Resolve the promotion target: bump stableVersion by level and compare the
 * result to the active RC series version. The series must be above the latest
 * stable version, otherwise there is nothing to promote. A target equal to the
 * series is returned as is. A target above the series is also returned, with a
 * notice: the tested RC commit ships under the higher version. A target below
 * the series is an error that names the first level that reaches the series.
 * Pure — no side effects, never exits.
 * @returns {{targetBase:string, notice?:string}|{error:string}}
 */
function resolvePromotionTarget(stableVersion, seriesVersion, level, tagPrefix) {
  const levels = ['major', 'minor', 'patch'];
  const sv = parseSemver(String(stableVersion || ''));
  if (!sv) return { error: `Invalid semver: ${stableVersion}` };
  const rc = parseSemver(String(seriesVersion || ''));
  if (!rc) return { error: `Invalid RC series version: ${seriesVersion}` };
  if (!levels.includes(level)) return { error: `Unknown bump level: ${level}` };

  const bump = (lvl) => {
    switch (lvl) {
      case 'major': return `${sv.major + 1}.0.0`;
      case 'minor': return `${sv.major}.${sv.minor + 1}.0`;
      default:      return `${sv.major}.${sv.minor}.${sv.patch + 1}`;
    }
  };
  const series = `${rc.major}.${rc.minor}.${rc.patch}`;
  const targetBase = bump(level);
  const p = tagPrefix || '';
  if (!semverGreater(series, `${sv.major}.${sv.minor}.${sv.patch}`)) {
    return { error: `Nothing to promote: the highest RC series is ${p}${seriesVersion}, which is not above the latest stable ${p}${stableVersion}. Merge a PR with a release:<level>-rc label to cut a new RC series, then promote it.` };
  }
  if (targetBase === series) return { targetBase };
  if (semverGreater(targetBase, series)) {
    return { targetBase, notice: `Level "${level}" produces ${p}${targetBase}, above the active RC series ${seriesVersion}. The latest ${p}${seriesVersion}-rcN commit ships as ${p}${targetBase}.` };
  }

  const reaching = ['patch', 'minor', 'major'].find((l) => !semverGreater(series, bump(l)));
  return {
    error:
      `Chosen level "${level}" produces ${p}${targetBase}, but the active RC series is ${seriesVersion}. ` +
      (reaching ? `use level "${reaching}"` : `no level reaches ${seriesVersion} from ${stableVersion}`),
  };
}

// ---------------------------------------------------------------------------
// Version file read/write (same pattern as sibling scripts)
// ---------------------------------------------------------------------------

function writeVersionToFile(config, repoRoot, newVer) {
  const vf = config.versionFile || {};
  const versionFilePath = path.join(repoRoot, vf.path);
  const content = fs.readFileSync(versionFilePath, 'utf8');
  const fileType = (vf.fileType || '').toLowerCase();
  let updated;

  if (fileType === 'package.json' || fileType === 'plugin.json') {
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

// ---------------------------------------------------------------------------
// Changelog
// ---------------------------------------------------------------------------

/**
 * Prepend a changelog entry, unless an entry for this version already
 * exists (idempotency guard — a re-run after a partial failure must not
 * duplicate the heading).
 */
function prependChangelogIfMissing(repoRoot, changelogFile, version, notes) {
  const clPath = path.join(repoRoot, changelogFile);
  const escaped = version.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const headingRe = new RegExp(`^##\\s+\\[${escaped}\\]`, 'm');

  if (fs.existsSync(clPath)) {
    const existing = fs.readFileSync(clPath, 'utf8');
    if (headingRe.test(existing)) {
      console.log(`Changelog already has an entry for ${version}; skipping prepend.`);
      return false;
    }
  }

  const date = new Date().toISOString().slice(0, 10);
  const header = `## [${version}] - ${date}`;
  const section = header + '\n\n' + (notes || '').replace(/\n+$/, '') + '\n';

  if (!fs.existsSync(clPath)) {
    fs.writeFileSync(clPath, '# Changelog\n\n' + section, 'utf8');
    return true;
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
  return true;
}

/**
 * Remove all "## [<targetBase>-rcN] ..." sections (heading through to the
 * next "## " heading or EOF) from the CHANGELOG, so the collapsed final
 * entry doesn't duplicate content already recorded per-RC. No-op if the
 * file doesn't exist or no matching RC entries are found.
 */
function stripRCEntries(repoRoot, changelogFile, tagPrefix, targetBase) {
  const clPath = path.join(repoRoot, changelogFile);
  if (!fs.existsSync(clPath)) return;

  const content = fs.readFileSync(clPath, 'utf8');
  const escapedBase = targetBase.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const rcSectionRe = new RegExp(
    `^##\\s+\\[${escapedBase}-rc\\d+\\][^\\n]*\\n(?:(?!^##\\s+\\[)[\\s\\S])*`,
    'gm'
  );

  const stripped = content.replace(rcSectionRe, '');
  if (stripped === content) return;

  // Collapse any blank-line runs left behind by the removed sections.
  const cleaned = stripped.replace(/\n{3,}/g, '\n\n');
  fs.writeFileSync(clPath, cleaned, 'utf8');
}

// ---------------------------------------------------------------------------
// RC lookup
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
 * Read the message body of an existing annotated tag.
 * Returns null if the tag doesn't exist or has no message.
 */
function getTagMessage(tag, repoRoot) {
  const msg = exec('git', ['tag', '-l', '--format=%(contents)', tag], { cwd: repoRoot });
  return msg ? msg.trim() : null;
}

/**
 * Read release notes for the RC tag: prefer the RC's GitHub Release body,
 * fall back to the annotated tag's message, fall back to a generic note.
 * Strips a stale "## [version]" heading if present (we recompute it).
 * The Release workflow creates a GitHub Release with an empty body for an RC
 * tag, so the tag message is the normal source. An RC tag can also have no
 * release (no release.yml, or its build did not finish), so "release not found"
 * prints nothing. Any other gh error is printed.
 */
function readRCNotes(rcTag, repoRoot) {
  let notes = null;
  try {
    notes = execOrThrow('gh', ['release', 'view', rcTag, '--json', 'body', '--jq', '.body'], { cwd: repoRoot });
  } catch (err) {
    if (!/release not found/i.test(err.message)) process.stderr.write(`${err.message.trim()}\n`);
  }
  if (!notes) {
    notes = getTagMessage(rcTag, repoRoot);
  }
  if (!notes) {
    console.log(`Warning: could not read release notes for ${rcTag} (gh release view and tag message both failed); using placeholder.`);
    return `Release ${rcTag}`;
  }
  return notes.replace(/^##\s*\[[^\]]+\]\s*\n*/, '').trim() || `Release ${rcTag}`;
}

/**
 * Aggregate release notes from every RC tag for a target version.
 * Deduplicates identical note blocks (exact string match after trim) so a
 * re-merged PR (e.g. after revert+re-land) doesn't duplicate its notes
 * across RCs. Each surviving block is labeled with its RC number.
 * Returns '' when rcTags is empty.
 */
function readAllRCNotes(rcTags, repoRoot) {
  const seen = new Set();
  const blocks = [];
  for (const tag of rcTags) {
    const trimmed = (readRCNotes(tag, repoRoot) || '').trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    const rcNumMatch = tag.match(/-rc(\d+)$/);
    const rcLabel = rcNumMatch ? `RC ${rcNumMatch[1]}` : tag;
    blocks.push(`### ${rcLabel}\n\n${trimmed}`);
  }
  return blocks.join('\n\n');
}

// ---------------------------------------------------------------------------
// Main
// ---------------------------------------------------------------------------

function main() {
  // KEEP: CI script invoked at repo root — do not change to resolveSdlcRoot()
  const repoRoot = process.cwd();

  // Step 1: Read the bump level from the workflow input (env LEVEL, set by
  // the workflow, wins over the positional argument).
  const level = (process.env.LEVEL || process.argv[2] || '').trim();
  if (!['major', 'minor', 'patch'].includes(level)) {
    fail('Usage: node promote-release.cjs <level>  (level: major | minor | patch)');
  }

  // The bump commit lands on the release branch (the repo default branch,
  // passed in by the workflow). Refuse a run dispatched from any other
  // branch, and refuse a branch name that is unsafe to put in a command.
  const releaseBranch = process.env.RELEASE_BRANCH || 'main';
  if (!SAFE_REF.test(releaseBranch)) fail(`invalid branch name "${releaseBranch}" (allowed: A-Z a-z 0-9 . _ / -)`);
  if (process.env.GITHUB_REF_NAME && process.env.GITHUB_REF_NAME !== releaseBranch) {
    fail(`promote-release must run from "${releaseBranch}" (dispatched from "${process.env.GITHUB_REF_NAME}")`);
  }

  const config = readVersionConfig(repoRoot);
  if (!config) {
    fail('No version config found (.sdlc-v2/config.toml). Cannot promote release without versionFile/tagPrefix.');
  }
  if (releasesOff(config)) {
    fail('Releases are off in .sdlc-v2/config.toml. Set version.tag.enabled to true to promote a release: a promotion needs the RC tags that release-on-main.cjs creates.');
  }

  const tagPrefix = config.tag?.prefix || '';

  // Step 2: Fetch tags.
  execOrThrow('git', ['fetch', '--tags', '--force'], { cwd: repoRoot });

  // Step 3/4: Discover the active RC series, then auto-resolve the target
  // version by bumping the latest stable tag by the requested level.
  const series = findActiveRCSeries(repoRoot, tagPrefix);
  if (!series) {
    fail('No RC tags found');
  }
  const stableTag = findLatestStableTag(repoRoot, tagPrefix);
  const stableVersion = stableTag
    ? (tagPrefix ? stableTag.slice(tagPrefix.length) : stableTag)
    : '0.0.0';

  // The target must not be below the active RC series: promotion ships the
  // tested RC commit, so a level that yields a lower version would tag the
  // RC's SHA with a version that is already behind the series. A higher
  // target is allowed and reported with a NOTICE line.
  const resolved = resolvePromotionTarget(stableVersion, series.baseVersion, level, tagPrefix);
  if (resolved.error) fail(resolved.error);
  if (resolved.notice) console.log(`NOTICE: ${resolved.notice}`);
  const targetBase = resolved.targetBase;
  const targetTag = `${tagPrefix}${targetBase}`;

  console.log(`Active RC series: ${series.baseVersion} (${series.tags.length} RC(s))`);
  console.log(`Latest stable: ${stableTag || '(none)'}`);
  console.log(`Target version: ${targetTag}`);

  // series.tags is sorted ascending by RC number: the last tag is the latest.
  const rcTag = series.tags[series.tags.length - 1];
  console.log(`Latest RC for ${tagPrefix}${series.baseVersion}: ${rcTag}`);

  // Step 5: Error if the final tag already exists.
  if (tagCommit(targetTag, repoRoot)) {
    fail('Final tag already exists');
  }

  // Step 6: Resolve the RC tag's commit SHA — the final tag points here, or at
  // a release commit on top of it (Step 11).
  const rcSha = tagCommit(rcTag, repoRoot);
  if (!rcSha) {
    fail(`Could not resolve commit for RC tag ${rcTag}`);
  }
  console.log(`RC ${rcTag} -> ${rcSha}`);

  // Step 7/8: Aggregate release notes from ALL RC GitHub Releases in the
  // active RC series — not just the latest RC — so multi-RC cycles don't
  // lose notes. Uses series.baseVersion (the RC series' own version), not
  // targetBase, since RC tags/notes/changelog entries are keyed to the RC
  // series, which may differ from the auto-resolved target version.
  const notes = readAllRCNotes(series.tags, repoRoot);
  console.log(`Aggregated notes from ${series.tags.length} RC tag(s).`);

  // Step 7: Bump version file (format-preserving), on current branch HEAD.
  // Gate matches release-on-main.cjs: skip in tag-only mode (no version file
  // to bump).
  const filesToAdd = [];
  if (config.versionFile?.enabled === true) {
    writeVersionToFile(config, repoRoot, targetBase);
    filesToAdd.push(config.versionFile.path);
    console.log(`Version file updated: ${config.versionFile.path} -> ${targetBase}`);
  }

  // Step 9: Strip per-RC CHANGELOG entries for this target, then prepend the
  // single collapsed final entry with the aggregated notes.
  // Gate matches release-on-main.cjs: only when config.changelog.enabled is true.
  if (config.changelog?.enabled === true) {
    const changelogFile = config.changelog.file || 'CHANGELOG.md';
    stripRCEntries(repoRoot, changelogFile, tagPrefix, series.baseVersion);
    if (prependChangelogIfMissing(repoRoot, changelogFile, targetBase, notes)) {
      console.log(`Changelog updated: ${changelogFile} (RC entries collapsed)`);
    }
    // Stage the changelog on every promotion, not only when the final entry
    // was prepended: stripRCEntries may have removed RC sections from a
    // changelog that already has the final entry, and that edit must land in
    // the promotion commit. The staged-changes check below skips the commit
    // when nothing changed.
    if (fs.existsSync(path.join(repoRoot, changelogFile))) {
      filesToAdd.push(changelogFile);
    }
  }

  // Step 10: git add + commit + push (bump lands on the branch, BEFORE the
  // tag/release are created, so a rejected push aborts before anything
  // irreversible happens).
  if (filesToAdd.length > 0) {
    for (const f of filesToAdd) {
      execOrThrow('git', ['add', '--', f], { cwd: repoRoot });
    }

    let hasStagedChanges;
    try {
      execFileSync('git', ['diff', '--cached', '--quiet'], { cwd: repoRoot, stdio: 'pipe' });
      hasStagedChanges = false;
    } catch (err) {
      if (err.status === 1) {
        hasStagedChanges = true;
      } else {
        fail(`git diff --cached --quiet failed (exit ${err.status}): ${err.message}`);
      }
    }
    if (hasStagedChanges) {
      const commitMsg = `chore(release): promote ${targetTag}`;
      withTmpFile(commitMsg, (tmpPath) => {
        execOrThrow('git', ['commit', '-F', tmpPath], { cwd: repoRoot });
      });

      const method = config.method === 'push-with-secret' ? 'push' : (config.method || 'push');
      const result = deliverBump({ repoRoot, method, branch: releaseBranch, targetTag });
      if (result.delivered === 'push') {
        console.log(`Committed and pushed version bump to ${releaseBranch}.`);
      }
    } else {
      console.log('No staged changes after version write — files already at target.');
    }
  }

  // Step 11: Create the final annotated tag at the RC's sha, or at a release
  // commit on top of it when versionFile.releaseCommit is true (not HEAD — see
  // DECISIONS in the file header), and push it.
  const tagTarget = usesReleaseCommit(config)
    ? createReleaseCommit({
      repoRoot,
      parentSha: rcSha,
      filePath: config.versionFile.path,
      // No fileType means plain text, as in writeVersionToFile.
      fileType: config.versionFile.fileType || 'version-file',
      version: targetBase,
      tag: targetTag,
    })
    : rcSha;
  withTmpFile(notes, (tmpPath) => {
    execOrThrow('git', ['tag', '-a', targetTag, '-F', tmpPath, tagTarget], { cwd: repoRoot });
  });
  try {
    pushOrExplain(['origin', `refs/tags/${targetTag}`], repoRoot);
  } catch (err) {
    // Drop the local tag so a re-run does not trip on a tag that never
    // reached the remote.
    if (exec('git', ['tag', '-d', targetTag], { cwd: repoRoot }) === null) {
      console.log(`WARNING: could not delete local tag ${targetTag} after the failed push. Delete it by hand before a re-run.`);
    }
    throw err;
  }
  console.log(`Tag ${targetTag} created at ${tagTarget} and pushed.`);

  // Step 12: Create the final (non-pre-release) GitHub Release.
  withTmpFile(notes, (tmpPath) => {
    execOrThrow('gh', ['release', 'create', targetTag, '--title', targetTag, '--notes-file', tmpPath], { cwd: repoRoot });
  });
  console.log(`GitHub release created for ${targetTag}.`);

  // Step 13: Dispatch the Release workflow to build and attach binaries to
  // the final tag. workflow_dispatch triggers are allowed even with
  // GITHUB_TOKEN-authenticated calls (unlike push-triggered cascades).
  // Best-effort: the tag and GitHub Release already exist at this point, so
  // a dispatch failure is not fatal — binaries can be built manually by
  // re-running the Release workflow from the Actions tab.
  // Skipped when the repo has no release.yml (no binaries to build), so a
  // project without one does not log a failed dispatch on every promotion.
  if (!fs.existsSync(path.join(repoRoot, '.github', 'workflows', 'release.yml'))) {
    console.log('release.yml not found — skipping binary build dispatch');
  } else {
    let dispatchOk = false;
    for (let attempt = 1; attempt <= 2; attempt++) {
      try {
        execOrThrow('gh', ['workflow', 'run', 'release.yml', '--ref', targetTag], { cwd: repoRoot });
        dispatchOk = true;
        break;
      } catch (err) {
        if (attempt < 2) {
          console.log(`Release workflow dispatch attempt ${attempt} failed (${err.message}), retrying...`);
        } else {
          console.log(
            `WARNING: Release workflow dispatch failed after ${attempt} attempts: ${err.message}\n` +
            `The tag ${targetTag} and GitHub Release were created successfully.\n` +
            `To build binaries, run: gh workflow run release.yml --ref ${targetTag}`
          );
        }
      }
    }
    if (dispatchOk) {
      console.log(`Dispatched Release workflow at ${targetTag}.`);
    }
  }
}

// Only run when executed directly (`node promote-release.cjs <level>`) —
// requiring this file as a module (e.g. from tests) must not trigger a live
// CI run (it would otherwise exit the process immediately on a missing arg).
if (require.main === module) {
  try {
    main();
  } catch (err) {
    process.stderr.write(`Unexpected error in promote-release.cjs: ${err.message}\n${err.stack}\n`);
    process.exit(1);
  }
}

module.exports = {
  PROMOTE_RELEASE_SCRIPT_VERSION,
  RELEASE_SOURCE_TRAILER,
  RELEASE_CHAIN_MAX_HOPS,
  releasesOff,
  replaceVersion,
  createReleaseCommit,
  resolveSourceCommit,
  readAllRCNotes,
  stripRCEntries,
  prependChangelogIfMissing,
  findActiveRCSeries,
  findLatestStableTag,
  tagCommit,
  bumpSemver,
  parseSemver,
  resolvePromotionTarget,
  SAFE_REF,
  deliverBump,
  classifyPushError,
  rulesetPushHint,
  RULESET_PUSH_HINT,
};
