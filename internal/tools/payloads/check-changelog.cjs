#!/usr/bin/env node
/**
 * check-changelog.cjs
 * CI script: validates that CHANGELOG.md contains an entry for the current version.
 *
 * Only runs when `changelog.enabled: true` is set in `.sdlc-v2/config.toml`.
 * Designed to be copied into user projects under `.github/scripts/`.
 *
 * Usage (GitHub Actions — runs on push to main or in a PR check):
 *   node .github/scripts/check-changelog.cjs
 *
 * Reads: .sdlc-v2/config.toml  (sdlc versioning config)
 * Version source:
 *   `versionFile.enabled: true`  — version read from the configured version
 *     file (package.json, plugin.json, etc.)
 *   `versionFile.enabled: false` (or unset) — version derived from the
 *     latest git tag (no version file)
 *
 * Exit codes: 0 = pass / skipped, 1 = validation failure, 2 = script error
 *
 * Uses only Node.js built-in modules. No npm install required.
 */

'use strict';

/** @version 10 — check-changelog script version. Bump when behavior changes. */
const CHECK_CHANGELOG_SCRIPT_VERSION = 10;

const fs   = require('node:fs');
const path = require('node:path');
const { execSync } = require('node:child_process');

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function exec(cmd, opts = {}) {
  try {
    return execSync(cmd, { encoding: 'utf8', ...opts }).trim();
  } catch (_) {
    return null;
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

/**
 * Read the version section from .sdlc-v2/config.toml. CI script runs in
 * read-only context — never calls verifyAndMigrate. A repo still on a
 * legacy config layout must run `migrate` first; this script does not
 * fall back to any legacy path.
 */
function readVersionConfig(repoRoot) {
  const currentPath = path.join(repoRoot, '.sdlc-v2', 'config.toml');
  if (!fs.existsSync(currentPath)) return null;
  try {
    const root = parseSimpleToml(fs.readFileSync(currentPath, 'utf8'));
    return root.version || null;
  } catch (_) {
    return null;
  }
}

// ---------------------------------------------------------------------------
// Version resolution
// ---------------------------------------------------------------------------

function resolveVersionFromFile(config, repoRoot) {
  const vf = config.versionFile || {};
  if (!vf.path) {
    process.stderr.write('Warning: config.versionFile.path is not set.\n');
    return null;
  }
  const versionFilePath = path.join(repoRoot, vf.path);
  if (!fs.existsSync(versionFilePath)) {
    process.stderr.write(`Warning: version file not found: ${vf.path}\n`);
    return null;
  }

  const content = fs.readFileSync(versionFilePath, 'utf8');
  const fileType = (vf.fileType || '').toLowerCase();

  if (fileType === 'package.json' || fileType === 'plugin.json') {
    try {
      return JSON.parse(content).version || null;
    } catch (_) {
      process.stderr.write(`Warning: could not parse ${vf.path} as JSON\n`);
      return null;
    }
  } else if (fileType === 'cargo.toml' || fileType === 'pyproject.toml') {
    const match = content.match(/^version\s*=\s*"([^"]+)"/m);
    return match ? match[1] : null;
  } else if (fileType === 'pubspec.yaml') {
    const match = content.match(/^version:\s*(.+)$/m);
    return match ? match[1].trim() : null;
  } else {
    // Plain text files: VERSION, version.txt, etc.
    return content.trim() || null;
  }
}

function resolveVersionFromTags(repoRoot, tagPrefix) {
  const out = exec('git tag --list --sort=-v:refname', { cwd: repoRoot });
  // null is a failed git call (git prints its own cause). It must not read as
  // "no tags": that would skip the check.
  if (out === null) throw new Error('git tag --list failed, so the current version is unknown');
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
// Main
// ---------------------------------------------------------------------------

/**
 * Determine if changelog validation should be enabled based on config.
 * Defaults to disabled if `changelog.enabled` isn't explicitly true.
 */
function isChangelogValidationEnabled(config) {
  return !!(config.changelog && config.changelog.enabled === true);
}

function main() {
  // KEEP: CI script invoked at repo root — do not change to resolveSdlcRoot()
  const repoRoot = process.cwd();

  // Step 0a: Pull-request guard. The changelog-entry check below only makes
  // sense on main (release-on-main.cjs writes the entry at merge time), so
  // pull_request events always skip it. Before skipping, warn (never fail)
  // when this PR itself modifies CHANGELOG.md — the file is auto-generated
  // at merge time, so a manual edit on the feature branch can conflict with
  // the generated entry once it merges.
  if (process.env.GITHUB_EVENT_NAME === 'pull_request') {
    // The release workflow's own release delivery PR (branch
    // `release/<tag>`, opened by pushFilesViaPR in release-on-main.cjs)
    // legitimately modifies CHANGELOG.md on every release — skip the warning
    // for that branch pattern so it doesn't self-flag on every run.
    const headRef = process.env.GITHUB_HEAD_REF || '';
    const isAutomatedChangelogBranch = headRef.startsWith('release/');
    const prConfig = readVersionConfig(repoRoot);
    if (prConfig && isChangelogValidationEnabled(prConfig) && !isAutomatedChangelogBranch) {
      const changelogFile = prConfig.changelog?.file || 'CHANGELOG.md';
      const diff = exec('git diff --name-only origin/main...HEAD', { cwd: repoRoot });
      if (diff && diff.split('\n').some(f => f.trim() === changelogFile)) {
        console.log(`WARNING: ${changelogFile} modified in this pull request.`);
        console.log('This repository uses automated changelog generation (release-on-main workflow).');
        console.log('Manual edits may cause merge conflicts with auto-generated entries.');
        console.log('If this is intentional, you can ignore this warning.');
        console.log(`::warning file=${changelogFile}::Changelog is auto-managed by the release workflow — manual edits may conflict with auto-generated entries.`);
      }
    }
    console.log('pull_request event — changelog-entry check skipped (validated on main only).');
    process.exit(0);
  }

  // Step 0b: Branch gate — only validate on the main branch.
  // On feature branches, the changelog entry doesn't exist yet
  // (release-on-main.cjs creates it at merge time), so validation would
  // always fail. Skip silently.
  const currentBranch = (
    process.env.GITHUB_REF_NAME ||
    exec('git rev-parse --abbrev-ref HEAD', { cwd: repoRoot })
  );
  if (currentBranch && currentBranch !== 'main' && currentBranch !== 'master') {
    console.log(`Branch "${currentBranch}" is not main — skipping changelog check.`);
    process.exit(0);
  }

  // Step 1: Read config — exit 0 silently if not present or unparseable
  const config = readVersionConfig(repoRoot);
  if (!config) {
    process.exit(0);
  }

  // Step 1b: Only validate when changelog validation is explicitly enabled
  if (!isChangelogValidationEnabled(config)) {
    process.exit(0);
  }

  // Step 2: Determine current version
  let version = null;

  if (!config.versionFile?.enabled) {
    const tagPrefix = (config.tag && config.tag.prefix) || '';
    version = resolveVersionFromTags(repoRoot, tagPrefix);
  } else {
    version = resolveVersionFromFile(config, repoRoot);
  }

  if (!version) {
    process.stderr.write(`Warning: could not determine current version. Skipping changelog check.\n`);
    process.exit(0);
  }

  // Step 3: Read changelog file
  const changelogFile = config.changelog?.file || 'CHANGELOG.md';
  const changelogPath = path.join(repoRoot, changelogFile);

  if (!fs.existsSync(changelogPath)) {
    console.log(
      `FAIL: changelog.enabled: true in config but ${changelogFile} does not exist. ` +
      `Run /version --changelog to create it.`
    );
    process.exit(1);
  }

  const changelogContent = fs.readFileSync(changelogPath, 'utf8');

  // Step 4: Check for heading "## [<version>]"
  const escapedVersion = version.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const entryRegex = new RegExp(`^##\\s*\\[${escapedVersion}\\]`, 'm');

  if (entryRegex.test(changelogContent)) {
    console.log(`PASS: changelog entry found for v${version}`);
    process.exit(0);
  } else {
    console.log(`FAIL: no changelog entry for v${version} in ${changelogFile}`);
    console.log(`::error file=${changelogFile}::No changelog entry found for v${version}. Run /version --changelog on the main branch to add the missing entry.`);
    process.exit(1);
  }
}

if (require.main === module) {
  try {
    main();
  } catch (err) {
    process.stderr.write(`Unexpected error in check-changelog.cjs: ${err.message}\n${err.stack}\n`);
    process.exit(2);
  }
}

module.exports = { CHECK_CHANGELOG_SCRIPT_VERSION, resolveVersionFromTags };
