'use strict';

/**
 * Tests for release-cleanup.cjs's selectReleasesToDelete() retention logic
 * (separate stable and RC pools), its argument check and its require.main
 * import guard.
 */

const { test, describe } = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const SCRIPT_PATH = path.join(__dirname, '..', 'release-cleanup.cjs');
const { selectReleasesToDelete, DEFAULT_KEEP_COUNT, DEFAULT_KEEP_RC_COUNT } = require(SCRIPT_PATH);

function release(tagName, createdAt, isDraft = false) {
  return { tagName, createdAt, isDraft };
}

// Releases created one day apart, in the order given (oldest first).
function series(tags) {
  return tags.map((tag, i) => release(tag, new Date(Date.UTC(2026, 0, 1 + i)).toISOString()));
}

const names = list => list.map(r => r.tagName).sort();
const keep = (keepStable, keepRc) => ({ keepStable, keepRc });

describe('defaults', () => {
  test('keep counts', () => {
    assert.equal(DEFAULT_KEEP_COUNT, 10);
    assert.equal(DEFAULT_KEEP_RC_COUNT, 5);
  });
});

describe('selectReleasesToDelete: stable pool', () => {
  test('11 stable releases delete the oldest one', () => {
    const tags = Array.from({ length: 11 }, (_, i) => `v1.${i}.0`);
    assert.deepEqual(names(selectReleasesToDelete(series(tags), keep(10, 5))), ['v1.0.0']);
  });

  test('RC releases do not count toward the stable pool', () => {
    const stable = Array.from({ length: 10 }, (_, i) => `v1.${i}.0`);
    const rcs = ['v2.0.0-rc1', 'v2.0.0-rc2', 'v2.0.0-rc3'];
    assert.deepEqual(selectReleasesToDelete(series([...stable, ...rcs]), keep(10, 5)), []);
  });

  test('keepStable 0 deletes every stable release', () => {
    assert.equal(selectReleasesToDelete(series(['v1.0.0', 'v1.1.0']), keep(0, 5)).length, 2);
  });

  test('input order does not matter, sorts by createdAt', () => {
    const releases = [
      release('v1.2.0', '2026-03-01T00:00:00Z'),
      release('v1.0.0', '2026-01-01T00:00:00Z'),
      release('v1.1.0', '2026-02-01T00:00:00Z'),
    ];
    assert.deepEqual(names(selectReleasesToDelete(releases, keep(1, 5))), ['v1.0.0', 'v1.1.0']);
  });
});

describe('selectReleasesToDelete: RC pool', () => {
  test('RC with base at or below the highest stable is deleted, even in the newest 5', () => {
    const releases = series(['v1.0.0', 'v1.1.0-rc1', 'v1.1.0', 'v1.2.0-rc1', 'v1.1.0-rc2']);
    assert.deepEqual(names(selectReleasesToDelete(releases, keep(10, 5))), ['v1.1.0-rc1', 'v1.1.0-rc2']);
  });

  test('RC whose own final was pruned earlier is closed by a higher stable', () => {
    const releases = series(['v1.5.0-rc1', 'v1.6.0']);
    assert.deepEqual(names(selectReleasesToDelete(releases, keep(10, 5))), ['v1.5.0-rc1']);
  });

  test('highest stable counts even when it is outside the stable pool', () => {
    const releases = [
      release('v1.0.0', '2026-01-01T00:00:00Z'),
      release('v2.0.0-rc1', '2026-02-01T00:00:00Z'),
    ];
    // v1.0.0 is deleted by keepStable 0, but it was the highest stable: v2.0.0-rc1 stays open.
    assert.deepEqual(names(selectReleasesToDelete(releases, keep(0, 5))), ['v1.0.0']);
  });

  test('open-series RCs above 5 delete the oldest ones', () => {
    const tags = ['v1.0.0', ...Array.from({ length: 7 }, (_, i) => `v2.0.0-rc${i + 1}`)];
    assert.deepEqual(
      names(selectReleasesToDelete(series(tags), keep(10, 5))),
      ['v2.0.0-rc1', 'v2.0.0-rc2']
    );
  });

  test('with no stable release every RC is open', () => {
    assert.deepEqual(selectReleasesToDelete(series(['v1.0.0-rc1', 'v1.0.0-rc2']), keep(10, 5)), []);
  });
});

describe('selectReleasesToDelete: kept releases', () => {
  test('drafts are kept and never set the highest stable', () => {
    const releases = [
      release('v1.0.0', '2026-01-01T00:00:00Z'),
      release('v2.0.0', '2026-02-01T00:00:00Z', true),
      release('v1.5.0-rc1', '2026-03-01T00:00:00Z', true),
      release('v1.1.0-rc1', '2026-04-01T00:00:00Z'),
    ];
    assert.deepEqual(selectReleasesToDelete(releases, keep(0, 5)).map(r => r.tagName), ['v1.0.0']);
  });

  test('tags that parseReleaseTag refuses are kept', () => {
    const releases = [
      release('nightly', '2026-01-01T00:00:00Z'),
      release('v1.0', '2026-01-02T00:00:00Z'),
      release('v1.0.0-beta1', '2026-01-03T00:00:00Z'),
    ];
    assert.deepEqual(selectReleasesToDelete(releases, keep(0, 1)), []);
  });
});

describe('release-cleanup.cjs argument check', () => {
  function run(...args) {
    // An empty PATH makes any `gh` call fail, so a rejected argument must exit before reaching it.
    return spawnSync(process.execPath, [SCRIPT_PATH, ...args], { encoding: 'utf8', env: { ...process.env, PATH: '' } });
  }

  for (const bad of ['0', '-1', '2.5', 'abc']) {
    test(`keepRc ${bad} exits 1 without echoing the value`, () => {
      const result = run('10', bad);
      assert.equal(result.status, 1);
      assert.equal(result.stderr.trim(), 'Invalid keepRc: expected a whole number of 1 or more');
      assert.ok(!result.stderr.includes(bad === '0' ? 'keepRc: 0' : `: ${bad}`));
    });
  }
});

describe('release-cleanup.cjs source', () => {
  test('never passes --cleanup-tag to gh release delete', () => {
    const src = require('node:fs').readFileSync(SCRIPT_PATH, 'utf8');
    assert.ok(!/['"]--cleanup-tag['"]/.test(src));
  });
});

describe('release-cleanup.cjs require.main import guard', () => {
  test('requiring the module does not call gh or exit the process', () => {
    const result = spawnSync(
      'node',
      ['-e', `require(${JSON.stringify(SCRIPT_PATH)}); console.log('required-ok');`],
      { encoding: 'utf8' }
    );
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /required-ok/);
  });
});
