'use strict';

/**
 * Tests for release-tags.cjs: parseReleaseTag(), compareReleaseVersions(),
 * the exported surface, and its require.main import guard.
 */

const { test, describe } = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const SCRIPT_PATH = path.join(__dirname, '..', 'release-tags.cjs');
const mod = require(SCRIPT_PATH);
const { RELEASE_TAG_RE, parseReleaseTag, compareReleaseVersions } = mod;

describe('parseReleaseTag', () => {
  test('parses a stable tag', () => {
    assert.deepEqual(parseReleaseTag('v1.2.3'), { base: '1.2.3', rc: null });
  });

  test('parses an RC tag', () => {
    assert.deepEqual(parseReleaseTag('v1.2.3-rc4'), { base: '1.2.3', rc: 4 });
  });

  test('accepts a tag without the leading v', () => {
    assert.deepEqual(parseReleaseTag('1.2.3-rc10'), { base: '1.2.3', rc: 10 });
  });

  test('returns null for invalid input', () => {
    for (const bad of ['v1.2.3-rc4-test', '1.2.3x', '', 'v1.2', 'v1.2.3-rc', 'v1.2.3-beta1', undefined, null, 5]) {
      assert.equal(parseReleaseTag(bad), null, `expected null for ${String(bad)}`);
    }
  });
});

describe('compareReleaseVersions', () => {
  test('orders rc1 < rc2 < final < next rc1', () => {
    const ordered = ['1.2.3-rc1', '1.2.3-rc2', '1.2.3', '1.2.4-rc1'];
    for (let i = 0; i < ordered.length; i++) {
      for (let j = 0; j < ordered.length; j++) {
        const want = i === j ? 0 : i < j ? -1 : 1;
        assert.equal(compareReleaseVersions(ordered[i], ordered[j]), want, `${ordered[i]} vs ${ordered[j]}`);
      }
    }
  });

  test('compares numerically, not lexically', () => {
    assert.equal(compareReleaseVersions('1.10.0', '1.9.0'), 1);
    assert.equal(compareReleaseVersions('1.2.3-rc10', '1.2.3-rc9'), 1);
  });

  test('sorts a shuffled list', () => {
    const sorted = ['1.2.4-rc1', '1.2.3', '1.2.3-rc2', '1.2.3-rc1'].sort(compareReleaseVersions);
    assert.deepEqual(sorted, ['1.2.3-rc1', '1.2.3-rc2', '1.2.3', '1.2.4-rc1']);
  });

  test('throws on an invalid version', () => {
    assert.throws(() => compareReleaseVersions('1.2.3x', '1.2.3'), TypeError);
    assert.throws(() => compareReleaseVersions('1.2.3', ''), TypeError);
  });
});

describe('module surface', () => {
  test('exports exactly RELEASE_TAG_RE, parseReleaseTag, compareReleaseVersions', () => {
    assert.deepEqual(Object.keys(mod).sort(), ['RELEASE_TAG_RE', 'compareReleaseVersions', 'parseReleaseTag']);
    assert.ok(RELEASE_TAG_RE instanceof RegExp);
  });

  test('requiring the module prints nothing (main guarded by require.main)', () => {
    const res = spawnSync(process.execPath, ['-e', `require(${JSON.stringify(SCRIPT_PATH)})`], { encoding: 'utf8' });
    assert.equal(res.status, 0);
    assert.equal(res.stdout, '');
  });

  test('running directly prints the parsed tag as JSON', () => {
    const res = spawnSync(process.execPath, [SCRIPT_PATH, 'v1.2.3-rc4'], { encoding: 'utf8' });
    assert.equal(res.status, 0);
    assert.deepEqual(JSON.parse(res.stdout), { base: '1.2.3', rc: 4 });
  });
});
