'use strict';

/**
 * Tests for the dashboard page logic module (internal/dashboard/web/static/view.js).
 * Uses Node's built-in test runner (node --test) — no npm install required,
 * consistent with the project's other .cjs test files. view.js has no DOM
 * access, so it is required directly here exactly as app.js uses it in the
 * browser. The DOM builders of render.js run here on a hand-written fake
 * document (fakeDoc below).
 */

const { test, describe } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const view = require('../static/view.js');

const SHIP_STATE_SCHEMA_PATH = path.join(
  __dirname,
  '../../../../plugins/sdlc/schemas/ship-state.schema.json'
);

function readStepStatusEnum() {
  const schema = JSON.parse(fs.readFileSync(SHIP_STATE_SCHEMA_PATH, 'utf8'));
  return schema.properties.steps.items.properties.status.enum;
}

function readStepNameEnum() {
  const schema = JSON.parse(fs.readFileSync(SHIP_STATE_SCHEMA_PATH, 'utf8'));
  return schema.properties.steps.items.properties.name.enum;
}

describe('stepGlyph', () => {
  test('keys equal the steps[].status enum of ship-state.schema.json', () => {
    const glyphStatuses = ['completed', 'skipped', 'in_progress', 'failed', 'pending'];
    const schemaStatuses = readStepStatusEnum();
    assert.deepEqual(glyphStatuses.slice().sort(), schemaStatuses.slice().sort());
  });

  test('maps each step status to one glyph and one color token', () => {
    assert.deepEqual(view.stepGlyph('completed'), { glyph: '●', token: 'signal-green' });
    assert.deepEqual(view.stepGlyph('skipped'), { glyph: '○', token: 'rail' });
    assert.deepEqual(view.stepGlyph('in_progress'), { glyph: '◉', token: 'signal-amber' });
    assert.deepEqual(view.stepGlyph('failed'), { glyph: '✕', token: 'signal-red' });
    assert.deepEqual(view.stepGlyph('pending'), { glyph: '○', token: 'rail' });
  });
});

describe('pipelineTone', () => {
  test('knows exactly the 4 pipeline status values', () => {
    const known = ['failed', 'stalled', 'running', 'completed'];
    for (const status of known) {
      assert.equal(typeof view.pipelineTone(status), 'string');
    }
    for (const status of ['pending', 'in_progress', 'skipped', 'unknown', '']) {
      assert.equal(view.pipelineTone(status), undefined);
    }
  });

  test('maps each pipeline status to its color token', () => {
    assert.equal(view.pipelineTone('failed'), 'signal-red');
    assert.equal(view.pipelineTone('stalled'), 'rail');
    assert.equal(view.pipelineTone('running'), 'signal-amber');
    assert.equal(view.pipelineTone('completed'), 'signal-green');
  });
});

describe('feedOrder', () => {
  test('puts unfinished pipelines first, then completed, input order kept', () => {
    const c1 = { id: 'c1', status: 'completed' };
    const r1 = { id: 'r1', status: 'running' };
    const c2 = { id: 'c2', status: 'completed' };
    const f1 = { id: 'f1', status: 'failed' };
    const s1 = { id: 's1', status: 'stalled' };
    const ordered = view.feedOrder([c1, r1, c2, f1, s1]);
    assert.deepEqual(ordered.map((p) => p.id), ['r1', 'f1', 's1', 'c1', 'c2']);
  });

  test('returns a new array and does not mutate the input', () => {
    const input = [{ status: 'completed' }, { status: 'failed' }];
    const ordered = view.feedOrder(input);
    assert.notEqual(ordered, input);
    assert.equal(input[0].status, 'completed');
  });

  test('returns an empty array for a missing list', () => {
    assert.deepEqual(view.feedOrder(undefined), []);
  });

  test('returns 5 groups in order: attention, running, failed, stalled, completed', () => {
    const attention = { kind: 'question', askedAt: '2026-10-08T10:00:00Z', header: 'Q', text: 't' };
    const c1 = { id: 'c1', status: 'completed' };
    const s1 = { id: 's1', status: 'stalled' };
    const f1 = { id: 'f1', status: 'failed' };
    const r1 = { id: 'r1', status: 'running' };
    const a1 = { id: 'a1', status: 'running', attention };
    const ordered = view.feedOrder([c1, s1, f1, r1, a1]);
    assert.deepEqual(ordered.map((p) => p.id), ['a1', 'r1', 'f1', 's1', 'c1']);
  });

  test('an attention pipeline goes first whatever its status', () => {
    const attention = { kind: 'permission', askedAt: '2026-10-08T10:00:00Z', header: 'Permission', text: 't' };
    const r1 = { id: 'r1', status: 'running' };
    const c1 = { id: 'c1', status: 'completed', attention };
    assert.deepEqual(view.feedOrder([r1, c1]).map((p) => p.id), ['c1', 'r1']);
  });

  test('inside a group the newer startedAt comes first', () => {
    const old = { id: 'old', status: 'running', startedAt: '2026-10-08T08:00:00Z' };
    const mid = { id: 'mid', status: 'running', startedAt: '2026-10-08T09:00:00Z' };
    const fresh = { id: 'fresh', status: 'running', startedAt: '2026-10-08T10:00:00Z' };
    assert.deepEqual(view.feedOrder([old, fresh, mid]).map((p) => p.id), ['fresh', 'mid', 'old']);
  });

  test('startedAt orders by time, not by text, across UTC offsets', () => {
    // 10:00+02:00 is 08:00Z, which is older than 09:00Z although its text sorts later.
    const offset = { id: 'offset', status: 'failed', startedAt: '2026-10-08T10:00:00+02:00' };
    const utc = { id: 'utc', status: 'failed', startedAt: '2026-10-08T09:00:00Z' };
    assert.deepEqual(view.feedOrder([offset, utc]).map((p) => p.id), ['utc', 'offset']);
  });

  test('an empty or unreadable startedAt comes last inside its group', () => {
    const none = { id: 'none', status: 'stalled', startedAt: '' };
    const bad = { id: 'bad', status: 'stalled', startedAt: 'not a time' };
    const absent = { id: 'absent', status: 'stalled' };
    const dated = { id: 'dated', status: 'stalled', startedAt: '2026-10-08T09:00:00Z' };
    assert.deepEqual(view.feedOrder([none, bad, absent, dated]).map((p) => p.id), ['dated', 'none', 'bad', 'absent']);
  });

  test('the sort is stable: equal pipelines keep their input order', () => {
    const t = '2026-10-08T09:00:00Z';
    const list = ['a', 'b', 'c', 'd', 'e', 'f'].map((id) => ({ id, status: 'completed', startedAt: t }));
    assert.deepEqual(view.feedOrder(list).map((p) => p.id), ['a', 'b', 'c', 'd', 'e', 'f']);
  });

  test('returns the same objects, not copies', () => {
    const r1 = { id: 'r1', status: 'running' };
    const c1 = { id: 'c1', status: 'completed' };
    const ordered = view.feedOrder([c1, r1]);
    assert.equal(ordered[0], r1);
    assert.equal(ordered[1], c1);
  });

  test('a missing entry or an unknown status ranks with the running group', () => {
    const c1 = { id: 'c1', status: 'completed' };
    const f1 = { id: 'f1', status: 'failed' };
    const odd = { id: 'odd', status: 'weird' };
    const ordered = view.feedOrder([c1, f1, null, odd]);
    assert.deepEqual(ordered.map((p) => (p ? p.id : null)), [null, 'odd', 'f1', 'c1']);
  });
});

describe('compareStartedDesc', () => {
  const older = { startedAt: '2026-10-08T08:00:00Z' };
  const newer = { startedAt: '2026-10-08T09:00:00Z' };

  test('a newer pipeline comes first', () => {
    assert.ok(view.compareStartedDesc(newer, older) < 0);
    assert.ok(view.compareStartedDesc(older, newer) > 0);
  });

  test('the same start time gives 0', () => {
    assert.equal(view.compareStartedDesc(newer, { startedAt: '2026-10-08T09:00:00Z' }), 0);
  });

  test('an empty startedAt comes after one that has a time', () => {
    assert.equal(view.compareStartedDesc({ startedAt: '' }, newer), 1);
    assert.equal(view.compareStartedDesc(newer, {}), -1);
  });

  test('2 empty or unreadable values give 0', () => {
    assert.equal(view.compareStartedDesc({ startedAt: '' }, { startedAt: 'bad' }), 0);
    assert.equal(view.compareStartedDesc(null, undefined), 0);
  });
});

describe('page logic exports', () => {
  test('view.js exports the feed, count, title, and elapsed helpers', () => {
    ['feedOrder', 'headerCounts', 'pageTitle', 'formatElapsed', 'compareStartedDesc'].forEach((name) => {
      assert.equal(typeof view[name], 'function', name);
    });
  });

  test('view.js exports the request builders and the detail lookup', () => {
    ['archiveRequest', 'clearRequest', 'itemUrl', 'itemSaveRequest', 'editNext', 'editCanSave', 'editHolds', 'editCloseAllowed', 'detailKey', 'detailItem',
      'deleteRequest', 'deleteResultText', 'deletePrompt', 'deleteKeyFromDataset',
      'preplanStatusRequest', 'researchStatusRequest', 'historyDeleteRequest', 'historyPicksByRepo', 'pairedShipCount',
      'historyDeleteQuestion', 'waitDismissRequest', 'itemPickKey', 'prunePicked', 'setPicked', 'deleteItemsQuestion',
      'deleteBatches', 'deleteItemsRun', 'severityChipOf', 'severityCounts', 'filterDeferred', 'activityRows'].forEach((name) => {
      assert.equal(typeof view[name], 'function', name);
    });
  });

  test('view.js exports the card layout, severity order, and fix count helpers', () => {
    ['severityOrder', 'fixCounts', 'columnCount', 'balanceColumns', 'isWideSection', 'sectionMeta'].forEach((name) => {
      assert.equal(typeof view[name], 'function', name);
    });
  });

  test('view.js exports the History filter and sort helpers', () => {
    ['defaultUi', 'historyOutcomeCounts', 'filterHistory', 'nextHistorySort', 'sortHistory', 'historyCells'].forEach((name) => {
      assert.equal(typeof view[name], 'function', name);
    });
  });

  test('view.js exports the Preplans and priority chip helpers', () => {
    ['preplanItems', 'preplanStatus', 'preplanStatusCounts', 'priorityCounts', 'dateLabel'].forEach((name) => {
      assert.equal(typeof view[name], 'function', name);
    });
  });
});

describe('PREPLAN_STATUSES', () => {
  test('lists the 4 statuses in chip order', () => {
    assert.deepEqual(view.PREPLAN_STATUSES, ['in progress', 'ready for plan', 'paused', 'planned']);
  });
});

describe('preplanItems', () => {
  const repos = [
    { root: '/a', name: 'a', preplans: [
      { slug: 'old', topic: 'Old', status: 'paused', path: '.sdlc-v2/preplan/old.md', updatedAt: '2026-10-01T10:00:00Z' },
      { slug: 'zeta', topic: 'Zeta', status: 'in progress', path: '.sdlc-v2/preplan/zeta.md', updatedAt: '2026-10-08T10:00:00Z' },
      { slug: 'none', topic: 'None', status: '', path: '.sdlc-v2/preplan/none.md', updatedAt: '' },
    ] },
    { root: '/b', name: 'b', preplans: [
      { slug: 'alpha', topic: 'Alpha', status: 'ready for plan', path: '.sdlc-v2/preplan/alpha.md', updatedAt: '2026-10-08T10:00:00Z' },
      { slug: 'new', topic: 'New', status: 'archived', path: '.sdlc-v2/preplan/new.md', updatedAt: '2026-10-09T10:00:00Z' },
    ] },
  ];

  test('newest first, equal times by slug, no time last; repo is the snapshot repo', () => {
    const items = view.preplanItems(repos, new Set());
    assert.deepEqual(items.map((i) => i.slug), ['new', 'alpha', 'zeta', 'old', 'none']);
    assert.equal(items[0].repo, repos[1]);
    assert.deepEqual(Object.keys(items[0]).sort(), ['durationMs', 'path', 'repo', 'slug', 'status', 'topic', 'updatedAt']);
  });

  test('a duration that is not a finite number gives 0', () => {
    const repos = [{ name: 'r', root: '/r', preplans: [
      { slug: 'a', updatedAt: '2026-10-08T10:00:00Z' },
      { slug: 'b', updatedAt: '2026-10-08T10:00:00Z', durationMs: '4800000' },
      { slug: 'c', updatedAt: '2026-10-08T10:00:00Z', durationMs: NaN },
      { slug: 'd', updatedAt: '2026-10-08T10:00:00Z', durationMs: 4800000 },
    ] }];
    // An empty scope keeps every repo. Equal times sort by slug.
    assert.deepEqual(view.preplanItems(repos, new Set()).map((i) => i.durationMs), [0, 0, 0, 4800000]);
  });

  test('the scope keeps the repos in scope only', () => {
    assert.deepEqual(view.preplanItems(repos, new Set(['/a'])).map((i) => i.slug), ['zeta', 'old', 'none']);
  });

  test('a repo with no preplans list gives no item', () => {
    assert.deepEqual(view.preplanItems([{ root: '/c' }], new Set()), []);
    assert.deepEqual(view.preplanItems(undefined, new Set()), []);
  });
});

describe('preplanStatus / preplanStatusCounts', () => {
  test('a status outside PREPLAN_STATUSES is unknown', () => {
    assert.equal(view.preplanStatus('paused'), 'paused');
    assert.equal(view.preplanStatus('planned'), 'planned');
    assert.equal(view.preplanStatus('archived'), 'unknown');
    assert.equal(view.preplanStatus(''), 'unknown');
    assert.equal(view.preplanStatus(undefined), 'unknown');
  });

  test('counts each status, and every other status as unknown', () => {
    const items = [{ status: 'paused' }, { status: 'paused' }, { status: 'in progress' }, { status: 'planned' }, { status: 'archived' }, { status: '' }];
    assert.deepEqual(view.preplanStatusCounts(items), { all: 6, 'in progress': 1, 'ready for plan': 0, paused: 2, planned: 1, unknown: 2 });
  });

  test('no items gives zeros', () => {
    assert.deepEqual(view.preplanStatusCounts(undefined), { all: 0, 'in progress': 0, 'ready for plan': 0, paused: 0, planned: 0, unknown: 0 });
  });
});

describe('priorityCounts', () => {
  test('counts high, medium, low; another priority counts in all only', () => {
    const deferred = [{ priority: 'high' }, { priority: 'low' }, { priority: 'low' }, { priority: 'urgent' }];
    assert.deepEqual(view.priorityCounts(deferred), { all: 4, high: 1, medium: 0, low: 2 });
  });

  test('no items gives zeros', () => {
    assert.deepEqual(view.priorityCounts(undefined), { all: 0, high: 0, medium: 0, low: 0 });
  });
});

describe('dateLabel', () => {
  test('gives Mon D HH:MM in the time zone, and empty for a bad time', () => {
    assert.equal(view.dateLabel('2026-10-08T14:04:12Z', 'UTC'), 'Oct 8 14:04');
    assert.equal(view.dateLabel('', 'UTC'), '');
    assert.equal(view.dateLabel('not a time', 'UTC'), '');
  });
});

describe('defaultUi', () => {
  test('gives the all outcome, no sort, and the all chips', () => {
    assert.deepEqual(view.defaultUi(), {
      historyOutcome: 'all', historySort: null, preplanStatus: 'all', preplanSort: null,
      deferredPriority: 'all', deferredSeverity: 'all', itemPicked: {},
    });
  });

  test('gives a new object on each call', () => {
    const a = view.defaultUi();
    a.historyOutcome = 'success';
    assert.equal(view.defaultUi().historyOutcome, 'all');
  });
});

describe('historyOutcomeCounts / filterHistory', () => {
  const runs = [
    { outcome: 'success' }, { outcome: 'done' }, { outcome: 'failure' }, { outcome: 'success' }, { outcome: '' }, {},
  ];

  test('counts all, success, failure, partial, then each other outcome in order of first use', () => {
    const counts = view.historyOutcomeCounts(runs);
    assert.deepEqual(Object.keys(counts), ['all', 'success', 'failure', 'partial', 'done']);
    assert.deepEqual(counts, { all: 6, success: 2, failure: 1, partial: 0, done: 1 });
  });

  test('no runs gives zero counts for the fixed chips', () => {
    assert.deepEqual(view.historyOutcomeCounts([]), { all: 0, success: 0, failure: 0, partial: 0 });
    assert.deepEqual(view.historyOutcomeCounts(undefined), { all: 0, success: 0, failure: 0, partial: 0 });
  });

  test('filterHistory keeps the runs of one outcome, or every run for all', () => {
    assert.deepEqual(view.filterHistory(runs, 'success'), [runs[0], runs[3]]);
    assert.deepEqual(view.filterHistory(runs, 'partial'), []);
    const every = view.filterHistory(runs, 'all');
    assert.deepEqual(every, runs);
    assert.notEqual(every, runs);
  });
});

describe('nextHistorySort', () => {
  // One case for each row of the nextHistorySort truth table.
  const cases = [
    [null, 'finished', { key: 'finished', dir: 'desc' }],
    [null, 'total', { key: 'total', dir: 'desc' }],
    [{ key: 'finished', dir: 'desc' }, 'finished', { key: 'finished', dir: 'asc' }],
    [{ key: 'finished', dir: 'asc' }, 'finished', { key: 'finished', dir: 'desc' }],
    [{ key: 'finished', dir: 'asc' }, 'total', { key: 'total', dir: 'desc' }],
  ];
  for (const [before, key, after] of cases) {
    test(`${JSON.stringify(before)} + ${key} gives ${JSON.stringify(after)}`, () => {
      assert.deepEqual(view.nextHistorySort(before, key), after);
    });
  }

  test('with PREPLAN_SORT_FIRST, repo starts asc and updated and duration start desc', () => {
    assert.deepEqual(view.PREPLAN_SORT_FIRST, { repo: 'asc' });
    assert.deepEqual(view.nextHistorySort(null, 'repo', view.PREPLAN_SORT_FIRST), { key: 'repo', dir: 'asc' });
    assert.deepEqual(view.nextHistorySort(null, 'updated', view.PREPLAN_SORT_FIRST), { key: 'updated', dir: 'desc' });
    assert.deepEqual(view.nextHistorySort(null, 'duration', view.PREPLAN_SORT_FIRST), { key: 'duration', dir: 'desc' });
    assert.deepEqual(view.nextHistorySort({ key: 'updated', dir: 'desc' }, 'repo', view.PREPLAN_SORT_FIRST), { key: 'repo', dir: 'asc' });
  });

  test('with PREPLAN_SORT_FIRST, a second click on the same key flips the order', () => {
    assert.deepEqual(view.nextHistorySort({ key: 'repo', dir: 'asc' }, 'repo', view.PREPLAN_SORT_FIRST), { key: 'repo', dir: 'desc' });
    assert.deepEqual(view.nextHistorySort({ key: 'repo', dir: 'desc' }, 'repo', view.PREPLAN_SORT_FIRST), { key: 'repo', dir: 'asc' });
    assert.deepEqual(view.nextHistorySort({ key: 'duration', dir: 'desc' }, 'duration', view.PREPLAN_SORT_FIRST), { key: 'duration', dir: 'asc' });
  });
});

describe('sortPreplans', () => {
  const ra = { name: 'alpha' };
  const rb = { name: 'Beta' };
  // Newest change first, as preplanItems gives them.
  const items = [
    { slug: 'b1', repo: rb, updatedAt: '2026-10-09T10:00:00Z', durationMs: 60000 },
    { slug: 'a1', repo: ra, updatedAt: '2026-10-08T10:00:00Z', durationMs: 0 },
    { slug: 'b2', repo: rb, updatedAt: '2026-10-07T10:00:00Z', durationMs: 4800000 },
    { slug: 'a2', repo: ra, updatedAt: '2026-10-06T10:00:00Z', durationMs: 26000 },
    { slug: 'n', repo: ra, updatedAt: '', durationMs: 0 },
  ];
  const slugs = (list) => list.map((i) => i.slug);

  test('null keeps the input order, in a new array', () => {
    const out = view.sortPreplans(items, null);
    assert.deepEqual(slugs(out), ['b1', 'a1', 'b2', 'a2', 'n']);
    assert.notEqual(out, items);
    assert.deepEqual(view.sortPreplans(undefined, null), []);
  });

  test('an unknown key keeps the input order', () => {
    assert.deepEqual(slugs(view.sortPreplans(items, { key: 'topic', dir: 'asc' })), ['b1', 'a1', 'b2', 'a2', 'n']);
  });

  test('updated sorts by change time in both orders, with no time last', () => {
    assert.deepEqual(slugs(view.sortPreplans(items, { key: 'updated', dir: 'desc' })), ['b1', 'a1', 'b2', 'a2', 'n']);
    assert.deepEqual(slugs(view.sortPreplans(items, { key: 'updated', dir: 'asc' })), ['a2', 'b2', 'a1', 'b1', 'n']);
  });

  test('repo sorts A to Z, then Z to A, and equal repos keep the newest-first order', () => {
    const first = view.nextHistorySort(null, 'repo', view.PREPLAN_SORT_FIRST);
    assert.deepEqual(slugs(view.sortPreplans(items, first)), ['a1', 'a2', 'n', 'b1', 'b2']);
    const second = view.nextHistorySort(first, 'repo', view.PREPLAN_SORT_FIRST);
    assert.deepEqual(slugs(view.sortPreplans(items, second)), ['b1', 'b2', 'a1', 'a2', 'n']);
  });

  test('duration sorts longest first, then shortest first, with 0 last in both orders', () => {
    const first = view.nextHistorySort(null, 'duration', view.PREPLAN_SORT_FIRST);
    assert.deepEqual(slugs(view.sortPreplans(items, first)), ['b2', 'b1', 'a2', 'a1', 'n']);
    const second = view.nextHistorySort(first, 'duration', view.PREPLAN_SORT_FIRST);
    assert.deepEqual(slugs(view.sortPreplans(items, second)), ['a2', 'b1', 'b2', 'a1', 'n']);
  });
});

describe('sortHistory', () => {
  const a = { id: 'a', endedAt: '2026-10-08T10:00:00Z', totalMs: 5000 };
  const b = { id: 'b', endedAt: '2026-10-08T12:00:00Z', totalMs: 0 };
  const c = { id: 'c', endedAt: '', totalMs: 9000 };
  const d = { id: 'd', endedAt: '2026-10-08T11:00:00Z', totalMs: 1000 };
  const runs = [a, b, c, d];
  const ids = (list) => list.map((r) => r.id);

  test('null sorts newest first by endedAt, with no endedAt last, in a new array', () => {
    const out = view.sortHistory(runs, null);
    assert.deepEqual(ids(out), ['b', 'd', 'a', 'c']);
    assert.notEqual(out, runs);
    assert.deepEqual(ids(runs), ['a', 'b', 'c', 'd']);
  });

  test('the first click on finished sorts newest first', () => {
    assert.deepEqual(ids(view.sortHistory(runs, view.nextHistorySort(null, 'finished'))), ['b', 'd', 'a', 'c']);
  });

  test('the first click on total sorts longest first', () => {
    assert.deepEqual(ids(view.sortHistory(runs, view.nextHistorySort(null, 'total'))), ['c', 'a', 'd', 'b']);
  });

  test('rows with no value go last in both directions', () => {
    assert.deepEqual(ids(view.sortHistory(runs, { key: 'finished', dir: 'asc' })), ['a', 'd', 'b', 'c']);
    assert.deepEqual(ids(view.sortHistory(runs, { key: 'total', dir: 'asc' })), ['d', 'a', 'c', 'b']);
    // totalMs <= 0 or absent counts as no value.
    const noTotal = [{ id: 'x', totalMs: -1 }, { id: 'y' }, { id: 'z', totalMs: 10 }];
    assert.deepEqual(ids(view.sortHistory(noTotal, { key: 'total', dir: 'desc' })), ['z', 'x', 'y']);
    assert.deepEqual(ids(view.sortHistory(noTotal, { key: 'total', dir: 'asc' })), ['z', 'x', 'y']);
  });

  test('plan and ship: the first click sorts longest first, the second shortest first, empty rows last', () => {
    const timed = [
      { id: 'p1', kind: 'plan', durationMs: 26000, totalMs: 26000 },
      { id: 's1', kind: 'ship', durationMs: 3600000, planDurationMs: 1200000, totalMs: 6000000 },
      { id: 'x', kind: 'execute', durationMs: 50000, totalMs: 50000 },
      { id: 's2', kind: 'ship', durationMs: 60000, totalMs: 60000 },
    ];
    const first = view.nextHistorySort(null, 'plan');
    assert.deepEqual(first, { key: 'plan', dir: 'desc' });
    assert.deepEqual(ids(view.sortHistory(timed, first)), ['s1', 'p1', 'x', 's2']);
    const second = view.nextHistorySort(first, 'plan');
    assert.deepEqual(second, { key: 'plan', dir: 'asc' });
    assert.deepEqual(ids(view.sortHistory(timed, second)), ['p1', 's1', 'x', 's2']);
    const ship = view.nextHistorySort(null, 'ship');
    assert.deepEqual(ids(view.sortHistory(timed, ship)), ['s1', 's2', 'p1', 'x']);
    assert.deepEqual(ids(view.sortHistory(timed, view.nextHistorySort(ship, 'ship'))), ['s2', 's1', 'p1', 'x']);
  });
});

describe('historyCells', () => {
  test('a ship row: plan from planDurationMs, ship from durationMs, total from totalMs', () => {
    assert.deepEqual(view.historyCells({ kind: 'ship', durationMs: 3600000, planDurationMs: 1200000, totalMs: 6000000 }),
      { planMs: 1200000, shipMs: 3600000, totalMs: 6000000 });
  });

  test('a ship row with no linked plan has no plan time', () => {
    assert.deepEqual(view.historyCells({ kind: 'ship', durationMs: 3600000, totalMs: 3600000 }),
      { planMs: null, shipMs: 3600000, totalMs: 3600000 });
  });

  test('a plan row: plan from durationMs, no ship time', () => {
    assert.deepEqual(view.historyCells({ kind: 'plan', durationMs: 26000, totalMs: 26000 }),
      { planMs: 26000, shipMs: null, totalMs: 26000 });
  });

  test('any other row: total only', () => {
    assert.deepEqual(view.historyCells({ kind: 'execute', durationMs: 5000, totalMs: 5000 }),
      { planMs: null, shipMs: null, totalMs: 5000 });
  });

  test('a total of 0 or none is no value', () => {
    for (const totalMs of [0, -5, undefined]) {
      assert.equal(view.historyCells({ kind: 'review', durationMs: 5000, totalMs }).totalMs, null, String(totalMs));
    }
  });
});

describe('severityOrder', () => {
  test('puts the highest severity first, and an unknown severity after info', () => {
    assert.deepEqual(
      view.severityOrder([{ severity: 'low' }, { severity: 'critical' }, { severity: 'x' }, { severity: 'low' }]),
      [1, 0, 3, 2]
    );
    assert.deepEqual(
      view.severityOrder([{ severity: 'x' }, { severity: 'info' }, { severity: 'medium' }, { severity: 'high' }]),
      [3, 2, 1, 0]
    );
  });

  test('items with the same severity keep their list order', () => {
    assert.deepEqual(view.severityOrder([{ severity: 'high' }, { severity: 'high' }, { severity: 'high' }]), [0, 1, 2]);
  });

  test('an empty or missing list gives an empty order', () => {
    assert.deepEqual(view.severityOrder([]), []);
    assert.deepEqual(view.severityOrder(undefined), []);
    assert.deepEqual(view.severityOrder(null), []);
  });

  test('a null item or a missing severity ranks as unknown', () => {
    assert.deepEqual(view.severityOrder([null, {}, { severity: 'info' }]), [2, 0, 1]);
  });
});

describe('fixCounts', () => {
  test('counts each status and the total', () => {
    assert.deepEqual(view.fixCounts([{ status: 'fixed' }, { status: 'fixing' }, { status: 'queued' }]), {
      total: 3, fixed: 1, fixing: 1, queued: 1, failed: 0, deferred: 0,
    });
    assert.deepEqual(view.fixCounts([{ status: 'failed' }, { status: 'deferred' }, { status: 'fixed' }, { status: 'fixed' }]), {
      total: 4, fixed: 2, fixing: 0, queued: 0, failed: 1, deferred: 1,
    });
  });

  test('an unknown status counts in the total only', () => {
    assert.deepEqual(view.fixCounts([{ status: 'weird' }, { status: 'fixed' }]), {
      total: 2, fixed: 1, fixing: 0, queued: 0, failed: 0, deferred: 0,
    });
  });

  test('a null item is skipped and does not count', () => {
    assert.deepEqual(view.fixCounts([null, { status: 'fixed' }, undefined]), {
      total: 1, fixed: 1, fixing: 0, queued: 0, failed: 0, deferred: 0,
    });
  });

  test('an empty or missing list gives all zeros', () => {
    const zeros = { total: 0, fixed: 0, fixing: 0, queued: 0, failed: 0, deferred: 0 };
    assert.deepEqual(view.fixCounts([]), zeros);
    assert.deepEqual(view.fixCounts(undefined), zeros);
  });
});

describe('columnCount', () => {
  test('a zero, negative, or missing width gives 1 column', () => {
    assert.equal(view.columnCount(0, 360, 12), 1);
    assert.equal(view.columnCount(-5, 360, 12), 1);
    assert.equal(view.columnCount(undefined, 360, 12), 1);
    assert.equal(view.columnCount(NaN, 360, 12), 1);
  });

  test('gives the number of columns of at least the minimum width that fit', () => {
    assert.equal(view.columnCount(1104, 360, 12), 3);
    assert.equal(view.columnCount(732, 360, 12), 2);
    assert.equal(view.columnCount(731, 360, 12), 1);
    assert.equal(view.columnCount(200, 360, 12), 1);
  });
});

describe('balanceColumns', () => {
  test('puts the tallest card first and each card in the shortest column', () => {
    assert.deepEqual(view.balanceColumns([100, 300, 200], 2), [[1], [0, 2]]);
  });

  test('cards keep their source order inside a column', () => {
    assert.deepEqual(view.balanceColumns([50, 50, 50, 50], 2), [[0, 2], [1, 3]]);
    assert.deepEqual(view.balanceColumns([10, 400, 10, 10, 10], 2), [[1], [0, 2, 3, 4]]);
  });

  test('one column holds every card in source order', () => {
    assert.deepEqual(view.balanceColumns([30, 10, 20], 1), [[0, 1, 2]]);
  });

  test('more columns than cards leaves the extra columns empty', () => {
    assert.deepEqual(view.balanceColumns([10, 20], 3), [[1], [0], []]);
  });

  test('no cards gives empty columns', () => {
    assert.deepEqual(view.balanceColumns([], 2), [[], []]);
  });
});

describe('fixes tile', () => {
  test('isWideSection is true for a fixes detail', () => {
    assert.equal(view.isWideSection({ kind: 'fixes' }), true);
  });

  test('sectionMeta counts the fixed fixes, and names the fixing ones', () => {
    const detail = { kind: 'fixes', fixes: [{ status: 'fixed' }, { status: 'fixing' }] };
    assert.equal(view.sectionMeta({ name: 'received-review', detail }), '1/2 fixed · 1 fixing');
  });

  test('sectionMeta omits the fixing part when no fix is running', () => {
    const detail = { kind: 'fixes', fixes: [{ status: 'fixed' }, { status: 'queued' }, { status: 'deferred' }] };
    assert.equal(view.sectionMeta({ name: 'received-review', detail }), '1/3 fixed');
  });

  test('sectionMeta of a fixes detail without fixes is 0/0 fixed', () => {
    assert.equal(view.sectionMeta({ name: 'received-review', detail: { kind: 'fixes' } }), '0/0 fixed');
  });
});

describe('harden tile', () => {
  test('isWideSection is true for a harden detail', () => {
    assert.equal(view.isWideSection({ kind: 'harden' }), true);
  });

  test('sectionMeta of 1 edit and an empty held list is 1 edit', () => {
    const detail = { kind: 'harden', harden: { edits: [{ surface: 'plan-guardrails' }], held: [] } };
    assert.equal(view.sectionMeta({ name: 'harden', detail }), '1 edit');
  });

  test('sectionMeta of 2 edits and 1 held row names the held rows', () => {
    const detail = { kind: 'harden', harden: { edits: [{}, {}], held: [{}] } };
    assert.equal(view.sectionMeta({ name: 'harden', detail }), '2 edits · 1 held back');
  });

  test('sectionMeta of a harden detail without harden data is 0 edits', () => {
    assert.equal(view.sectionMeta({ name: 'harden', detail: { kind: 'harden' } }), '0 edits');
  });
});

describe('defaultCollapsed', () => {
  test('COLLAPSE_FINISHED is true', () => {
    assert.equal(view.COLLAPSE_FINISHED, true);
  });

  test('a completed pipeline starts collapsed', () => {
    assert.equal(view.defaultCollapsed({ status: 'completed' }), true);
  });

  test('any other pipeline starts open', () => {
    for (const status of ['running', 'stalled', 'failed']) {
      assert.equal(view.defaultCollapsed({ status }), false);
    }
  });
});

describe('hasSection / sectionKind', () => {
  test('hasSection is true only for a step with a detail', () => {
    assert.equal(view.hasSection({ detail: { kind: 'waves' } }), true);
    assert.equal(view.hasSection({}), false);
    assert.equal(view.hasSection(null), false);
  });

  test('hasSection is true for a step with instructions and false for an empty list', () => {
    assert.equal(view.hasSection({ instructions: [{ key: 'pr', number: 1 }] }), true);
    assert.equal(view.hasSection({ instructions: [] }), false);
  });

  test('sectionKind returns the detail kind, or empty with no detail', () => {
    assert.equal(view.sectionKind({ detail: { kind: 'rounds' } }), 'rounds');
    assert.equal(view.sectionKind({}), '');
  });
});

describe('sectionMeta', () => {
  const task = (id, status) => ({ id, name: '', status });

  test('2 or more waves: wave count and task count', () => {
    const waves = [1, 2, 3, 4].map((n) => ({
      number: n,
      tasks: [task(n + 'a', 'completed'), task(n + 'b', 'completed'), task(n + 'c', 'completed')],
    }));
    assert.equal(
      view.sectionMeta({ detail: { kind: 'waves', waves } }),
      '4 waves · 12/12 tasks done'
    );
  });

  test('one wave: task count only', () => {
    const waves = [{ number: 1, tasks: [task('1', 'completed'), task('2', 'completed')] }];
    assert.equal(view.sectionMeta({ detail: { kind: 'waves', waves } }), '2/2 tasks done');
  });

  test('queued only: queued count', () => {
    const queued = [task('1', 'pending'), task('2', 'pending'), task('3', 'pending')];
    assert.equal(view.sectionMeta({ detail: { kind: 'waves', queued } }), '3 queued');
  });

  test('waves plus queued: queued tasks count in the total', () => {
    const waves = [{ number: 1, tasks: [task('1', 'completed')] }];
    const queued = [task('2', 'pending'), task('3', 'pending')];
    assert.equal(view.sectionMeta({ detail: { kind: 'waves', waves, queued } }), '1/3 tasks done');
  });

  test('a planned wave that has not started reads 0 of its tasks, with no queued part', () => {
    const wave1 = [{ number: 1, status: 'pending', tasks: [task('1', 'pending'), task('2', 'pending')] }];
    const wave2 = [{ number: 2, status: 'pending', tasks: [task('3', 'pending')] }];
    assert.equal(view.sectionMeta({ detail: { kind: 'waves', waves: wave1 } }), '0/2 tasks done');
    assert.equal(view.sectionMeta({ detail: { kind: 'waves', waves: wave2, queued: [] } }), '0/1 tasks done');
  });

  test('dimensions: done count, plus findings when reviewTotals exists', () => {
    const dimensions = [
      { name: 'a', status: 'completed' },
      { name: 'b', status: 'completed' },
      { name: 'c', status: 'completed' },
      { name: 'd', status: 'in_progress' },
      { name: 'e', status: 'pending' },
    ];
    assert.equal(
      view.sectionMeta({ detail: { kind: 'dimensions', dimensions } }),
      '3/5 dimensions done'
    );
    const reviewTotals = { found: 9, fixed: 6, deferred: 3, unaccounted: 0 };
    assert.equal(
      view.sectionMeta({ detail: { kind: 'dimensions', dimensions, reviewTotals } }),
      '3/5 dimensions done · 9 findings'
    );
  });

  test('dimensions: the planned count of the review plan is the total, not the listed rows', () => {
    const dimensions = [
      { name: 'a', status: 'completed' },
      { name: 'b', status: 'skipped', reason: 'stalled' },
    ];
    const reviewPlan = { wavesPlanned: 3, wavesRun: 1, dimensionsPlanned: 23, dimensionsRun: 2, neverStarted: 21 };
    assert.equal(
      view.sectionMeta({ detail: { kind: 'dimensions', dimensions, reviewPlan } }),
      '1/23 dimensions done'
    );
    const reviewTotals = { found: 1, fixed: 0, deferred: 0, unaccounted: 1 };
    assert.equal(
      view.sectionMeta({ detail: { kind: 'dimensions', dimensions, reviewPlan, reviewTotals } }),
      '1/23 dimensions done · 1 finding'
    );
  });

  test('dimensions: a review plan with 0 planned dimensions falls back to the listed rows', () => {
    const dimensions = [{ name: 'a', status: 'completed' }, { name: 'b', status: 'pending' }];
    const reviewPlan = { wavesPlanned: 0, wavesRun: 0, dimensionsPlanned: 0, dimensionsRun: 0, neverStarted: 0 };
    assert.equal(
      view.sectionMeta({ detail: { kind: 'dimensions', dimensions, reviewPlan } }),
      '1/2 dimensions done'
    );
  });

  test('explorers: area count and the sum of totals', () => {
    const explorers = [20, 15, 14, 12, 10].map((total, i) => ({ name: 'e' + i, total }));
    assert.equal(
      view.sectionMeta({ detail: { kind: 'explorers', explorers } }),
      '5 areas · 71 findings'
    );
  });

  test('rounds: row count of maxRounds', () => {
    const rounds = [1, 2, 3, 4, 5].map((n) => ({ n }));
    assert.equal(
      view.sectionMeta({ detail: { kind: 'rounds', rounds, maxRounds: 5 } }),
      '5 of 5 rounds'
    );
  });

  test('findings: 1 finding, N findings, or no findings', () => {
    const f = { text: 'x', severity: 'low' };
    assert.equal(view.sectionMeta({ detail: { kind: 'findings', findings: [f] } }), '1 finding');
    assert.equal(
      view.sectionMeta({ detail: { kind: 'findings', findings: [f, f, f] } }),
      '3 findings'
    );
    assert.equal(view.sectionMeta({ detail: { kind: 'findings' } }), 'no findings');
  });

  test('guardrails: the count, singular for 1, 0 with no counts', () => {
    assert.equal(view.sectionMeta({ detail: { kind: 'guardrails', guardrails: { total: 3, error: 2, warning: 1 } } }), '3 guardrails');
    assert.equal(view.sectionMeta({ detail: { kind: 'guardrails', guardrails: { total: 1, error: 1, warning: 0 } } }), '1 guardrail');
    assert.equal(view.sectionMeta({ detail: { kind: 'guardrails' } }), '0 guardrails');
  });

  test('result: the text before the first colon, or the whole text, or empty', () => {
    assert.equal(
      view.sectionMeta({ detail: { kind: 'result', result: 'nothing to commit: execute committed 2 wave commit(s)' } }),
      'nothing to commit'
    );
    assert.equal(view.sectionMeta({ detail: { kind: 'result', result: 'nothing to commit' } }), 'nothing to commit');
    assert.equal(view.sectionMeta({ detail: { kind: 'result' } }), '');
  });

  test('returns an empty string with no detail or an unknown kind', () => {
    assert.equal(view.sectionMeta({}), '');
    assert.equal(view.sectionMeta({ detail: { kind: 'other' } }), '');
  });
});

describe('isWideSection', () => {
  test('every waves tile is wide, with 0, 1, or N waves', () => {
    assert.equal(view.isWideSection({ kind: 'waves' }), true);
    assert.equal(view.isWideSection({ kind: 'waves', waves: [] }), true);
    assert.equal(view.isWideSection({ kind: 'waves', waves: [{}] }), true);
    assert.equal(view.isWideSection({ kind: 'waves', waves: [{}, {}] }), true);
    assert.equal(view.isWideSection({ kind: 'waves', waves: [{}, {}, {}] }), true);
  });

  test('explorers, rounds, and dimensions are wide', () => {
    assert.equal(view.isWideSection({ kind: 'explorers' }), true);
    assert.equal(view.isWideSection({ kind: 'rounds' }), true);
    assert.equal(view.isWideSection({ kind: 'dimensions' }), true);
  });

  test('a missing detail and findings are not wide', () => {
    assert.equal(view.isWideSection(null), false);
    assert.equal(view.isWideSection(undefined), false);
    assert.equal(view.isWideSection({ kind: 'findings' }), false);
    assert.equal(view.isWideSection({ kind: 'guardrails' }), false);
    assert.equal(view.isWideSection({ kind: 'result' }), false);
  });
});

describe('defaultStationIndex', () => {
  test('picks the first in_progress step', () => {
    const steps = [{ status: 'failed' }, { status: 'in_progress' }, { status: 'in_progress' }];
    assert.equal(view.defaultStationIndex(steps), 1);
  });

  test('else the first failed step', () => {
    const steps = [{ status: 'completed', detail: { kind: 'waves' } }, { status: 'failed' }];
    assert.equal(view.defaultStationIndex(steps), 1);
  });

  test('else the first step with a section', () => {
    const steps = [{ status: 'completed' }, { status: 'completed', detail: { kind: 'waves' } }];
    assert.equal(view.defaultStationIndex(steps), 1);
  });

  test('else 0', () => {
    assert.equal(view.defaultStationIndex([{ status: 'pending' }, { status: 'pending' }]), 0);
    assert.equal(view.defaultStationIndex([]), 0);
  });
});

describe('tileCount', () => {
  const steps = [{ detail: { kind: 'waves' } }, {}, { detail: { kind: 'dimensions' } }];

  test('counts steps with a section', () => {
    assert.equal(view.tileCount({ steps, issues: [] }, null), 2);
  });

  test('adds 1 with issues', () => {
    assert.equal(view.tileCount({ steps, issues: [{ text: 'x' }] }, null), 3);
  });

  test('adds 1 with a session', () => {
    assert.equal(view.tileCount({ steps, issues: [{ text: 'x' }] }, { id: 's' }), 4);
  });
});

describe('waveCommitState', () => {
  const done = { status: 'completed' };
  const open = { status: 'in_progress' };

  test('commitWaves false gives off', () => {
    assert.equal(view.waveCommitState({ committedSha: 'abc', tasks: [done] }, false), 'off');
  });

  test('a sha gives committed', () => {
    assert.equal(view.waveCommitState({ committedSha: 'abc', tasks: [done] }, true), 'committed');
  });

  test('no sha with all tasks done gives due', () => {
    assert.equal(view.waveCommitState({ committedSha: '', tasks: [done, done] }, true), 'due');
  });

  test('no sha with open tasks gives not-committed', () => {
    assert.equal(view.waveCommitState({ committedSha: '', tasks: [done, open] }, true), 'not-committed');
  });

  test('a wave with no tasks gives not-committed', () => {
    assert.equal(view.waveCommitState({ committedSha: '', tasks: [] }, true), 'not-committed');
  });

  test('an absent commitWaves behaves as on', () => {
    assert.equal(view.waveCommitState({ committedSha: '', tasks: [done] }, undefined), 'due');
  });

  test('a pending wave has no commit state, whatever commitWaves says', () => {
    const wave = { status: 'pending', committedSha: '', tasks: [open] };
    assert.equal(view.waveCommitState(wave, true), '');
    assert.equal(view.waveCommitState(wave, false), '');
    assert.equal(view.waveCommitState(wave, undefined), '');
  });

  test('a wave that is not pending keeps its commit state', () => {
    assert.equal(view.waveCommitState({ status: 'in_progress', committedSha: '', tasks: [open] }, true), 'not-committed');
    assert.equal(view.waveCommitState({ status: 'completed', committedSha: '', tasks: [done] }, false), 'off');
  });
});

describe('taskCounts', () => {
  test('counts completed tasks of the total', () => {
    const tasks = [{ status: 'completed' }, { status: 'completed' }, { status: 'pending' }];
    assert.deepEqual(view.taskCounts(tasks), { done: 2, total: 3 });
  });

  test('returns zeros for a missing list', () => {
    assert.deepEqual(view.taskCounts(undefined), { done: 0, total: 0 });
  });
});

describe('reviewTotalsText', () => {
  test('lists found, fixed, deferred, and unaccounted', () => {
    assert.equal(
      view.reviewTotalsText({ found: 9, fixed: 6, deferred: 3, unaccounted: 0 }),
      '9 findings · 6 fixed · 3 deferred · 0 unaccounted'
    );
  });
});

describe('reviewPlanText', () => {
  test('lists waves run, dimensions run, and never started', () => {
    assert.equal(
      view.reviewPlanText({ wavesPlanned: 3, wavesRun: 1, dimensionsPlanned: 23, dimensionsRun: 8, neverStarted: 15 }),
      'waves 1/3 run · dimensions 8/23 run · 15 never started'
    );
  });

  test('is empty without a plan', () => {
    assert.equal(view.reviewPlanText(undefined), '');
  });
});

describe('explorerMore', () => {
  test('returns the findings not shown', () => {
    assert.equal(view.explorerMore({ total: 12 }, 2), 10);
  });

  test('never goes below 0', () => {
    assert.equal(view.explorerMore({ total: 1 }, 2), 0);
  });
});

describe('kindLabel', () => {
  test('shortens execute to exec', () => {
    assert.equal(view.kindLabel('execute'), 'exec');
  });

  test('keeps ship, plan, and review unchanged', () => {
    for (const kind of ['ship', 'plan', 'review']) {
      assert.equal(view.kindLabel(kind), kind);
    }
  });
});

describe('stationLabel', () => {
  const LABELS = {
    execute: 'exec',
    commit: 'commit',
    review: 'review',
    harden: 'harden',
    'received-review': 'rcv-rev',
    'commit-fixes': 'fixes',
    'verify-openspec': 'spec-chk',
    'archive-openspec': 'archive',
    pr: 'pr',
    'verify-pipeline': 'ci',
    'await-remote-review': 'remote',
    'learnings-commit': 'learn',
  };

  test('the label table covers exactly the steps[].name enum of ship-state.schema.json', () => {
    assert.deepEqual(Object.keys(LABELS).sort(), readStepNameEnum().slice().sort());
  });

  test('maps each ship step name to its station label', () => {
    for (const name of readStepNameEnum()) {
      assert.equal(view.stationLabel(name), LABELS[name], name);
    }
  });

  test('returns an unknown name unchanged', () => {
    assert.equal(view.stationLabel('queued'), 'queued');
    assert.equal(view.stationLabel('wave 2'), 'wave 2');
  });
});

describe('repoChips', () => {
  test('returns one chip for each repo, in snapshot order', () => {
    const repos = [
      { root: '/b', name: 'b', pipelines: [{ status: 'running' }, { status: 'failed' }] },
      { root: '/a', name: 'a', pipelines: [{ status: 'completed' }] },
      { root: '/c', name: 'c' },
    ];
    assert.deepEqual(view.repoChips(repos), [
      { root: '/b', name: 'b', count: 2, hasFail: true },
      { root: '/a', name: 'a', count: 1, hasFail: false },
      { root: '/c', name: 'c', count: 0, hasFail: false },
    ]);
  });
});

describe('inScope', () => {
  test('an empty or missing scope holds every root', () => {
    assert.equal(view.inScope(new Set(), '/a'), true);
    assert.equal(view.inScope(undefined, '/a'), true);
  });

  test('a scope holds only its roots', () => {
    const scope = new Set(['/a']);
    assert.equal(view.inScope(scope, '/a'), true);
    assert.equal(view.inScope(scope, '/b'), false);
  });
});

describe('scopedCounts / headerCounts', () => {
  const repos = [
    {
      root: '/a',
      pipelines: [{ status: 'running' }, { status: 'failed' }],
      preplans: [{ slug: 'a1' }],
      learnings: [{}, {}],
      deferred: [{}],
      history: [{}],
    },
    {
      root: '/b',
      pipelines: [{ status: 'stalled' }, { status: 'running' }, { status: 'completed' }],
      preplans: [{ slug: 'b1' }, { slug: 'b2' }],
      learnings: [],
      deferred: [{}, {}],
      history: [{}, {}, {}],
    },
  ];

  test('scopedCounts counts every repo with an empty scope', () => {
    assert.deepEqual(view.scopedCounts(repos, new Set()), { pipelines: 5, activity: 5, history: 4, preplans: 3, research: 0 });
  });

  test('scopedCounts counts only the repos in scope; activity is learnings plus deferred', () => {
    assert.deepEqual(view.scopedCounts(repos, new Set(['/a'])), {
      pipelines: 2,
      activity: 3,
      history: 1,
      preplans: 1,
      research: 0,
    });
  });

  test('scopedCounts counts research files per scope, 0 for a repo with no research list', () => {
    const withResearch = [
      { root: '/a', research: [{ slug: 'r1' }, { slug: 'r2' }] },
      { root: '/b', research: [{ slug: 'r3' }] },
      { root: '/c' },
    ];
    assert.equal(view.scopedCounts(withResearch, new Set()).research, 3);
    assert.equal(view.scopedCounts(withResearch, new Set(['/a'])).research, 2);
    assert.equal(view.scopedCounts(withResearch, new Set(['/c'])).research, 0);
  });

  test('headerCounts counts running, stalled, and failed over all repos', () => {
    assert.deepEqual(view.headerCounts(repos), { running: 2, stalled: 1, failed: 1, waiting: 0 });
  });

  test('headerCounts waiting counts pipelines with attention over all repos', () => {
    const attention = { kind: 'question', askedAt: '2026-10-08T10:00:00Z', header: 'Q', text: 't' };
    const waitingRepos = [
      { root: '/a', pipelines: [{ status: 'running', attention }, { status: 'running' }] },
      { root: '/b', pipelines: [{ status: 'running', attention }, { status: 'failed' }, null] },
    ];
    assert.deepEqual(view.headerCounts(waitingRepos), { running: 3, stalled: 0, failed: 1, waiting: 2 });
  });

  test('headerCounts waiting adds the lone waits of every repo, also a repo that has no pipeline', () => {
    const lone = { kind: 'question', sessionId: 's1', toolUseId: 'toolu_1', askedAt: '2026-10-08T10:00:00Z' };
    const attention = { kind: 'question', askedAt: '2026-10-08T10:00:00Z', header: 'Q', text: 't' };
    const mixed = [
      { root: '/a', pipelines: [{ status: 'running', attention }], loneWaits: [lone, lone] },
      { root: '/b', pipelines: [], loneWaits: [lone] },
      { root: '/c', pipelines: [{ status: 'failed' }], loneWaits: [] },
      { root: '/d' },
    ];
    assert.deepEqual(view.headerCounts(mixed), { running: 1, stalled: 0, failed: 1, waiting: 4 });
  });

  test('headerCounts ignores a status that is not running, stalled, or failed', () => {
    const odd = [{ root: '/a', pipelines: [{ status: 'waiting' }, { status: 'completed' }, { status: 'constructor' }] }];
    assert.deepEqual(view.headerCounts(odd), { running: 0, stalled: 0, failed: 0, waiting: 0 });
  });

  test('headerCounts returns zeros for a missing list', () => {
    assert.deepEqual(view.headerCounts(undefined), { running: 0, stalled: 0, failed: 0, waiting: 0 });
  });
});

describe('pageTitle', () => {
  const attention = { kind: 'permission', askedAt: '2026-10-08T10:00:00Z', header: 'Permission', text: 't' };
  const repoA = { root: '/a', pipelines: [{ status: 'running', attention }, { status: 'running' }] };
  const repoB = { root: '/b', pipelines: [{ status: 'running', attention }, null] };

  test('puts the count of waiting runs before the base title', () => {
    assert.equal(view.pageTitle('SDLC dashboard', [repoA, repoB]), '(2) SDLC dashboard');
  });

  test('counts only the repos it is given', () => {
    assert.equal(view.pageTitle('SDLC dashboard', [repoA]), '(1) SDLC dashboard');
  });

  test('adds the lone waits of the repos it is given to the count', () => {
    const lone = { kind: 'permission', sessionId: 's1', toolUseId: '', askedAt: '2026-10-08T10:00:00Z' };
    const repoC = { root: '/c', pipelines: [], loneWaits: [lone, lone] };
    assert.equal(view.pageTitle('SDLC dashboard', [repoC]), '(2) SDLC dashboard');
    assert.equal(view.pageTitle('SDLC dashboard', [repoA, repoC]), '(3) SDLC dashboard');
    assert.equal(view.pageTitle('SDLC dashboard', [repoA]), '(1) SDLC dashboard');
  });

  test('a repo with an empty loneWaits list adds nothing', () => {
    assert.equal(view.pageTitle('SDLC dashboard', [{ root: '/e', pipelines: [], loneWaits: [] }]), 'SDLC dashboard');
  });

  test('returns the base title when no run waits', () => {
    assert.equal(view.pageTitle('SDLC dashboard', [{ root: '/c', pipelines: [{ status: 'running' }] }]), 'SDLC dashboard');
  });

  test('returns the base title for a missing repo list or a repo without pipelines', () => {
    assert.equal(view.pageTitle('SDLC dashboard', undefined), 'SDLC dashboard');
    assert.equal(view.pageTitle('SDLC dashboard', [{ root: '/d' }]), 'SDLC dashboard');
  });
});

describe('toggleAllLabel', () => {
  test('returns the collapse text when any detail is open', () => {
    assert.equal(view.toggleAllLabel(true), 'Collapse all details');
  });

  test('returns the expand text when no detail is open', () => {
    assert.equal(view.toggleAllLabel(false), 'Expand all details');
  });
});

describe('severityTone', () => {
  test('critical and high are red', () => {
    assert.equal(view.severityTone('critical'), 'signal-red');
    assert.equal(view.severityTone('high'), 'signal-red');
  });

  test('medium is amber', () => {
    assert.equal(view.severityTone('medium'), 'signal-amber');
  });

  test('low and info are rail', () => {
    assert.equal(view.severityTone('low'), 'rail');
    assert.equal(view.severityTone('info'), 'rail');
  });
});

describe('issueLocation', () => {
  test('file and line', () => {
    assert.equal(view.issueLocation({ file: 'a.go', line: '12-14' }), 'a.go:12-14');
  });

  test('file only', () => {
    assert.equal(view.issueLocation({ file: 'a.go', line: '' }), 'a.go');
  });

  test('ref when there is no file', () => {
    assert.equal(view.issueLocation({ file: '', ref: 'security' }), 'security');
  });

  test('empty when there is no file and no ref', () => {
    assert.equal(view.issueLocation({}), '');
  });
});

describe('outcomeGlyph', () => {
  test('maps each history outcome to a glyph', () => {
    assert.equal(view.outcomeGlyph('success'), '✓');
    assert.equal(view.outcomeGlyph('failure'), '✕');
    assert.equal(view.outcomeGlyph('partial'), '◐');
    assert.equal(view.outcomeGlyph('other'), '·');
  });
});

describe('formatDuration', () => {
  test('seconds under 1 minute', () => {
    assert.equal(view.formatDuration(26000), '26s');
  });

  test('minutes under 1 hour', () => {
    assert.equal(view.formatDuration(720000), '12m');
  });

  test('hours and zero-padded minutes', () => {
    assert.equal(view.formatDuration(3720000), '1h 02m');
  });

  test('empty for a bad value', () => {
    assert.equal(view.formatDuration(-1), '');
    assert.equal(view.formatDuration(undefined), '');
  });
});

describe('formatElapsed', () => {
  test('seconds under 1 minute', () => {
    assert.equal(view.formatElapsed(0), '0s');
    assert.equal(view.formatElapsed(26000), '26s');
  });

  test('minutes and seconds under 1 hour', () => {
    assert.equal(view.formatElapsed(60000), '1m 0s');
    assert.equal(view.formatElapsed(252000), '4m 12s');
    assert.equal(view.formatElapsed(3599999), '59m 59s');
  });

  test('1 hour or more uses the formatDuration text', () => {
    assert.equal(view.formatElapsed(3600000), '1h 00m');
    assert.equal(view.formatElapsed(3780000), '1h 03m');
    assert.equal(view.formatElapsed(3780000), view.formatDuration(3780000));
  });

  test('empty for a bad value', () => {
    assert.equal(view.formatElapsed(-1), '');
    assert.equal(view.formatElapsed(NaN), '');
    assert.equal(view.formatElapsed(Infinity), '');
    assert.equal(view.formatElapsed(undefined), '');
    assert.equal(view.formatElapsed('252000'), '');
  });
});

describe('relativeWhen / clockLabel', () => {
  const now = Date.parse('2026-10-07T14:02:09Z');

  test('under 60 s is just now', () => {
    assert.equal(view.relativeWhen('2026-10-07T14:01:30Z', now, 'UTC'), 'just now');
  });

  test('a time in the future is just now', () => {
    assert.equal(view.relativeWhen('2026-10-07T15:00:00Z', now, 'UTC'), 'just now');
  });

  test('under 60 min is minutes ago', () => {
    assert.equal(view.relativeWhen('2026-10-07T13:50:00Z', now, 'UTC'), '12m ago');
  });

  test('under 24 h is hours ago', () => {
    assert.equal(view.relativeWhen('2026-10-07T11:00:00Z', new Date(now), 'UTC'), '3h ago');
  });

  test('24 h or more is the date and clock in the time zone', () => {
    assert.equal(view.relativeWhen('2026-10-06T14:02:00Z', now, 'UTC'), 'Oct 6 14:02');
  });

  test('empty for a bad timestamp', () => {
    assert.equal(view.relativeWhen('not a date', now, 'UTC'), '');
    assert.equal(view.clockLabel('', 'UTC'), '');
  });

  test('clockLabel returns HH:MM in the time zone', () => {
    assert.equal(view.clockLabel('2026-10-07T14:02:09Z', 'UTC'), '14:02');
    assert.equal(view.clockLabel('2026-10-07T00:05:00Z', 'UTC'), '00:05');
  });
});

describe('shortId', () => {
  test('cuts an id longer than 8 characters', () => {
    assert.equal(view.shortId('abcdef1234'), 'abcdef12…');
    assert.equal(view.shortId('abcdef123'), 'abcdef12…');
  });

  test('keeps an id of 8 characters or fewer', () => {
    assert.equal(view.shortId('abcdef12'), 'abcdef12');
    assert.equal(view.shortId('abc'), 'abc');
  });
});

describe('pickSession', () => {
  const sessions = [
    { id: 's1', branch: 'feat', lastSeen: '2026-10-07T10:00:00Z' },
    { id: 's2', branch: 'feat', lastSeen: '2026-10-07T12:00:00Z' },
    { id: 's3', branch: 'main', lastSeen: '2026-10-07T13:00:00Z' },
  ];

  test('returns the session whose id matches', () => {
    assert.equal(view.pickSession({ sessionId: 's1', branch: 'feat' }, sessions), sessions[0]);
  });

  test('else the same-branch session with the newest lastSeen', () => {
    assert.equal(view.pickSession({ sessionId: '', branch: 'feat' }, sessions), sessions[1]);
    assert.equal(view.pickSession({ sessionId: 'gone', branch: 'feat' }, sessions), sessions[1]);
  });

  test('else null', () => {
    assert.equal(view.pickSession({ sessionId: '', branch: 'other' }, sessions), null);
    assert.equal(view.pickSession({ sessionId: '', branch: 'feat' }, []), null);
  });
});

describe('nextTabIndex', () => {
  test('ArrowLeft moves back and wraps', () => {
    assert.equal(view.nextTabIndex(0, 'ArrowLeft', 3), 2);
    assert.equal(view.nextTabIndex(2, 'ArrowLeft', 3), 1);
  });

  test('ArrowRight moves on and wraps', () => {
    assert.equal(view.nextTabIndex(2, 'ArrowRight', 3), 0);
    assert.equal(view.nextTabIndex(0, 'ArrowRight', 3), 1);
  });

  test('Home and End go to the ends', () => {
    assert.equal(view.nextTabIndex(1, 'Home', 3), 0);
    assert.equal(view.nextTabIndex(1, 'End', 3), 2);
  });

  test('any other key keeps the index', () => {
    assert.equal(view.nextTabIndex(1, 'Enter', 3), 1);
  });

  test('with 5 tabs ArrowRight goes from Preplans to Setup and End goes to Setup', () => {
    assert.equal(view.nextTabIndex(3, 'ArrowRight', 5), 4);
    assert.equal(view.nextTabIndex(4, 'ArrowRight', 5), 0);
    assert.equal(view.nextTabIndex(0, 'End', 5), 4);
  });
});

describe('pipelineKey / sectionKey', () => {
  test('pipelineKey joins the repo root and the pipeline id with a newline', () => {
    assert.equal(view.pipelineKey({ root: '/r' }, { id: 'ship-x' }), '/r\nship-x');
  });

  test('sectionKey appends the section name', () => {
    assert.equal(view.sectionKey('/r\nship-x', 'review'), '/r\nship-x/review');
    assert.equal(view.sectionKey('/r\nship-x', 'issues'), '/r\nship-x/issues');
    assert.equal(view.sectionKey('/r\nship-x', 'session'), '/r\nship-x/session');
  });
});

describe('parseHash', () => {
  const tabs = view.TAB_NAMES;

  test('TAB_NAMES lists the 7 tabs', () => {
    assert.deepEqual(view.TAB_NAMES, ['pipelines', 'activity', 'history', 'preplans', 'research', 'stats', 'setup']);
  });

  test('a tab name selects the tab', () => {
    assert.deepEqual(view.parseHash('#history', tabs), { tab: 'history', thread: null });
    assert.deepEqual(view.parseHash('#activity', tabs), { tab: 'activity', thread: null });
  });

  test('#preplans selects the Preplans tab', () => {
    assert.deepEqual(view.parseHash('#preplans', tabs), { tab: 'preplans', thread: null });
  });

  test('a pipeline id and a station number select both', () => {
    assert.deepEqual(view.parseHash('#ship-x/2', tabs), { pipelineId: 'ship-x', station: 2 });
  });

  test('a pipeline id alone selects no station', () => {
    assert.deepEqual(view.parseHash('#ship-x', tabs), { pipelineId: 'ship-x', station: null });
  });

  test('a part after the last slash that is not a number stays in the id', () => {
    assert.deepEqual(view.parseHash('#ship-x/abc', tabs), { pipelineId: 'ship-x/abc', station: null });
  });

  test('an empty hash gives null', () => {
    assert.equal(view.parseHash('', tabs), null);
    assert.equal(view.parseHash('#', tabs), null);
    assert.equal(view.parseHash('#?thread=x', tabs), null);
  });

  test('#pipelines gives the tab and a null thread', () => {
    assert.deepEqual(view.parseHash('#pipelines', tabs), { tab: 'pipelines', thread: null });
  });

  test('a tab hash with ?thread= gives the tab and the thread', () => {
    assert.deepEqual(view.parseHash('#pipelines?thread=7da2a17d-7244', tabs), { tab: 'pipelines', thread: '7da2a17d-7244' });
    assert.deepEqual(view.parseHash('#history?thread=x', tabs), { tab: 'history', thread: 'x' });
  });

  test('a thread id with a bad form is dropped', () => {
    assert.deepEqual(view.parseHash('#pipelines?thread=a/b', tabs), { tab: 'pipelines', thread: null });
    assert.deepEqual(view.parseHash('#pipelines?thread=', tabs), { tab: 'pipelines', thread: null });
    assert.deepEqual(view.parseHash('#pipelines?thread=' + 'a'.repeat(129), tabs), { tab: 'pipelines', thread: null });
    assert.deepEqual(view.parseHash('#ship-x?thread=a%2Fb', tabs), { pipelineId: 'ship-x', station: null });
  });

  test('only the thread key is read', () => {
    assert.deepEqual(view.parseHash('#pipelines?x=1&thread=t-2&y=3', tabs), { tab: 'pipelines', thread: 't-2' });
    assert.deepEqual(view.parseHash('#pipelines?other=t-2', tabs), { tab: 'pipelines', thread: null });
    assert.deepEqual(view.parseHash('#pipelines?threadx=t-2', tabs), { tab: 'pipelines', thread: null });
  });

  test('a run hash with ?thread= gives the run, the station and the thread', () => {
    assert.deepEqual(view.parseHash('#ship-feat-x-20261116T1?thread=t-1', tabs), {
      pipelineId: 'ship-feat-x-20261116T1',
      station: null,
      thread: 't-1',
    });
    assert.deepEqual(view.parseHash('#ship-x/3?thread=t-1', tabs), { pipelineId: 'ship-x', station: 3, thread: 't-1' });
  });

  test('a run hash with no thread has no thread key', () => {
    assert.deepEqual(view.parseHash('#ship-feat-x-20261116T1/3', tabs), { pipelineId: 'ship-feat-x-20261116T1', station: 3 });
  });
});

describe('thread filter', () => {
  test('THREAD_RE source equals ThreadIDPattern of internal/t3/t3.go', () => {
    const src = fs.readFileSync(path.join(__dirname, '../../../t3/t3.go'), 'utf8');
    const match = src.match(/const ThreadIDPattern = `([^`]*)`/);
    assert.ok(match, 'ThreadIDPattern not found in t3.go');
    assert.equal(view.THREAD_RE.source, match[1]);
  });

  test('inThread passes every pipeline with no filter, and only the thread with a filter', () => {
    assert.equal(view.inThread({ t3ThreadId: 'a' }, null), true);
    assert.equal(view.inThread({}, ''), true);
    assert.equal(view.inThread({ t3ThreadId: 'a' }, 'a'), true);
    assert.equal(view.inThread({ t3ThreadId: 'b' }, 'a'), false);
    assert.equal(view.inThread({}, 'a'), false);
  });

  test('threadShort keeps the first 8 characters', () => {
    assert.equal(view.threadShort('7da2a17d-7244'), '7da2a17d');
    assert.equal(view.threadShort('abc'), 'abc');
    assert.equal(view.threadShort(undefined), '');
  });

  test('panelSignatures: the thread changes the pipelines signature only', () => {
    const repos = [{ root: '/a', name: 'a', pipelines: [{ id: 'p1' }] }];
    const none = view.panelSignatures(repos, new Set());
    const withNull = view.panelSignatures(repos, new Set(), null);
    const t1 = view.panelSignatures(repos, new Set(), 't-1');
    const t2 = view.panelSignatures(repos, new Set(), 't-2');
    assert.deepEqual(withNull, none);
    assert.notEqual(t1.pipelines, none.pipelines);
    assert.notEqual(t1.pipelines, t2.pipelines);
    for (const name of ['activity', 'history', 'preplans', 'setup']) {
      assert.equal(t1[name], none[name], name);
    }
  });

  test('a changed thread draws the Pipelines panel again on a frame', () => {
    const repos = [{ root: '/a', name: 'a', pipelines: [{ id: 'p1' }] }];
    const drawn = view.panelSignatures(repos, new Set());
    const next = view.panelSignatures(repos, new Set(), 't-1');
    assert.deepEqual(view.panelsToDraw('frame', 'pipelines', next, drawn), ['pipelines']);
    assert.deepEqual(view.panelsToDraw('frame', 'pipelines', drawn, drawn), []);
  });
});

function fakeStorage(initial) {
  const map = new Map(initial ? Object.entries(initial) : []);
  return {
    getItem(key) {
      return map.has(key) ? map.get(key) : null;
    },
    setItem(key, value) {
      map.set(key, value);
    },
    _map: map,
  };
}

const throwingStorage = {
  getItem() {
    throw new Error('blocked');
  },
  setItem() {
    throw new Error('quota exceeded');
  },
};

describe('loadTab / saveTab', () => {
  test('TAB_KEY is sdlc-dashboard-tab', () => {
    assert.equal(view.TAB_KEY, 'sdlc-dashboard-tab');
  });

  test('loadTab returns pipelines when storage holds no value', () => {
    assert.equal(view.loadTab(fakeStorage()), 'pipelines');
  });

  test('loadTab returns pipelines for an unknown value', () => {
    assert.equal(view.loadTab(fakeStorage({ 'sdlc-dashboard-tab': 'bogus' })), 'pipelines');
  });

  test('loadTab returns pipelines when storage throws', () => {
    assert.equal(view.loadTab(throwingStorage), 'pipelines');
  });

  test('saveTab then loadTab round-trips the tab', () => {
    const storage = fakeStorage();
    view.saveTab(storage, 'history');
    assert.equal(storage._map.get('sdlc-dashboard-tab'), 'history');
    assert.equal(view.loadTab(storage), 'history');
  });

  test('saveTab does not throw when storage throws', () => {
    assert.doesNotThrow(() => view.saveTab(throwingStorage, 'history'));
  });
});

describe('loadRepoFilter / saveRepoFilter', () => {
  test('REPO_FILTER_KEY is sdlc-dashboard-repo-filter', () => {
    assert.equal(view.REPO_FILTER_KEY, 'sdlc-dashboard-repo-filter');
  });

  test('loadRepoFilter returns an empty set when storage holds no value', () => {
    assert.deepEqual(view.loadRepoFilter(fakeStorage()), new Set());
  });

  test('loadRepoFilter returns an empty set for bad JSON', () => {
    const storage = fakeStorage({ 'sdlc-dashboard-repo-filter': 'not json' });
    assert.deepEqual(view.loadRepoFilter(storage), new Set());
  });

  test('loadRepoFilter returns an empty set for JSON that is not an array', () => {
    const storage = fakeStorage({ 'sdlc-dashboard-repo-filter': '{"a":1}' });
    assert.deepEqual(view.loadRepoFilter(storage), new Set());
  });

  test('loadRepoFilter returns an empty set when storage throws', () => {
    assert.deepEqual(view.loadRepoFilter(throwingStorage), new Set());
  });

  test('saveRepoFilter then loadRepoFilter round-trips the set', () => {
    const storage = fakeStorage();
    view.saveRepoFilter(storage, new Set(['/repo-a', '/repo-b']));
    assert.equal(storage._map.get('sdlc-dashboard-repo-filter'), '["/repo-a","/repo-b"]');
    assert.deepEqual(view.loadRepoFilter(storage), new Set(['/repo-a', '/repo-b']));
  });

  test('saveRepoFilter does not throw when storage throws', () => {
    assert.doesNotThrow(() => view.saveRepoFilter(throwingStorage, new Set(['/repo-a'])));
  });
});

describe('cutText', () => {
  test('returns text unchanged when at or under the limit', () => {
    assert.equal(view.cutText('short text'), 'short text');
    const exactly120 = 'x'.repeat(120);
    assert.equal(view.cutText(exactly120), exactly120);
  });

  test('cuts to 120 runes plus an ellipsis for longer text', () => {
    const longText = 'x'.repeat(130);
    const result = view.cutText(longText);
    assert.equal(Array.from(result).length, 121);
    assert.ok(result.endsWith('…'));
    assert.equal(result.slice(0, 120), 'x'.repeat(120));
  });

  test('counts Unicode code points, not UTF-16 code units', () => {
    // U+1F600 is a surrogate pair in UTF-16 but a single code point.
    const longText = '\u{1F600}'.repeat(125);
    const result = view.cutText(longText);
    assert.equal(Array.from(result).length, 121);
    assert.ok(result.endsWith('…'));
  });

  test('accepts a custom max', () => {
    assert.equal(view.cutText('abcdef', 3), 'abc…');
    assert.equal(view.cutText('abc', 3), 'abc');
  });

  test('returns an empty string for empty or missing text', () => {
    assert.equal(view.cutText(''), '');
    assert.equal(view.cutText(null), '');
    assert.equal(view.cutText(undefined), '');
  });
});

describe('emptyText', () => {
  const EXPECTED = 'Nothing is running. Start /sdlc:ship in any repo and it shows here.';

  test('returns the empty-page text when no repo has a pipeline', () => {
    assert.equal(view.emptyText({ repos: [] }), EXPECTED);
    assert.equal(view.emptyText({ repos: [{ pipelines: [] }, { pipelines: [] }] }), EXPECTED);
  });

  test('returns the empty-page text for a missing or malformed snapshot', () => {
    assert.equal(view.emptyText(null), EXPECTED);
    assert.equal(view.emptyText(undefined), EXPECTED);
    assert.equal(view.emptyText({}), EXPECTED);
  });

  test('returns an empty string when any repo has a pipeline', () => {
    const snapshot = { repos: [{ pipelines: [] }, { pipelines: [{ status: 'running' }] }] };
    assert.equal(view.emptyText(snapshot), '');
  });
});

describe('connectionText', () => {
  test('returns Reconnecting for error', () => {
    assert.equal(view.connectionText('error'), 'Reconnecting…');
  });

  test('returns an empty string for open and snapshot', () => {
    assert.equal(view.connectionText('open'), '');
    assert.equal(view.connectionText('snapshot'), '');
  });

  test('returns the stop outcome text for stopped and stop-failed', () => {
    assert.equal(
      view.connectionText('stopped'),
      'Server stopped. Run /sdlc:dashboard to start it again.'
    );
    assert.equal(
      view.connectionText('stop-failed'),
      'The server did not stop. Run /sdlc:dashboard --stop.'
    );
  });

  test('returns an empty string for an unknown event', () => {
    assert.equal(view.connectionText('bogus'), '');
  });

  test('returns the connecting and paused texts', () => {
    assert.equal(view.connectionText('connecting'), 'Connecting…');
    assert.equal(view.connectionText('paused'), 'Paused while the page is hidden.');
  });

  test('CONNECTION_STATES equals the data-state values that app.css styles on .conn', () => {
    const css = fs.readFileSync(path.join(__dirname, '../static/app.css'), 'utf8');
    const styled = new Set();
    for (const m of css.matchAll(/\.conn\[data-state="([^"]+)"\]/g)) styled.add(m[1]);
    assert.deepEqual([...styled].sort(), view.CONNECTION_STATES.slice().sort());
  });

  test('every setConnection literal in app.js is a CONNECTION_STATES value', () => {
    const app = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');
    const used = [...app.matchAll(/setConnection\('([^']+)'\)/g)].map((m) => m[1]);
    assert.deepEqual([...new Set(used)].sort(), ['connecting', 'error', 'open', 'paused', 'snapshot']);
    used.forEach((state) => assert.ok(view.CONNECTION_STATES.includes(state), state));
    // The stop flow sets the stopResult value; both values are states too.
    assert.ok(view.CONNECTION_STATES.includes(view.stopResult(200)));
    assert.ok(view.CONNECTION_STATES.includes(view.stopResult(0)));
  });
});

describe('panelSignatures', () => {
  // One repo with a value in every field that any panel tab reads.
  function fullRepo(root) {
    return {
      name: 'repo-' + root,
      root: root,
      error: '',
      warnings: ['w1'],
      loneWaits: [{ sessionId: 's1' }],
      pipelines: [{ id: 'p1', status: 'running' }],
      sessions: [{ id: 's1' }],
      deferred: [{ id: 'd1', priority: 'high' }],
      learnings: [{ title: 'l1' }],
      history: [{ runId: 'r1' }],
      preplans: [{ file: 'a.md', status: 'paused' }],
      research: [{ id: 'r1', status: 'open' }],
    };
  }

  // A new value for a field, of the same JSON type as in fullRepo.
  function changed(repo, field) {
    const value = repo[field];
    if (Array.isArray(value)) return value.concat([{ added: true }]);
    return value + '-changed';
  }

  test('keys equal TAB_NAMES and PANEL_FIELDS keys', () => {
    const sigs = view.panelSignatures([fullRepo('/a')], new Set());
    assert.deepEqual(Object.keys(sigs).sort(), view.TAB_NAMES.slice().sort());
    assert.deepEqual(Object.keys(view.PANEL_FIELDS).sort(), view.TAB_NAMES.slice().sort());
  });

  test('PANEL_FIELDS lists the fields of each panel tab', () => {
    assert.deepEqual(view.PANEL_FIELDS, {
      pipelines: ['name', 'root', 'error', 'warnings', 'loneWaits', 'pipelines', 'sessions'],
      activity: ['name', 'root', 'deferred', 'learnings', 'preplans', 'research'],
      history: ['name', 'root', 'history'],
      preplans: ['name', 'root', 'warnings', 'preplans'],
      research: ['name', 'root', 'research'],
      stats: ['name', 'root'],
      setup: ['name', 'root'],
    });
  });

  test('a change of one field changes the signature of exactly the panel tabs that list it', () => {
    const fields = new Set();
    Object.values(view.PANEL_FIELDS).forEach((list) => list.forEach((f) => fields.add(f)));
    const before = view.panelSignatures([fullRepo('/a')], new Set());
    for (const field of fields) {
      const repo = fullRepo('/a');
      repo[field] = changed(repo, field);
      const after = view.panelSignatures([repo], new Set());
      for (const name of view.TAB_NAMES) {
        const lists = view.PANEL_FIELDS[name].includes(field);
        assert.equal(after[name] !== before[name], lists, `field ${field}, panel ${name}`);
      }
    }
  });

  test('a new loneWaits entry changes only pipelines', () => {
    const repo = fullRepo('/a');
    const before = view.panelSignatures([repo], new Set());
    repo.loneWaits = repo.loneWaits.concat([{ sessionId: 's2' }]);
    const after = view.panelSignatures([repo], new Set());
    assert.notEqual(after.pipelines, before.pipelines);
    assert.equal(after.activity, before.activity);
    assert.equal(after.history, before.history);
    assert.equal(after.preplans, before.preplans);
  });

  test('a field that no panel tab reads changes no signature', () => {
    const repo = fullRepo('/a');
    const before = view.panelSignatures([repo], new Set());
    repo.issueCount = 7;
    assert.deepEqual(view.panelSignatures([repo], new Set()), before);
  });

  test('equal repo data gives equal signatures', () => {
    assert.deepEqual(
      view.panelSignatures([fullRepo('/a')], new Set()),
      view.panelSignatures([fullRepo('/a')], new Set())
    );
  });

  test('a repo out of scope adds nothing; a scope change changes every signature', () => {
    const a = fullRepo('/a');
    const b = fullRepo('/b');
    const onlyA = view.panelSignatures([a], new Set());
    const scopedA = view.panelSignatures([a, b], new Set(['/a']));
    assert.deepEqual(scopedA, onlyA);
    const all = view.panelSignatures([a, b], new Set());
    for (const name of view.TAB_NAMES) assert.notEqual(all[name], scopedA[name], name);
    const outOfScope = fullRepo('/b');
    outOfScope.history = changed(outOfScope, 'history');
    assert.deepEqual(view.panelSignatures([a, outOfScope], new Set(['/a'])), scopedA);
  });

  test('no repos gives an empty list for each panel tab', () => {
    const sigs = view.panelSignatures(undefined, new Set());
    for (const name of view.TAB_NAMES) assert.equal(sigs[name], '[]');
  });
});

describe('panelsToDraw', () => {
  const sigs = { pipelines: 'P2', activity: 'A1', history: 'H1', preplans: 'R1' };

  test('frame with a changed signature draws the active panel tab', () => {
    assert.deepEqual(view.panelsToDraw('frame', 'pipelines', sigs, { pipelines: 'P1' }), ['pipelines']);
  });

  test('frame with the same signature draws nothing', () => {
    assert.deepEqual(view.panelsToDraw('frame', 'pipelines', sigs, { pipelines: 'P2' }), []);
  });

  test('click draws the active panel tab, also with the same signature', () => {
    assert.deepEqual(view.panelsToDraw('click', 'history', sigs, { history: 'H1' }), ['history']);
    assert.deepEqual(view.panelsToDraw('click', 'history', sigs, { history: 'H0' }), ['history']);
  });

  test('select draws the active panel tab, also with the same signature', () => {
    assert.deepEqual(view.panelsToDraw('select', 'activity', sigs, { activity: 'A1' }), ['activity']);
    assert.deepEqual(view.panelsToDraw('select', 'activity', sigs, { activity: 'A0' }), ['activity']);
  });

  test('a panel tab with no last draw is drawn, for every reason', () => {
    for (const reason of ['frame', 'click', 'select']) {
      assert.deepEqual(view.panelsToDraw(reason, 'preplans', sigs, Object.create(null)), ['preplans'], reason);
      assert.deepEqual(view.panelsToDraw(reason, 'preplans', sigs, { pipelines: 'P2' }), ['preplans'], reason);
    }
  });

  test('the first snapshot draws the active panel tab', () => {
    const first = view.panelSignatures([], new Set());
    assert.deepEqual(view.panelsToDraw('frame', 'pipelines', first, Object.create(null)), ['pipelines']);
  });

  test('only the active panel tab is drawn, never another one', () => {
    const drawn = { pipelines: 'P0', activity: 'A0', history: 'H0', preplans: 'R0' };
    for (const active of view.TAB_NAMES) {
      assert.deepEqual(view.panelsToDraw('frame', active, sigs, drawn), [active]);
    }
  });
});

describe('visibilityAction', () => {
  test('hidden with an open stream closes it, stopped or not', () => {
    assert.equal(view.visibilityAction(true, true, false), 'close');
    assert.equal(view.visibilityAction(true, true, true), 'close');
  });

  test('hidden with no stream does nothing, stopped or not', () => {
    assert.equal(view.visibilityAction(true, false, false), 'none');
    assert.equal(view.visibilityAction(true, false, true), 'none');
  });

  test('visible with no stream and a running server opens a stream', () => {
    assert.equal(view.visibilityAction(false, false, false), 'open');
  });

  test('visible with no stream after a server stop does nothing', () => {
    assert.equal(view.visibilityAction(false, false, true), 'none');
  });

  test('visible with an open stream does nothing, stopped or not', () => {
    assert.equal(view.visibilityAction(false, true, false), 'none');
    assert.equal(view.visibilityAction(false, true, true), 'none');
  });
});

describe('stopRequest', () => {
  test('returns null for an empty token', () => {
    assert.equal(view.stopRequest(''), null);
  });

  test('returns the fetch url and init for a non-empty token', () => {
    assert.deepEqual(view.stopRequest('abc123'), {
      url: '/api/stop',
      init: {
        method: 'POST',
        headers: { 'X-Sdlc-Token': 'abc123' },
      },
    });
  });
});

describe('stopResult', () => {
  test('returns stopped for 202', () => {
    assert.equal(view.stopResult(202), 'stopped');
  });

  test('returns stop-failed for any other status, including a network error (0)', () => {
    assert.equal(view.stopResult(403), 'stop-failed');
    assert.equal(view.stopResult(500), 'stop-failed');
    assert.equal(view.stopResult(0), 'stop-failed');
  });
});

describe('archiveRequest / clearRequest', () => {
  test('guardedPost is an export and builds a POST request with the token', () => {
    assert.deepEqual(view.guardedPost('t', '/api/x', { a: 1 }), {
      method: 'POST',
      url: '/api/x',
      headers: { 'X-Sdlc-Token': 't', 'Content-Type': 'application/json' },
      body: '{"a":1}',
    });
  });

  test('archiveRequest returns null when the token, repo, or run id is empty', () => {
    assert.equal(view.archiveRequest('', '/abs/repo', 'ship-x-1', false), null);
    assert.equal(view.archiveRequest('abc123', '', 'ship-x-1', false), null);
    assert.equal(view.archiveRequest('abc123', '/abs/repo', '', false), null);
  });

  test('archiveRequest returns a JSON POST with the token header', () => {
    const req = view.archiveRequest('abc123', '/abs/repo', 'ship-x-1', false);
    assert.equal(req.method, 'POST');
    assert.equal(req.url, '/api/run-archive');
    assert.deepEqual(req.headers, { 'X-Sdlc-Token': 'abc123', 'Content-Type': 'application/json' });
    assert.equal(typeof req.body, 'string');
    assert.deepEqual(JSON.parse(req.body), { repo: '/abs/repo', runId: 'ship-x-1', confirmStalled: false });
  });

  test('archiveRequest always sends confirmStalled as a boolean', () => {
    assert.equal(JSON.parse(view.archiveRequest('t', '/r', 'id', true).body).confirmStalled, true);
    assert.equal(JSON.parse(view.archiveRequest('t', '/r', 'id', false).body).confirmStalled, false);
    assert.equal(JSON.parse(view.archiveRequest('t', '/r', 'id').body).confirmStalled, false);
    assert.equal(JSON.parse(view.archiveRequest('t', '/r', 'id', 'yes').body).confirmStalled, false);
  });

  test('clearRequest returns null when the token or repo is empty', () => {
    assert.equal(view.clearRequest('', '/abs/repo'), null);
    assert.equal(view.clearRequest('abc123', ''), null);
  });

  test('clearRequest returns a JSON POST with the token header', () => {
    const req = view.clearRequest('abc123', '/abs/repo');
    assert.equal(req.method, 'POST');
    assert.equal(req.url, '/api/cache-clear');
    assert.deepEqual(req.headers, { 'X-Sdlc-Token': 'abc123', 'Content-Type': 'application/json' });
    assert.deepEqual(JSON.parse(req.body), { repo: '/abs/repo' });
  });
});

describe('itemUrl', () => {
  test('returns null when the repo or the id is empty', () => {
    assert.equal(view.itemUrl('', '20261213T101500Z-3f9a1c'), null);
    assert.equal(view.itemUrl('/abs/repo', ''), null);
  });

  test('encodes every value', () => {
    const url = view.itemUrl('/abs/repo', '20261213T101500Z-3f9a1c');
    assert.equal(url, '/api/item?repo=%2Fabs%2Frepo&id=20261213T101500Z-3f9a1c');
  });

  test('keeps characters that would split the query', () => {
    const query = new URL(view.itemUrl('/a b/repo', 'a&b=c#d'), 'http://localhost').searchParams;
    assert.equal(query.get('repo'), '/a b/repo');
    assert.equal(query.get('id'), 'a&b=c#d');
  });
});

// The body of GET /api/item for a deferred item, or for a learning with kind 'learning'.
function itemBody(extra, fields) {
  return Object.assign({
    id: 'i-1', version: 'v1', body: 'old text',
    fields: Object.assign({ kind: 'deferred', priority: 'medium' }, fields),
  }, extra);
}

const EDIT_OPEN = { type: 'open', repo: '/r', id: 'i-1' };
const editError = (code, message, suggestion) => ({ error: { code, message, suggestion } });

// The edit state after events, from a closed viewer.
function editAfter(...events) {
  return events.reduce((edit, event) => view.editNext(edit, event), null);
}

const EDIT_READ = { type: 'read', status: 200, body: itemBody() };
const editClean = () => editAfter(EDIT_OPEN, EDIT_READ);
const editDirty = () => view.editNext(editClean(), { type: 'input', body: 'my text' });
const editSaving = () => view.editNext(editDirty(), { type: 'save' });
const NEW_ITEM = { status: 200, body: itemBody({ version: 'v2', body: 'text of another session' }, { priority: 'low' }) };
const editConflict = () => view.editNext(editSaving(), {
  type: 'saved', status: 409, body: editError('ITEM_CHANGED', 'The item changed.', ''), read: NEW_ITEM,
});

describe('editNext: the state table', () => {
  test('closed, click on a row: loading', () => {
    assert.deepEqual(editAfter(EDIT_OPEN), {
      repo: '/r', id: 'i-1', version: '', body: '', priority: null, savedBody: '', savedPriority: null,
      status: 'loading', theirs: '', message: 'Loading…',
    });
  });

  test('loading, text read: clean', () => {
    assert.deepEqual(editClean(), {
      repo: '/r', id: 'i-1', version: 'v1', body: 'old text', priority: 'medium', savedBody: 'old text', savedPriority: 'medium',
      status: 'clean', theirs: '', message: '',
    });
  });

  test('loading, 404: gone with a message', () => {
    const edit = editAfter(EDIT_OPEN, { type: 'read', status: 404, body: editError('ITEM_GONE', 'x', 'y') });
    assert.equal(edit.status, 'gone');
    assert.equal(edit.message, 'This item is no longer open.');
  });

  test('clean, the user types or changes the priority: dirty, and Save is active', () => {
    assert.equal(view.editCanSave(editClean()), false);
    const typed = editDirty();
    assert.deepEqual([typed.status, typed.body, typed.savedBody, typed.priority], ['dirty', 'my text', 'old text', 'medium']);
    assert.equal(view.editCanSave(typed), true);
    const picked = view.editNext(editClean(), { type: 'input', priority: 'high' });
    assert.deepEqual([picked.status, picked.body, picked.priority, picked.savedPriority], ['dirty', 'old text', 'high', 'medium']);
    assert.equal(view.editCanSave(picked), true);
  });

  test('dirty, Save: saving, and no control changes the state', () => {
    const edit = editSaving();
    assert.equal(edit.status, 'saving');
    assert.equal(view.editCanSave(edit), false);
    for (const type of ['save', 'input', 'cancel']) assert.equal(view.editNext(edit, { type, body: 'x' }), edit, type);
  });

  test('saving, 200: clean with the stored text and the message of the server', () => {
    const edit = view.editNext(editSaving(), {
      type: 'saved', status: 200, body: { saved: true, version: 'v2', body: 'masked text', message: 'Saved. The mask changed the text.' },
    });
    assert.deepEqual([edit.status, edit.version, edit.body, edit.savedBody, edit.theirs], ['clean', 'v2', 'masked text', 'masked text', '']);
    assert.equal(edit.message, 'Saved. The mask changed the text.');
  });

  test('saving, 409: conflict with the new text, and theirs holds the text of the user', () => {
    const edit = editConflict();
    assert.deepEqual(
      [edit.status, edit.version, edit.body, edit.savedBody, edit.priority, edit.theirs],
      ['conflict', 'v2', 'text of another session', 'text of another session', 'low', 'my text']
    );
    assert.match(edit.message, /The file changed/);
    assert.equal(view.editCanSave(edit), false);
  });

  test('saving, 400 or 500: dirty with the error text and the text of the user', () => {
    for (const status of [400, 500]) {
      const edit = view.editNext(editSaving(), { type: 'saved', status, body: editError('X', 'It failed.', 'Try again.') });
      assert.deepEqual([edit.status, edit.body, edit.version, edit.message], ['dirty', 'my text', 'v1', 'It failed. Try again.']);
    }
  });

  test('saving, 404: gone, and theirs holds the text of the user', () => {
    const edit = view.editNext(editSaving(), { type: 'saved', status: 404, body: editError('ITEM_GONE', 'x', 'y') });
    assert.deepEqual([edit.status, edit.theirs], ['gone', 'my text']);
  });

  test('conflict, the user types: dirty with the new version, and theirs stays', () => {
    const edit = view.editNext(editConflict(), { type: 'input', body: 'merged' });
    assert.deepEqual([edit.status, edit.version, edit.body, edit.theirs], ['dirty', 'v2', 'merged', 'my text']);
  });

  test('dirty, Cancel: clean with the stored text', () => {
    const edit = view.editNext(view.editNext(editDirty(), { type: 'input', priority: 'high' }), { type: 'cancel' });
    assert.deepEqual([edit.status, edit.body, edit.priority], ['clean', 'old text', 'medium']);
  });

  test('dirty, Esc or close: one warning, then the viewer can close', () => {
    const edit = editDirty();
    assert.equal(view.editCloseAllowed(edit, false), false);
    const warned = view.editNext(edit, { type: 'warn' });
    assert.deepEqual([warned.status, warned.body], ['dirty', 'my text']);
    assert.match(warned.message, /not saved/);
    assert.equal(view.editCloseAllowed(warned, true), true);
  });
});

describe('editNext: answers outside the state table', () => {
  test('a read that fails shows the error, and a later read can succeed', () => {
    const edit = editAfter(EDIT_OPEN, { type: 'read', status: 500, body: editError('X', 'Read failed.', 'Try again.') });
    assert.deepEqual([edit.status, edit.message], ['failed', 'Read failed. Try again.']);
    assert.equal(view.editNext(edit, EDIT_READ).status, 'clean');
    assert.equal(editAfter(EDIT_OPEN, { type: 'read', status: 500, body: null }).message, 'The item cannot be loaded (HTTP 500).');
    assert.equal(editAfter(EDIT_OPEN, { type: 'read', status: 200, body: null }).status, 'failed');
    assert.match(editAfter(EDIT_OPEN, { type: 'read', status: 0, body: null }).message, /did not reach the dashboard/);
  });

  test('a read of the same version, or a failed one, changes nothing in clean', () => {
    const edit = editClean();
    assert.equal(view.editNext(edit, EDIT_READ), edit);
    assert.equal(view.editNext(edit, { type: 'read', status: 500, body: null }), edit);
  });

  test('a read of another version keeps the text of the field: stale, and a save still sends the old version', () => {
    const edit = view.editNext(editClean(), Object.assign({ type: 'read' }, NEW_ITEM));
    assert.deepEqual([edit.status, edit.body, edit.version], ['stale', 'old text', 'v1']);
    const typed = view.editNext(edit, { type: 'input', body: 'mine' });
    assert.deepEqual([typed.status, typed.version], ['dirty', 'v1']);
    assert.equal(view.editNext(edit, EDIT_READ).status, 'clean');
  });

  test('a late read never touches a text of the user', () => {
    for (const edit of [editDirty(), editSaving(), editConflict()]) {
      assert.equal(view.editNext(edit, Object.assign({ type: 'read' }, NEW_ITEM)), edit, edit.status);
      assert.equal(view.editNext(edit, { type: 'read', status: 404, body: null }), edit, edit.status);
    }
  });

  test('a save with no answer, a refused token, or a 200 with no text keeps the text: dirty', () => {
    for (const [status, body] of [[0, null], [403, editError('FORBIDDEN', 'Forbidden.', '')], [200, null]]) {
      const edit = view.editNext(editSaving(), { type: 'saved', status, body });
      assert.deepEqual([edit.status, edit.body], ['dirty', 'my text'], String(status));
      assert.notEqual(edit.message, '', String(status));
    }
  });

  test('after a 409, a second read with 404 gives gone, and a failed one gives dirty', () => {
    const body = editError('ITEM_CHANGED', 'The item changed.', '');
    const gone = view.editNext(editSaving(), { type: 'saved', status: 409, body, read: { status: 404, body: null } });
    assert.deepEqual([gone.status, gone.theirs], ['gone', 'my text']);
    const failed = view.editNext(editSaving(), { type: 'saved', status: 409, body, read: { status: 500, body: null } });
    assert.deepEqual([failed.status, failed.body, failed.message], ['dirty', 'my text', 'The item changed.']);
  });

  test('a conflict names the priority that the user set', () => {
    const picked = view.editNext(editDirty(), { type: 'input', priority: 'high' });
    const edit = view.editNext(view.editNext(picked, { type: 'save' }), { type: 'saved', status: 409, body: null, read: NEW_ITEM });
    assert.match(edit.message, /priority high/);
    assert.doesNotMatch(editConflict().message, /priority/);
  });

  test('a learning has no priority, and an input cannot give it one', () => {
    const read = { type: 'read', status: 200, body: itemBody({}, { kind: 'learning', priority: '' }) };
    const edit = editAfter(EDIT_OPEN, read, { type: 'input', priority: 'high' });
    assert.equal(edit.priority, null);
  });

  test('line ends read as the text field returns them', () => {
    const read = { type: 'read', status: 200, body: itemBody({ body: 'a\r\nb\rc' }) };
    assert.equal(editAfter(EDIT_OPEN, read).body, 'a\nb\nc');
  });

  test('a closed viewer ignores every event except open', () => {
    for (const type of ['read', 'input', 'save', 'saved', 'cancel', 'warn']) assert.equal(view.editNext(null, { type }), null, type);
  });
});

describe('editCloseAllowed and editHolds', () => {
  test('an item with no text of the user closes at once', () => {
    for (const edit of [null, editAfter(EDIT_OPEN), editClean()]) {
      assert.equal(view.editHolds(edit), false);
      assert.equal(view.editCloseAllowed(edit, false), true);
    }
  });

  test('a change, a save on its way, and the text of a refused save need one warning', () => {
    const gone = view.editNext(editSaving(), { type: 'saved', status: 404, body: null });
    for (const edit of [editDirty(), editSaving(), editConflict(), gone]) {
      assert.equal(view.editHolds(edit), true, edit.status);
      assert.equal(view.editCloseAllowed(edit, false), false, edit.status);
      assert.equal(view.editCloseAllowed(edit, true), true, edit.status);
    }
  });
});

describe('itemSaveRequest', () => {
  test('builds the POST to /api/item-save, with no priority when the user did not change it', () => {
    const req = view.itemSaveRequest('tok', editDirty());
    assert.deepEqual([req.method, req.url], ['POST', '/api/item-save']);
    assert.deepEqual(req.headers, { 'X-Sdlc-Token': 'tok', 'Content-Type': 'application/json' });
    assert.deepEqual(JSON.parse(req.body), { repo: '/r', id: 'i-1', version: 'v1', body: 'my text' });
  });

  test('sends the full text with a changed priority', () => {
    const req = view.itemSaveRequest('tok', view.editNext(editClean(), { type: 'input', priority: 'high' }));
    assert.deepEqual(JSON.parse(req.body), { repo: '/r', id: 'i-1', version: 'v1', body: 'old text', priority: 'high' });
  });

  test('returns null with no token, no edit, or no version', () => {
    assert.equal(view.itemSaveRequest('', editDirty()), null);
    assert.equal(view.itemSaveRequest('tok', null), null);
    assert.equal(view.itemSaveRequest('tok', editAfter(EDIT_OPEN)), null);
  });
});

describe('page wiring helpers', () => {
  test('view.js exports the four wiring helpers and errorText', () => {
    ['closeFocusSelector', 'confirmSteps', 'archiveResultText', 'clearResultText', 'errorText'].forEach((name) => {
      assert.equal(typeof view[name], 'function', name);
    });
  });
});

describe('errorText', () => {
  test('returns the message only, never the suggestion', () => {
    const body = { error: { code: 'X', message: 'It failed.', suggestion: 'Try again.' } };
    assert.equal(view.errorText(body, 'fallback'), 'It failed.');
  });

  test('returns the fallback when there is no message, even with a suggestion', () => {
    assert.equal(view.errorText({ error: { suggestion: 'Try again.' } }, 'fallback'), 'fallback');
    assert.equal(view.errorText({ error: { message: '' } }, 'fallback'), 'fallback');
    assert.equal(view.errorText(null, 'fallback'), 'fallback');
  });
});

describe('closeFocusSelector', () => {
  test('returns the Activity tab button when the key is empty', () => {
    assert.equal(view.closeFocusSelector(''), '#tab-activity');
    assert.equal(view.closeFocusSelector(), '#tab-activity');
    assert.equal(view.closeFocusSelector(null), '#tab-activity');
  });

  test('returns the attribute selector of the key', () => {
    assert.equal(view.closeFocusSelector('deferred:d-1'), '[data-detail="deferred:d-1"]');
    assert.equal(
      view.closeFocusSelector('learning:2026-10-08:plan: split the lanes'),
      '[data-detail="learning:2026-10-08:plan: split the lanes"]'
    );
  });

  test('escapes the double quote, the backslash, and line breaks of a key', () => {
    assert.equal(view.closeFocusSelector('learning:2026-10-08:say "hi"'), '[data-detail="learning:2026-10-08:say \\"hi\\""]');
    assert.equal(view.closeFocusSelector('deferred:a\\b'), '[data-detail="deferred:a\\\\b"]');
    assert.equal(view.closeFocusSelector('deferred:a\nb'), '[data-detail="deferred:a\\a b"]');
  });

  test('builds the selector of the key that detailKey builds for each kind', () => {
    const keys = [
      view.detailKey('deferred', { id: 'd-1' }),
      view.detailKey('issue', null, { pipeline: 'ship-1', index: 0 }),
      view.detailKey('learning', { id: 'L-1' }),
      view.detailKey('repeat', { id: 'R-1' }),
      view.detailKey('finding', null, { pipeline: 'ship-1', dimension: 'security', index: 2 }),
    ];
    keys.forEach((key) => {
      assert.equal(view.closeFocusSelector(key), '[data-detail="' + key + '"]');
    });
  });
});

describe('confirmSteps', () => {
  test('archive of a run that is not stalled asks once', () => {
    assert.deepEqual(view.confirmSteps('archive', 'completed'), ['archive']);
    assert.deepEqual(view.confirmSteps('archive', 'failed'), ['archive']);
    assert.deepEqual(view.confirmSteps('archive'), ['archive']);
  });

  test('archive of a stalled run asks a second time', () => {
    assert.deepEqual(view.confirmSteps('archive', 'stalled'), ['archive', 'stalled']);
  });

  test('clear asks once, whatever the status', () => {
    assert.deepEqual(view.confirmSteps('clear'), ['clear']);
    assert.deepEqual(view.confirmSteps('clear', 'stalled'), ['clear']);
  });

  test('an unknown action asks nothing', () => {
    assert.deepEqual(view.confirmSteps('stop'), []);
    assert.deepEqual(view.confirmSteps(''), []);
  });
});

describe('archiveResultText', () => {
  test('200 is ok with no text', () => {
    assert.deepEqual(view.archiveResultText(200, { runId: 'ship-1', dir: '/d', moved: [], deleted: [] }), {
      ok: true,
      text: '',
    });
  });

  test('409 shows the error message', () => {
    const body = { error: { code: 'RUN_ACTIVE', message: 'The run is still running.' } };
    assert.deepEqual(view.archiveResultText(409, body), { ok: false, text: 'The run is still running.' });
  });

  test('an error with a suggestion shows the message only', () => {
    const body = { error: { code: 'RUN_STALLED', message: 'The run stalled.', suggestion: 'Confirm to archive it.' } };
    assert.deepEqual(view.archiveResultText(409, body), {
      ok: false,
      text: 'The run stalled.',
    });
  });

  test('a response with no JSON body names the status', () => {
    assert.deepEqual(view.archiveResultText(500, null), { ok: false, text: 'Archive failed (HTTP 500).' });
  });

  test('a body with no message names the status', () => {
    assert.deepEqual(view.archiveResultText(500, {}), { ok: false, text: 'Archive failed (HTTP 500).' });
    assert.deepEqual(view.archiveResultText(500, { error: {} }), { ok: false, text: 'Archive failed (HTTP 500).' });
    assert.deepEqual(view.archiveResultText(500, { error: { message: '' } }), {
      ok: false,
      text: 'Archive failed (HTTP 500).',
    });
    assert.deepEqual(view.archiveResultText(500, 'boom'), { ok: false, text: 'Archive failed (HTTP 500).' });
  });

  test('a network error (status 0) is not ok', () => {
    assert.deepEqual(view.archiveResultText(0, null), { ok: false, text: 'Archive failed (HTTP 0).' });
  });
});

describe('clearResultText', () => {
  const MB = 1024 * 1024;

  test('two 200 results of 1 MB each give the sum', () => {
    const text = view.clearResultText([
      { repo: '/abs/repo-a', status: 200, body: { freedBytes: MB } },
      { repo: '/abs/repo-b', status: 200, body: { freedBytes: MB } },
    ]);
    assert.equal(text, 'Freed 2.0 MB.');
  });

  test('a failed request adds one line and does not change the sum', () => {
    const text = view.clearResultText([
      { repo: '/abs/repo-a', status: 200, body: { freedBytes: MB } },
      { repo: '/abs/repo', status: 404, body: { error: { code: 'REPO_NOT_FOUND', message: 'No such repo.' } } },
    ]);
    assert.equal(text, 'Freed 1.0 MB.\n/abs/repo: No such repo.');
  });

  test('one line for each failed request, in order, with the message only', () => {
    const text = view.clearResultText([
      { repo: '/a', status: 403, body: { error: { message: 'Forbidden.', suggestion: 'Reload the page.' } } },
      { repo: '/b', status: 500, body: null },
      { repo: '/c', status: 0, body: null },
    ]);
    assert.equal(
      text,
      [
        'Freed 0.0 KB.',
        '/a: Forbidden.',
        '/b: Clear failed (HTTP 500).',
        '/c: Clear failed (HTTP 0).',
      ].join('\n')
    );
  });

  test('a size under 1 MiB shows KB', () => {
    assert.equal(view.clearResultText([{ repo: '/a', status: 200, body: { freedBytes: 1536 } }]), 'Freed 1.5 KB.');
    assert.equal(view.clearResultText([{ repo: '/a', status: 200, body: { freedBytes: 0 } }]), 'Freed 0.0 KB.');
  });

  test('a size of 1 MiB or more shows MB', () => {
    assert.equal(view.clearResultText([{ repo: '/a', status: 200, body: { freedBytes: MB } }]), 'Freed 1.0 MB.');
    assert.equal(view.clearResultText([{ repo: '/a', status: 200, body: { freedBytes: 5.5 * MB } }]), 'Freed 5.5 MB.');
  });

  test('a 200 result with no freedBytes counts as 0', () => {
    assert.equal(view.clearResultText([{ repo: '/a', status: 200, body: null }]), 'Freed 0.0 KB.');
    assert.equal(view.clearResultText([{ repo: '/a', status: 200, body: {} }]), 'Freed 0.0 KB.');
  });

  test('no results give a size of 0', () => {
    assert.equal(view.clearResultText([]), 'Freed 0.0 KB.');
    assert.equal(view.clearResultText(), 'Freed 0.0 KB.');
  });
});

// A snapshot with one item of each detail kind. The ship pipeline has two
// review dimensions that each hold a finding at index 0. The review pipeline
// is a standalone review: one step for each dimension, kind findings.
function detailSnapshot() {
  return {
    repos: [
      {
        root: '/abs/repo-a',
        name: 'repo-a',
        learnings: [
          { id: 'L-1', date: '2026-10-08', heading: 'plan: split the lanes', runId: 'r1', branch: 'main' },
          { id: 'L-2', date: '2026-10-09', heading: 'harden', runId: 'r2', branch: 'main' },
        ],
        deferred: [
          {
            id: 'D-1', priority: 'high', description: 'Fix the race', created: '2026-10-01',
            source: 'review', severity: 'high', file: 'a.go', line: 42, reason: 'out of scope',
          },
          {
            id: 'D-2', priority: 'low', description: 'Rename it', created: '',
            source: '', severity: '', file: '', line: 0, reason: '',
          },
        ],
        pipelines: [
          {
            id: 'ship-x-1',
            kind: 'ship',
            issues: [
              { source: 'step', severity: 'high', text: 'commit failed', file: 'b.go', line: '12-14', ref: 'commit' },
              { source: 'wave', severity: 'low', text: 'slow wave', file: '', line: '', ref: 'wave 2' },
            ],
            steps: [
              { name: 'execute', detail: { kind: 'waves', waves: [] } },
              {
                name: 'review',
                detail: {
                  kind: 'dimensions',
                  dimensions: [
                    {
                      name: 'security',
                      findingItems: [{ text: 'SQL built from input', severity: 'high', file: 's.go', line: '7' }],
                    },
                    {
                      name: 'performance',
                      findingItems: [{ text: 'N+1 query', severity: 'medium', file: 'p.go', line: '' }],
                    },
                  ],
                },
              },
            ],
          },
          {
            id: 'review-20261008T120000',
            kind: 'review',
            issues: [],
            steps: [
              {
                name: 'docs',
                detail: { kind: 'findings', findings: [{ text: 'Stale doc', severity: 'low', file: 'd.md', line: '3' }] },
              },
            ],
          },
        ],
      },
      {
        root: '/abs/repo-b',
        name: 'repo-b',
        learnings: [],
        deferred: [],
        pipelines: [],
      },
    ],
  };
}

describe('detailKey', () => {
  test('builds the key of each kind from the fields the key uses', () => {
    assert.equal(view.detailKey('deferred', { id: 'D-1' }), 'deferred:D-1');
    assert.equal(view.detailKey('issue', null, { pipeline: 'ship-x-1', index: 3 }), 'issue:ship-x-1:3');
    assert.equal(
      view.detailKey('learning', { id: 'L-1', date: '2026-10-08', heading: 'plan: x' }),
      'learning:L-1'
    );
    assert.equal(
      view.detailKey('finding', null, { pipeline: 'ship-x-1', dimension: 'security', index: 0 }),
      'finding:ship-x-1:security:0'
    );
  });

  test('ignores fields that are not in the key', () => {
    assert.equal(
      view.detailKey('deferred', { id: 'D-1', priority: 'low' }, { pipeline: 'p', index: 9 }),
      'deferred:D-1'
    );
    assert.equal(
      view.detailKey('issue', { id: 'D-1', date: 'x' }, { pipeline: 'p', index: 1, dimension: 'd' }),
      'issue:p:1'
    );
  });

  test('accepts index 0', () => {
    assert.equal(view.detailKey('issue', null, { pipeline: 'p', index: 0 }), 'issue:p:0');
  });

  test('returns an empty string for an unknown kind or a missing key field', () => {
    assert.equal(view.detailKey('other', { id: 'D-1' }, { pipeline: 'p', index: 0 }), '');
    assert.equal(view.detailKey('deferred', {}), '');
    assert.equal(view.detailKey('deferred'), '');
    assert.equal(view.detailKey('issue', null, { pipeline: 'p' }), '');
    assert.equal(view.detailKey('issue', null, { index: 0 }), '');
    assert.equal(view.detailKey('learning', { date: '2026-10-08', heading: 'h' }), '');
    assert.equal(view.detailKey('repeat', {}), '');
    assert.equal(view.detailKey('finding', null, { pipeline: 'p', index: 0 }), '');
    assert.equal(view.detailKey('finding', null, { pipeline: 'p', dimension: 'd' }), '');
  });

  test('gives the same key for the same item in two snapshots', () => {
    const first = detailSnapshot();
    const second = detailSnapshot();
    second.repos[0].deferred[0].description = 'changed text';
    const keyIn = (snap) => ({
      deferred: view.detailKey('deferred', snap.repos[0].deferred[0]),
      learning: view.detailKey('learning', snap.repos[0].learnings[0]),
      issue: view.detailKey('issue', snap.repos[0].pipelines[0].issues[0], { pipeline: snap.repos[0].pipelines[0].id, index: 0 }),
    });
    assert.deepEqual(keyIn(first), keyIn(second));
  });

  test('gives two ship dimensions with a finding at index 0 two keys', () => {
    const a = view.detailKey('finding', null, { pipeline: 'ship-x-1', dimension: 'security', index: 0 });
    const b = view.detailKey('finding', null, { pipeline: 'ship-x-1', dimension: 'performance', index: 0 });
    assert.notEqual(a, b);
  });
});

describe('detailItem', () => {
  test('finds a deferred item with its metadata', () => {
    const item = view.detailItem(detailSnapshot(), 'deferred:D-1');
    assert.deepEqual(item, {
      kind: 'deferred',
      id: 'D-1',
      repo: '/abs/repo-a',
      links: [],
      title: 'D-1 (high)',
      text: 'Fix the race',
      meta: [
        ['Created', '2026-10-01'],
        ['Source', 'review'],
        ['Severity', 'high'],
        ['File', 'a.go'],
        ['Line', '42'],
        ['Reason', 'out of scope'],
      ],
    });
  });

  test('leaves out the empty metadata of a deferred item', () => {
    const item = view.detailItem(detailSnapshot(), 'deferred:D-2');
    assert.equal(item.title, 'D-2 (low)');
    assert.deepEqual(item.meta, []);
  });

  test('finds an issue by pipeline id and row index', () => {
    const snap = detailSnapshot();
    assert.deepEqual(view.detailItem(snap, 'issue:ship-x-1:0'), {
      kind: 'issue',
      repo: '/abs/repo-a',
      title: 'high: step',
      text: 'commit failed',
      meta: [
        ['Source', 'step'],
        ['Severity', 'high'],
        ['File', 'b.go'],
        ['Line', '12-14'],
        ['Ref', 'commit'],
      ],
    });
    assert.equal(view.detailItem(snap, 'issue:ship-x-1:1').text, 'slow wave');
    assert.equal(view.detailItem(snap, 'issue:ship-x-1:2'), null);
  });

  test('finds a learning by its id, with an empty text', () => {
    const item = view.detailItem(detailSnapshot(), 'learning:L-1');
    assert.deepEqual(item, {
      kind: 'learning',
      id: 'L-1',
      links: [],
      repo: '/abs/repo-a',
      title: 'plan: split the lanes',
      text: '',
      meta: [['Date', '2026-10-08']],
    });
  });

  test('finds a finding of a ship dimension', () => {
    const item = view.detailItem(detailSnapshot(), 'finding:ship-x-1:security:0');
    assert.deepEqual(item, {
      kind: 'finding',
      repo: '/abs/repo-a',
      title: 'high: s.go:7',
      text: 'SQL built from input',
      meta: [
        ['Pipeline', 'ship-x-1'],
        ['Dimension', 'security'],
        ['Severity', 'high'],
      ],
    });
  });

  test('finds a finding of a standalone review step by the step name', () => {
    const item = view.detailItem(detailSnapshot(), 'finding:review-20261008T120000:docs:0');
    assert.equal(item.kind, 'finding');
    assert.equal(item.title, 'low: d.md:3');
    assert.equal(item.text, 'Stale doc');
    assert.deepEqual(item.meta[1], ['Dimension', 'docs']);
  });

  test('two ship dimensions with a finding at index 0 give two keys and two items', () => {
    const snap = detailSnapshot();
    const keyA = view.detailKey('finding', null, { pipeline: 'ship-x-1', dimension: 'security', index: 0 });
    const keyB = view.detailKey('finding', null, { pipeline: 'ship-x-1', dimension: 'performance', index: 0 });
    assert.notEqual(keyA, keyB);
    const itemA = view.detailItem(snap, keyA);
    const itemB = view.detailItem(snap, keyB);
    assert.equal(itemA.text, 'SQL built from input');
    assert.equal(itemB.text, 'N+1 query');
    assert.deepEqual(itemA.meta[1], ['Dimension', 'security']);
    assert.deepEqual(itemB.meta[1], ['Dimension', 'performance']);
  });

  test('a finding without a line shows the file only', () => {
    assert.equal(view.detailItem(detailSnapshot(), 'finding:ship-x-1:performance:0').title, 'medium: p.go');
  });

  test('returns the item of every key a builder makes', () => {
    const snap = detailSnapshot();
    const keys = [
      view.detailKey('deferred', snap.repos[0].deferred[1]),
      view.detailKey('learning', snap.repos[0].learnings[1]),
      view.detailKey('issue', null, { pipeline: 'ship-x-1', index: 1 }),
      view.detailKey('finding', null, { pipeline: 'review-20261008T120000', dimension: 'docs', index: 0 }),
    ];
    keys.forEach((key) => {
      assert.notEqual(view.detailItem(snap, key), null, key);
    });
  });

  test('returns the item again after a snapshot rebuild', () => {
    const key = view.detailKey('deferred', { id: 'D-1' });
    const rebuilt = detailSnapshot();
    rebuilt.repos[0].deferred[0].description = 'Fix the race, now with a test';
    assert.equal(view.detailItem(rebuilt, key).text, 'Fix the race, now with a test');
  });

  test('returns the root of the repo that holds the item', () => {
    const snap = detailSnapshot();
    snap.repos[1].deferred = [{ id: 'D-9', priority: 'low', description: 'in b' }];
    assert.equal(view.detailItem(snap, 'deferred:D-9').repo, '/abs/repo-b');
  });

  test('an item links each of its repeats, and a repeat links the root item first', () => {
    const snap = detailSnapshot();
    snap.repos[0].deferred[0].repeatIds = ['R-1', 'R-2'];
    const repeat = (id, current) => ({ id, key: 'repeat:' + id, root: false, current });
    assert.deepEqual(view.detailItem(snap, 'deferred:D-1').links, [repeat('R-1', false), repeat('R-2', false)]);
    assert.deepEqual(view.detailItem(snap, 'repeat:R-2'), {
      kind: 'deferred',
      id: 'R-2',
      repo: '/abs/repo-a',
      title: 'Repeat R-2',
      text: '',
      meta: [['Repeat of', 'D-1']],
      repeatOf: 'D-1',
      links: [{ id: 'D-1', key: 'deferred:D-1', root: true, current: false }, repeat('R-1', false), repeat('R-2', true)],
    });
    snap.repos[0].learnings[0].repeatIds = ['R-3'];
    assert.equal(view.detailItem(snap, 'repeat:R-3').kind, 'learning');
    assert.equal(view.detailItem(snap, 'repeat:R-4'), null);
  });

  test('repeatMeta keeps the root id first and leaves out the empty fields', () => {
    assert.deepEqual(view.repeatMeta('D-1', { created: '2026-10-01', source: '', file: 'a.go', line: 0 }), [
      ['Repeat of', 'D-1'], ['Created', '2026-10-01'], ['File', 'a.go'],
    ]);
  });

  test('a root limits the search: two clones hold items with the same id', () => {
    const snap = detailSnapshot();
    snap.repos[1].deferred = [{ id: 'D-1', priority: 'low', description: 'in b' }];
    assert.equal(view.detailItem(snap, 'deferred:D-1').repo, '/abs/repo-a');
    assert.equal(view.detailItem(snap, 'deferred:D-1', '/abs/repo-b').repo, '/abs/repo-b');
    assert.equal(view.detailItem(snap, 'deferred:D-1', '/abs/repo-c'), null);
  });

  test('returns null for a gone item, an empty key, or an empty snapshot', () => {
    const snap = detailSnapshot();
    assert.equal(view.detailItem(snap, 'deferred:D-404'), null);
    assert.equal(view.detailItem(snap, 'finding:ship-x-1:security:1'), null);
    assert.equal(view.detailItem(snap, 'finding:ship-x-1:other:0'), null);
    assert.equal(view.detailItem(snap, 'learning:gone'), null);
    assert.equal(view.detailItem(snap, 'bogus'), null);
    assert.equal(view.detailItem(snap, ''), null);
    assert.equal(view.detailItem(null, 'deferred:D-1'), null);
    assert.equal(view.detailItem({}, 'deferred:D-1'), null);
    assert.equal(view.detailItem({ repos: [{ root: '/r' }] }, 'deferred:D-1'), null);
  });
});

describe('worktreeLabel', () => {
  test('returns an empty string when worktree is empty', () => {
    assert.equal(view.worktreeLabel('/repo', ''), '');
  });

  test('returns an empty string when worktree equals repoRoot', () => {
    assert.equal(view.worktreeLabel('/repo', '/repo'), '');
  });

  test('returns the last path part of a linked worktree', () => {
    assert.equal(view.worktreeLabel('/repo', '/repo-feat-x'), 'repo-feat-x');
    assert.equal(view.worktreeLabel('/Users/me/repo', '/Users/me/repo-feat-x'), 'repo-feat-x');
  });

  test('ignores a trailing slash', () => {
    assert.equal(view.worktreeLabel('/repo', '/repo-feat-x/'), 'repo-feat-x');
  });
});

describe('browser global fallback', () => {
  test('view.js assigns root.sdlcView when module.exports is unavailable', () => {
    const source = fs.readFileSync(path.join(__dirname, '../static/view.js'), 'utf8');
    const fakeRoot = {};
    // The file's own IIFE calls itself with `this` as `root`, so bind `this`
    // via .call() instead of passing a `root` argument.
    // eslint-disable-next-line no-new-func
    const run = new Function('module', source);
    run.call(fakeRoot);
    assert.equal(typeof fakeRoot.sdlcView, 'object');
    assert.equal(typeof fakeRoot.sdlcView.stepGlyph, 'function');
  });
});

// --- render.js: DOM builders on a fake document ---------------------------------

const render = require('../static/render.js');

// The fake document: the DOM calls the render.js builders may use, and no more.
// A new DOM call in a builder needs a matching method here. tickElapsed reads
// the page with querySelectorAll and getAttribute, so its tests use
// fakeElapsedDoc and fakeElapsedNode below. packDimensionGrid reads the
// layout and moves nodes, so its tests use fakeGridDoc.
function fakeDoc() {
  function node(tag) { return { tagName: tag, className: '', attrs: {}, children: [], textContent: '', open: false, hidden: false,
    setAttribute(k, v) { this.attrs[k] = String(v); }, appendChild(c) { this.children.push(c); return c; } }; }
  return { createElement: node };
}

// Visible text of a node: its own textContent, then the text of its children in order.
function textOf(node) {
  return node.textContent + node.children.map(textOf).join('');
}

function findAll(node, match) {
  const out = match(node) ? [node] : [];
  for (const child of node.children) out.push(...findAll(child, match));
  return out;
}

function classesOf(node) {
  return node.className.split(' ').filter(Boolean);
}

function byClass(node, cls) {
  return findAll(node, (n) => classesOf(n).includes(cls));
}

function oneByClass(node, cls) {
  const found = byClass(node, cls);
  assert.equal(found.length, 1, `want one .${cls}, got ${found.length}`);
  return found[0];
}

const REPO = { root: '/src/app', name: 'app', sessions: [] };

function pipeline(extra) {
  return Object.assign(
    {
      id: 'ship-1',
      kind: 'ship',
      branch: 'feat/x',
      worktree: '/src/app',
      status: 'running',
      steps: [
        { name: 'execute', status: 'completed', detail: { kind: 'waves', waves: [] } },
        { name: 'commit', status: 'completed' },
        { name: 'review', status: 'in_progress', detail: { kind: 'dimensions', dimensions: [] } },
        { name: 'pr', status: 'pending' },
      ],
      issues: [],
      sessionId: '',
    },
    extra
  );
}

// An open wait: asked 4m 12s before NOW_WAIT.
const ATTENTION = {
  kind: 'question',
  askedAt: '2026-10-08T14:00:00Z',
  header: 'Guardrail',
  text: 'Approve the splice_test.go change?',
};

// 4m 12s after ATTENTION.askedAt, in ms.
const NOW_WAIT = Date.parse('2026-10-08T14:04:12Z');

describe('render el', () => {
  test('sets the class and puts text through textContent', () => {
    const node = render.el(fakeDoc(), 'span', 'pipe-kind', 'ship');
    assert.equal(node.tagName, 'span');
    assert.equal(node.className, 'pipe-kind');
    assert.equal(node.textContent, 'ship');
  });

  test('turns a number into text and leaves null text empty', () => {
    assert.equal(render.el(fakeDoc(), 'span', '', 3).textContent, '3');
    assert.equal(render.el(fakeDoc(), 'span', '', null).textContent, '');
  });
});

describe('render filterChips', () => {
  const chips = [
    { root: '/a', name: 'a', count: 2, hasFail: false },
    { root: '/b', name: 'b', count: 1, hasFail: true },
  ];

  test('All first, then one button for each repo, with data-root and type button', () => {
    const out = render.filterChips(fakeDoc(), view, chips, new Set());
    assert.deepEqual(out.map((b) => b.attrs['data-root']), ['', '/a', '/b']);
    for (const b of out) {
      assert.equal(b.tagName, 'button');
      assert.equal(b.attrs.type, 'button');
      assert.equal(b.className, 'chip');
    }
    assert.equal(textOf(out[0]), 'All3');
    assert.equal(textOf(out[1]), 'a2');
  });

  test('an empty scope presses only All', () => {
    const out = render.filterChips(fakeDoc(), view, chips, new Set());
    assert.deepEqual(out.map((b) => b.attrs['aria-pressed']), ['true', 'false', 'false']);
  });

  test('a scope presses its repos and releases All', () => {
    const out = render.filterChips(fakeDoc(), view, chips, new Set(['/b']));
    assert.deepEqual(out.map((b) => b.attrs['aria-pressed']), ['false', 'false', 'true']);
  });

  test('a repo with a failed run has a red count', () => {
    const out = render.filterChips(fakeDoc(), view, chips, new Set());
    assert.equal(oneByClass(out[1], 'chip-n').className, 'chip-n');
    assert.equal(oneByClass(out[2], 'chip-n').className, 'chip-n has-fail');
    assert.equal(oneByClass(out[0], 'chip-n').className, 'chip-n');
    assert.match(out[2].attrs['aria-label'], /has a failed run/);
  });
});

describe('render thread filter chip', () => {
  const chips = [{ root: '/a', name: 'a', count: 1, hasFail: false }];

  test('no chip without a thread', () => {
    assert.equal(render.filterChips(fakeDoc(), view, chips, new Set(), null).length, 2);
    assert.equal(render.filterChips(fakeDoc(), view, chips, new Set()).length, 2);
  });

  test('a thread adds span.thread-filter with the first 8 characters and a clear button', () => {
    const out = render.filterChips(fakeDoc(), view, chips, new Set(), '7da2a17d-7244');
    assert.equal(out.length, 3);
    const chip = out[2];
    assert.equal(chip.className, 'thread-filter');
    assert.equal(oneByClass(chip, 'thread-label').textContent, 'Thread 7da2a17d');
    assert.match(chip.attrs.title, /7da2a17d-7244/);
    const clear = oneByClass(chip, 'thread-clear');
    assert.equal(clear.tagName, 'button');
    assert.equal(clear.attrs.type, 'button');
    assert.equal('data-thread-clear' in clear.attrs, true);
  });

  test('emptyState no-thread-run says No run of this thread yet.', () => {
    const line = render.emptyState(fakeDoc(), 'no-thread-run');
    assert.equal(line.textContent, 'No run of this thread yet.');
    assert.equal(line.attrs['data-empty'], 'no-thread-run');
  });
});

describe('render blockHead', () => {
  test('a pipeline with t3ThreadId shows span.pipe-thread with 8 characters and the full id in title', () => {
    const head = render.blockHead(fakeDoc(), view, REPO, pipeline({ t3ThreadId: '7da2a17d-7244' }), false, 0);
    const span = oneByClass(head, 'pipe-thread');
    assert.equal(span.tagName, 'span');
    assert.equal(span.textContent, '7da2a17d');
    assert.equal(span.attrs.title, '7da2a17d-7244');
  });

  test('a pipeline with no t3ThreadId shows no span.pipe-thread', () => {
    const head = render.blockHead(fakeDoc(), view, REPO, pipeline(), false, 0);
    assert.equal(byClass(head, 'pipe-thread').length, 0);
  });

  test('lamp, kind label, branch, repo, status word and the details toggle', () => {
    const head = render.blockHead(fakeDoc(), view, REPO, pipeline({ kind: 'execute' }), false, 3);
    assert.equal(head.tagName, 'header');
    assert.equal(oneByClass(head, 'lamp').className, 'lamp running');
    assert.equal(oneByClass(head, 'lamp').attrs['aria-hidden'], 'true');
    assert.equal(oneByClass(head, 'pipe-kind').textContent, 'exec');
    assert.equal(oneByClass(head, 'pipe-branch').textContent, 'feat/x');
    assert.equal(oneByClass(head, 'pipe-repo').textContent, 'app');
    const status = oneByClass(head, 'pipe-status');
    assert.equal(status.className, 'pipe-status running');
    assert.equal(status.textContent, 'running');
    assert.match(textOf(head), /running/);
    const fold = oneByClass(head, 'fold-btn');
    assert.equal(fold.tagName, 'button');
    assert.equal(fold.attrs['aria-expanded'], 'true');
    assert.equal(textOf(fold), '▸details3');
  });

  test('a collapsed block has aria-expanded false', () => {
    const head = render.blockHead(fakeDoc(), view, REPO, pipeline(), true, 0);
    assert.equal(oneByClass(head, 'fold-btn').attrs['aria-expanded'], 'false');
  });

  test('no issue chip without issues', () => {
    const head = render.blockHead(fakeDoc(), view, REPO, pipeline(), false, 0);
    assert.equal(byClass(head, 'issue-chip').length, 0);
  });

  test('an issue chip with issues', () => {
    const one = render.blockHead(fakeDoc(), view, REPO, pipeline({ issues: [{ text: 'a' }] }), false, 1);
    assert.equal(oneByClass(one, 'issue-chip').textContent, '1 issue');
    const two = render.blockHead(fakeDoc(), view, REPO, pipeline({ issues: [{ text: 'a' }, { text: 'b' }] }), false, 1);
    assert.equal(oneByClass(two, 'issue-chip').textContent, '2 issues');
  });

  test('the branch title names a linked worktree', () => {
    const main = render.blockHead(fakeDoc(), view, REPO, pipeline(), false, 0);
    assert.equal(oneByClass(main, 'pipe-branch').attrs.title, 'feat/x');
    const linked = render.blockHead(fakeDoc(), view, REPO, pipeline({ worktree: '/wt/app-feat-x' }), false, 0);
    assert.equal(oneByClass(linked, 'pipe-branch').attrs.title, 'feat/x · worktree app-feat-x');
  });

  test('a pipeline with an attention has the class waiting on its lamp', () => {
    const head = render.blockHead(fakeDoc(), view, REPO, pipeline({ attention: ATTENTION }), false, 0);
    assert.equal(oneByClass(head, 'lamp').className, 'lamp running waiting');
    assert.equal(oneByClass(head, 'lamp').attrs['aria-hidden'], 'true');
    assert.equal(oneByClass(head, 'pipe-status').className, 'pipe-status running');
  });

  test('a pipeline without an attention has no waiting class on its lamp', () => {
    const head = render.blockHead(fakeDoc(), view, REPO, pipeline(), false, 0);
    assert.equal(oneByClass(head, 'lamp').className, 'lamp running');
    assert.equal(byClass(head, 'waiting').length, 0);
  });

  test('markup in a branch name stays text: <b>x</b>', () => {
    const head = render.blockHead(fakeDoc(), view, REPO, pipeline({ branch: '<b>x</b>' }), false, 0);
    const branch = oneByClass(head, 'pipe-branch');
    assert.equal(branch.textContent, '<b>x</b>');
    assert.equal(branch.children.length, 0);
    assert.equal(branch.attrs.title, '<b>x</b>');
  });
});

describe('render blockHead total time', () => {
  const STARTED = '2026-10-08T14:00:00Z'; // NOW_WAIT is 4m 12s after this
  const head = (extra, now = NOW_WAIT) =>
    render.blockHead(fakeDoc(), view, REPO, pipeline(Object.assign({ startedAt: STARTED }, extra)), false, 0, now);

  test('a running pipeline gets a live chip with a lamp, as the next sibling of the branch', () => {
    const h = head({ status: 'running' });
    const chip = oneByClass(h, 'pipe-dur');
    assert.equal(chip.className, 'pipe-dur live');
    assert.equal(chip.attrs.title, 'Time since the ship run started (no linked plan)');
    assert.equal(h.children[h.children.indexOf(oneByClass(h, 'pipe-branch')) + 1], chip);
    assert.equal(h.children.indexOf(chip) + 1, h.children.indexOf(oneByClass(h, 'pipe-side')));
    assert.deepEqual(chip.children.map((c) => c.className), ['lamp running', 'dur-label', 'dur-live']);
    assert.equal(chip.children[0].attrs['aria-hidden'], 'true');
    assert.equal(textOf(chip), 'total4m 12s');
  });

  test('the value span of a running chip carries data-since for the timer', () => {
    const value = oneByClass(head({ status: 'running' }), 'dur-live');
    assert.equal(value.attrs['data-since'], STARTED);
    assert.equal(value.textContent, '4m 12s');
  });

  test('now can be a Date', () => {
    assert.equal(oneByClass(head({ status: 'running' }, new Date(NOW_WAIT)), 'dur-live').textContent, '4m 12s');
  });

  test('a completed pipeline stops at completedAt: plain chip, no lamp, no timer', () => {
    const h = head({ status: 'completed', completedAt: '2026-10-08T14:12:30Z' }, NOW_WAIT + 3600000);
    const chip = oneByClass(h, 'pipe-dur');
    assert.equal(chip.className, 'pipe-dur');
    assert.equal(chip.attrs.title, 'Total time of the ship run (no linked plan)');
    assert.deepEqual(chip.children.map((c) => c.className), ['dur-label', '']);
    assert.equal(textOf(chip), 'total12m 30s');
    assert.equal(byClass(h, 'dur-live').length, 0);
    assert.equal(byClass(h, 'lamp').length, 1);
    assert.equal(chip.children[1].attrs['data-since'], undefined);
  });

  test('a stalled or failed pipeline stops at updatedAt: plain chip', () => {
    for (const status of ['stalled', 'failed']) {
      const h = head({ status, updatedAt: '2026-10-08T14:02:05Z' }, NOW_WAIT + 3600000);
      const chip = oneByClass(h, 'pipe-dur');
      assert.equal(chip.className, 'pipe-dur', status);
      assert.equal(textOf(chip), 'total2m 5s', status);
      assert.equal(byClass(h, 'dur-live').length, 0, status);
      assert.equal(byClass(h, 'lamp').length, 1, status);
    }
  });

  test('only a running pipeline gets the live class', () => {
    for (const status of ['completed', 'failed', 'stalled']) {
      const h = head({ status, completedAt: '2026-10-08T14:12:30Z', updatedAt: '2026-10-08T14:12:30Z' });
      assert.ok(!classesOf(oneByClass(h, 'pipe-dur')).includes('live'), status);
    }
    assert.ok(classesOf(oneByClass(head({ status: 'running' }), 'pipe-dur')).includes('live'));
  });

  test('a running pipeline that has completedAt stops there: plain chip', () => {
    const h = head({ status: 'running', completedAt: '2026-10-08T14:01:00Z' });
    assert.equal(oneByClass(h, 'pipe-dur').className, 'pipe-dur');
    assert.equal(textOf(oneByClass(h, 'pipe-dur')), 'total1m 0s');
    assert.equal(byClass(h, 'dur-live').length, 0);
  });

  test('a bad or absent startedAt gives no chip', () => {
    for (const startedAt of [undefined, null, '', 'not a time']) {
      for (const status of ['running', 'completed', 'failed']) {
        const h = head({ status, startedAt, completedAt: '2026-10-08T14:12:30Z', updatedAt: '2026-10-08T14:12:30Z' });
        assert.equal(byClass(h, 'pipe-dur').length, 0, `${status} startedAt ${JSON.stringify(startedAt)}`);
      }
    }
  });

  test('a running pipeline with no now gives no chip, and a stalled one with no updatedAt gives none', () => {
    const noNow = render.blockHead(fakeDoc(), view, REPO, pipeline({ status: 'running', startedAt: STARTED }), false, 0);
    assert.equal(byClass(noNow, 'pipe-dur').length, 0);
    assert.equal(byClass(head({ status: 'stalled', updatedAt: undefined }), 'pipe-dur').length, 0);
  });

  test('a clock that runs behind the start gives 0s, not a negative time', () => {
    assert.equal(oneByClass(head({ status: 'running' }, Date.parse(STARTED) - 60000), 'dur-live').textContent, '0s');
  });

  test('a pipeline with no startedAt keeps the old head: lamp, kind, branch, side', () => {
    const h = render.blockHead(fakeDoc(), view, REPO, pipeline(), false, 0, NOW_WAIT);
    assert.deepEqual(h.children.map((c) => c.className), ['lamp running', 'pipe-kind', 'pipe-branch', 'pipe-side']);
  });
});

describe('render durationTitle', () => {
  // One case for each cell of the durationTitle truth table.
  const cases = [
    ['ship', true, true, 'Time since the plan started'],
    ['ship', true, false, 'Time from the plan start to the ship end'],
    ['ship', false, true, 'Time since the ship run started (no linked plan)'],
    ['ship', false, false, 'Total time of the ship run (no linked plan)'],
    ['execute', false, true, 'Time since the pipeline started'],
    ['execute', false, false, 'Total time of the pipeline'],
  ];
  for (const [kind, fromPlan, running, want] of cases) {
    test(`durationTitle(${kind}, fromPlan ${fromPlan}, running ${running}) is "${want}"`, () => {
      assert.equal(render.durationTitle(kind, fromPlan, running), want);
    });
  }
});

describe('render blockHead total time from the plan start', () => {
  const STARTED = '2026-10-08T14:00:00Z'; // the ship start
  const PLAN_STARTED = '2026-10-08T12:20:00Z'; // 1h 40m before the ship start
  const DONE = '2026-10-08T15:00:00Z'; // 1h after the ship start, 2h 40m after the plan start
  const head = (extra, now = NOW_WAIT) =>
    render.blockHead(fakeDoc(), view, REPO, pipeline(Object.assign({ startedAt: STARTED }, extra)), false, 0, now);

  // now → after row: ship total chip, linked plan.
  test('a ship pipeline with planStartedAt counts from the plan start', () => {
    const chip = oneByClass(head({ status: 'completed', completedAt: DONE, planStartedAt: PLAN_STARTED }), 'pipe-dur');
    assert.equal(textOf(chip), 'total2h 40m');
    assert.equal(chip.attrs.title, 'Time from the plan start to the ship end');
  });

  // now → after row: ship total chip, no linked plan.
  test('a ship pipeline with no planStartedAt names the missing link', () => {
    const chip = oneByClass(head({ status: 'completed', completedAt: DONE }), 'pipe-dur');
    assert.equal(textOf(chip), 'total1h 00m');
    assert.equal(chip.attrs.title, 'Total time of the ship run (no linked plan)');
  });

  // now → after row: running ship chip, linked plan.
  test('a running ship pipeline with planStartedAt counts up from the plan start', () => {
    const h = head({ status: 'running', planStartedAt: PLAN_STARTED }, Date.parse(DONE));
    const chip = oneByClass(h, 'pipe-dur');
    assert.equal(chip.attrs.title, 'Time since the plan started');
    const value = oneByClass(h, 'dur-live');
    assert.equal(value.attrs['data-since'], PLAN_STARTED);
    assert.equal(value.textContent, '2h 40m');
  });

  // now → after row: running ship chip, no linked plan.
  test('a running ship pipeline with no planStartedAt counts up from the ship start', () => {
    const h = head({ status: 'running' });
    assert.equal(oneByClass(h, 'pipe-dur').attrs.title, 'Time since the ship run started (no linked plan)');
    assert.equal(oneByClass(h, 'dur-live').attrs['data-since'], STARTED);
  });

  test('a pipeline of kind execute keeps the pipeline titles', () => {
    const running = head({ kind: 'execute', status: 'running', planStartedAt: PLAN_STARTED });
    assert.equal(oneByClass(running, 'pipe-dur').attrs.title, 'Time since the pipeline started');
    assert.equal(oneByClass(running, 'dur-live').attrs['data-since'], STARTED);
    const done = head({ kind: 'execute', status: 'completed', completedAt: DONE, planStartedAt: PLAN_STARTED });
    assert.equal(oneByClass(done, 'pipe-dur').attrs.title, 'Total time of the pipeline');
    assert.equal(textOf(oneByClass(done, 'pipe-dur')), 'total1h 00m');
  });
});

describe('render stationTrack', () => {
  test('a station with a section is a button with aria-label "name, status"', () => {
    const track = render.stationTrack(fakeDoc(), view, pipeline(), 2);
    const stations = byClass(track, 'station');
    assert.equal(stations.length, 4);
    const exec = stations[0];
    assert.equal(exec.tagName, 'button');
    assert.equal(exec.attrs.type, 'button');
    assert.equal(exec.attrs['aria-label'], 'execute, completed');
    assert.equal(exec.attrs['data-station'], '0');
    assert.equal(exec.attrs['data-section'], 'execute');
    assert.equal(stations[2].attrs['aria-label'], 'review, in progress');
  });

  test('a station with no section is not a button and has no click target', () => {
    const track = render.stationTrack(fakeDoc(), view, pipeline(), 0);
    const commit = byClass(track, 'station')[1];
    assert.equal(commit.tagName, 'div');
    assert.equal(commit.attrs['data-station'], undefined);
    assert.equal(commit.attrs.type, undefined);
    assert.ok(!classesOf(commit).includes('has-section'));
    assert.equal(oneByClass(commit, 'sr-only').textContent, ', completed');
  });

  test('marks the selected station, lit wires, glyphs, and the current label', () => {
    const track = render.stationTrack(fakeDoc(), view, pipeline(), 2);
    const stations = byClass(track, 'station');
    assert.deepEqual(stations.map((s) => classesOf(s).includes('selected')), [false, false, true, false]);
    assert.deepEqual(stations.map((s) => oneByClass(s, 'wire').className), ['wire', 'wire lit', 'wire lit', 'wire']);
    assert.equal(oneByClass(stations[2], 'glyph').className, 'glyph in_progress');
    assert.equal(oneByClass(stations[2], 'glyph').textContent, view.stepGlyph('in_progress').glyph);
    assert.equal(oneByClass(stations[2], 'label').className, 'label current');
    assert.equal(oneByClass(stations[0], 'label').textContent, view.stationLabel('execute'));
  });

  test('with an attention the current station shows the waiting glyph and the rest keep their glyphs', () => {
    const track = render.stationTrack(fakeDoc(), view, pipeline({ attention: ATTENTION }), 2);
    const glyphs = byClass(track, 'glyph');
    assert.deepEqual(glyphs.map((g) => g.className), ['glyph completed', 'glyph completed', 'glyph in_progress', 'glyph pending']);
    assert.deepEqual(glyphs.map((g) => g.textContent), [
      view.stepGlyph('completed').glyph,
      view.stepGlyph('completed').glyph,
      '◈',
      view.stepGlyph('pending').glyph,
    ]);
  });

  test('without an attention the current station keeps the in_progress glyph', () => {
    const track = render.stationTrack(fakeDoc(), view, pipeline(), 2);
    const current = byClass(track, 'glyph').filter((g) => classesOf(g).includes('in_progress'));
    assert.deepEqual(current.map((g) => g.textContent), [view.stepGlyph('in_progress').glyph]);
    assert.ok(!textOf(track).includes('◈'));
  });
});

describe('render stationTrack step time', () => {
  const T = (s) => `2026-10-08T14:${s}Z`; // T('00:00') is 4m 12s before NOW_WAIT
  const stepsOf = (steps) => render.stationTrack(fakeDoc(), view, pipeline({ steps }), 0, NOW_WAIT);
  const durs = (track) => byClass(track, 'station').map((s) => byClass(s, 'dur'));

  test('the current step counts up to now: span.dur.current.dur-live with data-since, right after the label', () => {
    const track = stepsOf([{ name: 'review', status: 'in_progress', startedAt: T('02:00') }]);
    const station = byClass(track, 'station')[0];
    const dur = oneByClass(station, 'dur');
    assert.equal(dur.className, 'dur current dur-live');
    assert.equal(dur.textContent, '2m 12s');
    assert.equal(dur.attrs['data-since'], T('02:00'));
    assert.equal(dur.attrs.title, 'Time since the step started');
    assert.equal(station.children[station.children.indexOf(oneByClass(station, 'label')) + 1], dur);
  });

  test('a completed step with both times shows the duration: plain span.dur, no timer', () => {
    const track = stepsOf([{ name: 'execute', status: 'completed', startedAt: T('00:00'), completedAt: T('01:30') }]);
    const dur = oneByClass(track, 'dur');
    assert.equal(dur.className, 'dur');
    assert.equal(dur.textContent, '1m 30s');
    assert.equal(dur.attrs['data-since'], undefined);
    assert.equal(dur.attrs.title, 'Time the step took');
    assert.equal(byClass(track, 'dur-live').length, 0);
  });

  test('a failed step with both times shows the duration', () => {
    const track = stepsOf([{ name: 'review', status: 'failed', startedAt: T('00:00'), completedAt: T('00:45') }]);
    const dur = oneByClass(track, 'dur');
    assert.equal(dur.className, 'dur');
    assert.equal(dur.textContent, '45s');
  });

  test('a failed or completed step with no completedAt has no time', () => {
    for (const status of ['failed', 'completed']) {
      const track = stepsOf([{ name: 'review', status, startedAt: T('00:00') }]);
      assert.equal(byClass(track, 'dur').length, 0, status);
    }
  });

  test('a pending or skipped step has no time, even with times set', () => {
    for (const status of ['pending', 'skipped']) {
      const track = stepsOf([{ name: 'pr', status, startedAt: T('00:00'), completedAt: T('01:00') }]);
      assert.equal(byClass(track, 'dur').length, 0, status);
    }
  });

  test('a bad or absent startedAt gives no time for a current, completed, or failed step', () => {
    for (const startedAt of [undefined, null, '', 'not a time']) {
      for (const status of ['in_progress', 'completed', 'failed']) {
        const track = stepsOf([{ name: 'review', status, startedAt, completedAt: T('01:00') }]);
        assert.equal(byClass(track, 'dur').length, 0, `${status} startedAt ${JSON.stringify(startedAt)}`);
      }
    }
  });

  test('a step with no snapshot times draws no span.dur', () => {
    assert.deepEqual(durs(render.stationTrack(fakeDoc(), view, pipeline(), 2, NOW_WAIT)), [[], [], [], []]);
  });

  test('with no now, the current step has no time', () => {
    const track = render.stationTrack(fakeDoc(), view, pipeline({ steps: [{ name: 'review', status: 'in_progress', startedAt: T('02:00') }] }), 0);
    assert.equal(byClass(track, 'dur').length, 0);
  });

  test('each station holds its own time', () => {
    const track = stepsOf([
      { name: 'execute', status: 'completed', startedAt: T('00:00'), completedAt: T('01:30') },
      { name: 'commit', status: 'completed' },
      { name: 'review', status: 'in_progress', startedAt: T('02:00') },
      { name: 'pr', status: 'pending' },
    ]);
    assert.deepEqual(durs(track).map((d) => d.map((n) => n.textContent)), [['1m 30s'], [], ['2m 12s'], []]);
  });

  test('a clock that runs behind the start gives 0s, not a negative time', () => {
    const track = render.stationTrack(fakeDoc(), view, pipeline({ steps: [{ name: 'review', status: 'in_progress', startedAt: T('10:00') }] }), 0, NOW_WAIT);
    assert.equal(oneByClass(track, 'dur').textContent, '0s');
  });

  // now → after row: plan station.
  test('the plan station with both times shows a time box with the step title', () => {
    const track = stepsOf([{ name: 'plan', status: 'completed', startedAt: '2026-10-08T11:00:00Z', completedAt: '2026-10-08T12:20:00Z' }]);
    const dur = oneByClass(byClass(track, 'station')[0], 'dur');
    assert.equal(dur.textContent, '1h 20m');
    assert.equal(dur.attrs.title, 'Time the step took');
    assert.equal(dur.attrs['data-since'], undefined);
  });

  test('the plan station with one time or none shows no time box', () => {
    for (const times of [{ startedAt: '2026-10-08T11:00:00Z' }, { completedAt: '2026-10-08T12:20:00Z' }, {}]) {
      const track = stepsOf([Object.assign({ name: 'plan', status: 'completed' }, times)]);
      assert.equal(byClass(track, 'dur').length, 0, JSON.stringify(times));
    }
  });
});

describe('render pipelineBlock', () => {
  test('passes now to the head chip and to the current step, so both count up to the same moment', () => {
    const p = pipeline({
      startedAt: '2026-10-08T14:00:00Z',
      steps: [
        { name: 'execute', status: 'completed', startedAt: '2026-10-08T14:00:00Z', completedAt: '2026-10-08T14:01:30Z' },
        { name: 'review', status: 'in_progress', startedAt: '2026-10-08T14:02:00Z' },
      ],
    });
    const block = render.pipelineBlock(fakeDoc(), view, REPO, p, { collapsed: false, selected: 0, now: NOW_WAIT });
    assert.deepEqual(byClass(block, 'dur-live').map((n) => n.textContent), ['4m 12s', '2m 12s']);
    assert.equal(textOf(oneByClass(block, 'pipe-dur')), 'total4m 12s');
    assert.deepEqual(byClass(block, 'dur').map((n) => n.textContent), ['1m 30s', '2m 12s']);
  });

  test('an article with data-key, the head, the track, and one tile for each step with a section', () => {
    const p = pipeline();
    const block = render.pipelineBlock(fakeDoc(), view, REPO, p, { collapsed: false, selected: 0 });
    assert.equal(block.tagName, 'article');
    assert.equal(block.className, 'pipe-block');
    assert.equal(block.attrs['data-key'], view.pipelineKey(REPO, p));
    assert.equal(block.attrs['data-id'], 'ship-1');
    oneByClass(block, 'pipe-head');
    oneByClass(block, 'track');
    const tiles = oneByClass(block, 'step-detail').children;
    assert.deepEqual(tiles.map((t) => t.attrs['data-section']), ['execute', 'review']);
    assert.ok(classesOf(byClass(block, 'station')[0]).includes('selected'));
  });

  test('a collapsed block has the collapsed class', () => {
    const block = render.pipelineBlock(fakeDoc(), view, REPO, pipeline(), { collapsed: true, selected: 0 });
    assert.equal(block.className, 'pipe-block collapsed');
    assert.equal(oneByClass(block, 'fold-btn').attrs['aria-expanded'], 'false');
  });

  test('the details count is the tile count, session included', () => {
    const repo = Object.assign({}, REPO, { sessions: [{ id: 's1', branch: 'feat/x', lastSeen: '2026-01-01T00:00:00Z' }] });
    const p = pipeline({ issues: [{ text: 'a' }] });
    const block = render.pipelineBlock(fakeDoc(), view, repo, p, { collapsed: false, selected: 0 });
    assert.equal(oneByClass(block, 'fold-count').textContent, String(view.tileCount(p, repo.sessions[0])));
    assert.equal(oneByClass(block, 'fold-count').textContent, '4');
  });

  test('with no selected index the default station is marked', () => {
    const p = pipeline();
    const block = render.pipelineBlock(fakeDoc(), view, REPO, p, { collapsed: false });
    const marked = byClass(block, 'station').map((s) => classesOf(s).includes('selected'));
    assert.equal(marked.indexOf(true), view.defaultStationIndex(p.steps));
  });

  test('without an attention the block has no attn class and no banner', () => {
    const block = render.pipelineBlock(fakeDoc(), view, REPO, pipeline(), { collapsed: false, selected: 0, now: NOW_WAIT });
    assert.equal(block.className, 'pipe-block');
    assert.equal(byClass(block, 'attn-bar').length, 0);
    assert.equal(byClass(block, 'attn-text').length, 0);
    assert.equal(byClass(block, 'waiting').length, 0);
  });

  test('with an attention the block has the attn class, the banner first, the waiting lamp, and the waiting glyph', () => {
    const block = render.pipelineBlock(fakeDoc(), view, REPO, pipeline({ attention: ATTENTION }), {
      collapsed: false,
      selected: 0,
      now: NOW_WAIT,
    });
    assert.equal(block.className, 'pipe-block attn');
    assert.deepEqual(block.children.map((c) => c.className), ['attn-bar', 'attn-text', 'pipe-head', 'track-panel']);
    assert.equal(textOf(block.children[0]), '◈ WAITING ON YOU · 4m 12s');
    assert.equal(textOf(block.children[1]), 'Guardrail: "Approve the splice_test.go change?"');
    assert.equal(oneByClass(block, 'waiting').className, 'lamp running waiting');
    assert.equal(byClass(block, 'glyph').filter((g) => g.textContent === '◈').length, 1);
  });

  test('a collapsed block with an attention keeps the banner and has both classes', () => {
    const block = render.pipelineBlock(fakeDoc(), view, REPO, pipeline({ attention: ATTENTION }), {
      collapsed: true,
      selected: 0,
      now: NOW_WAIT,
    });
    assert.equal(block.className, 'pipe-block collapsed attn');
    assert.equal(block.children[0].className, 'attn-bar');
  });

  test('now can be a Date', () => {
    const block = render.pipelineBlock(fakeDoc(), view, REPO, pipeline({ attention: ATTENTION }), {
      collapsed: false,
      now: new Date(NOW_WAIT),
    });
    assert.equal(oneByClass(block, 'attn-elapsed').textContent, '4m 12s');
  });

  test('a pipeline with a wait keeps the repo name in the right group and has no Dismiss button', () => {
    const attention = { kind: 'question', askedAt: '2026-10-08T10:00:00Z', header: 'Q', text: 't' };
    const block = render.pipelineBlock(fakeDoc(), view, REPO, pipeline({ attention }), { collapsed: false, selected: 0, now: NOW_WAIT });
    const head = oneByClass(block, 'pipe-head');
    assert.equal(byClass(oneByClass(head, 'pipe-side'), 'pipe-repo').length, 1);
    assert.equal(byClass(oneByClass(block, 'attn-bar'), 'wait-dismiss').length, 0);
  });
});

describe('render elapsedText', () => {
  const ASKED = '2026-10-08T14:00:00Z';
  const ASKED_MS = Date.parse(ASKED);

  test('seconds, then minutes with seconds, then hours with minutes', () => {
    assert.equal(render.elapsedText(view, ASKED, ASKED_MS + 26000), '26s');
    assert.equal(render.elapsedText(view, ASKED, ASKED_MS + 252000), '4m 12s');
    assert.equal(render.elapsedText(view, ASKED, ASKED_MS + 3780000), '1h 03m');
  });

  test('now can be a Date', () => {
    assert.equal(render.elapsedText(view, ASKED, new Date(ASKED_MS + 252000)), '4m 12s');
  });

  test('a time in the future gives 0s, not a negative time', () => {
    assert.equal(render.elapsedText(view, ASKED, ASKED_MS - 5000), '0s');
  });

  test('a bad or missing timestamp gives an empty string', () => {
    assert.equal(render.elapsedText(view, 'bad', ASKED_MS), '');
    assert.equal(render.elapsedText(view, '', ASKED_MS), '');
    assert.equal(render.elapsedText(view, undefined, ASKED_MS), '');
  });
});

describe('render attentionRows', () => {
  test('the bar holds the glyph, the label, and the elapsed span with data-asked', () => {
    const [bar] = render.attentionRows(fakeDoc(), view, ATTENTION, NOW_WAIT);
    assert.equal(bar.tagName, 'div');
    assert.equal(bar.className, 'attn-bar');
    assert.equal(textOf(bar), '◈ WAITING ON YOU · 4m 12s');
    const glyph = oneByClass(bar, 'attn-glyph');
    assert.equal(glyph.textContent, '◈');
    assert.equal(glyph.attrs['aria-hidden'], 'true');
    const elapsed = oneByClass(bar, 'attn-elapsed');
    assert.equal(elapsed.attrs['data-asked'], '2026-10-08T14:00:00Z');
    assert.equal(elapsed.attrs['aria-live'], 'off');
    assert.equal(elapsed.textContent, '4m 12s');
  });

  test('the text line is header, colon, and the quoted text', () => {
    const rows = render.attentionRows(fakeDoc(), view, ATTENTION, NOW_WAIT);
    assert.equal(rows.length, 2);
    assert.equal(rows[1].className, 'attn-text');
    assert.equal(rows[1].textContent, 'Guardrail: "Approve the splice_test.go change?"');
  });

  test('a header with no text gives the header alone', () => {
    const rows = render.attentionRows(fakeDoc(), view, { askedAt: ATTENTION.askedAt, header: 'Permission' }, NOW_WAIT);
    assert.equal(rows[1].textContent, 'Permission');
  });

  test('a text with no header gives the quoted text alone', () => {
    const rows = render.attentionRows(fakeDoc(), view, { askedAt: ATTENTION.askedAt, text: 'Run it?' }, NOW_WAIT);
    assert.equal(rows[1].textContent, '"Run it?"');
  });

  test('no header and no text gives no text line', () => {
    const rows = render.attentionRows(fakeDoc(), view, { askedAt: ATTENTION.askedAt }, NOW_WAIT);
    assert.equal(rows[0].className, 'attn-bar');
    assert.equal(rows[1], null);
  });

  test('no askedAt gives an empty data-asked and an empty elapsed text', () => {
    const [bar] = render.attentionRows(fakeDoc(), view, { header: 'Permission' }, NOW_WAIT);
    const elapsed = oneByClass(bar, 'attn-elapsed');
    assert.equal(elapsed.attrs['data-asked'], '');
    assert.equal(elapsed.textContent, '');
  });

  test('markup in the header and the text stays text: <b>x</b>', () => {
    const rows = render.attentionRows(fakeDoc(), view, { askedAt: ATTENTION.askedAt, header: '<i>h</i>', text: '<b>x</b>' }, NOW_WAIT);
    assert.equal(rows[1].textContent, '<i>h</i>: "<b>x</b>"');
    assert.equal(rows[1].children.length, 0);
  });
});

describe('render loneWaitCard', () => {
  const LONE_REPO = { root: '/src/payments', name: 'payments-service' };
  const QUESTION = {
    kind: 'question',
    sessionId: 'sess-1',
    toolUseId: 'toolu_01',
    branch: 'main',
    header: 'Next step',
    text: 'Which retry strategy?',
    askedAt: '2026-10-08T14:00:00Z',
  };
  const PERMISSION = {
    kind: 'permission',
    sessionId: 'sess-2',
    toolUseId: '',
    branch: 'fix/refund-rounding',
    header: 'Permission',
    text: 'Claude needs your permission to use Bash',
    askedAt: '2026-10-08T14:00:00Z',
  };
  const draw = (wait, now) => render.loneWaitCard(fakeDoc(), view, LONE_REPO, wait, now === undefined ? NOW_WAIT : now);

  test('the card is an article with the classes of a waiting block and data-lone-wait set to sessionId|toolUseId', () => {
    const card = draw(QUESTION);
    assert.equal(card.tagName, 'article');
    assert.deepEqual(classesOf(card), ['pipe-block', 'attn', 'lone-wait']);
    assert.equal(card.attrs['data-lone-wait'], 'sess-1|toolu_01');
  });

  test('a permission wait has an empty part after the pipe in data-lone-wait', () => {
    assert.equal(draw(PERMISSION).attrs['data-lone-wait'], 'sess-2|');
  });

  test('the banner comes first: the bar with the wait age and Dismiss, then the header and the quoted text', () => {
    const card = draw(QUESTION);
    assert.equal(card.children[0].className, 'attn-bar');
    assert.equal(textOf(card.children[0]), '◈ WAITING ON YOU · 4m 12sDismiss');
    assert.equal(card.children[1].className, 'attn-text');
    assert.equal(card.children[1].textContent, 'Next step: "Which retry strategy?"');
    assert.equal(card.children[2].tagName, 'header');
  });

  test('the age keeps the question time in data-asked, so the timer can refresh it', () => {
    const elapsed = oneByClass(draw(QUESTION), 'attn-elapsed');
    assert.equal(elapsed.attrs['data-asked'], '2026-10-08T14:00:00Z');
    assert.equal(elapsed.textContent, '4m 12s');
  });

  test('without a now argument the age counts to the current time', () => {
    const asked = new Date(Date.now() - 5 * 60000).toISOString();
    const card = render.loneWaitCard(fakeDoc(), view, LONE_REPO, Object.assign({}, QUESTION, { askedAt: asked }));
    assert.match(oneByClass(card, 'attn-elapsed').textContent, /^5m \d+s$/);
  });

  test('a bad askedAt gives an empty age and the card still draws', () => {
    const card = draw(Object.assign({}, QUESTION, { askedAt: 'bad' }));
    assert.equal(oneByClass(card, 'attn-elapsed').textContent, '');
    assert.equal(byClass(card, 'wait-dismiss').length, 1);
  });

  test('the head shows the lamp, the wait kind, the branch and the repo name', () => {
    const head = oneByClass(draw(PERMISSION), 'pipe-head');
    assert.equal(head.tagName, 'header');
    assert.deepEqual(classesOf(head.children[0]), ['lamp', 'running', 'waiting']);
    assert.equal(head.children[0].attrs['aria-hidden'], 'true');
    assert.equal(head.children[1].className, 'pipe-kind');
    assert.equal(head.children[1].textContent, 'permission');
    assert.equal(head.children[2].tagName, 'h2');
    assert.equal(head.children[2].className, 'pipe-branch');
    assert.equal(head.children[2].textContent, 'fix/refund-rounding');
    assert.equal(head.children[2].attrs.title, 'fix/refund-rounding');
    assert.equal(head.children.length, 4);
    assert.equal(head.children[3].className, 'pipe-repo near');
    assert.equal(head.children[3].textContent, 'payments-service');
    assert.equal(head.children[3].attrs.title, '/src/payments');
    assert.equal(byClass(head, 'wait-dismiss').length, 0);
  });

  test('the Dismiss button is the last child of the banner bar, after the wait age', () => {
    const bar = oneByClass(draw(PERMISSION), 'attn-bar');
    const last = bar.children[bar.children.length - 1];
    assert.equal(last.className, 'wait-dismiss');
    assert.equal(bar.children[bar.children.length - 2].className, 'attn-elapsed');
    assert.equal(last.attrs['data-wait-kind'], 'permission');
    assert.equal(last.attrs['data-repo'], '/src/payments');
  });

  test('a wait with no branch has no branch heading', () => {
    const card = draw(Object.assign({}, QUESTION, { branch: '' }));
    assert.equal(byClass(card, 'pipe-branch').length, 0);
    assert.equal(byClass(card, 'wait-dismiss').length, 1);
  });

  test('Dismiss is a button with data-wait-dismiss, data-wait-kind and data-repo', () => {
    const button = oneByClass(draw(QUESTION), 'wait-dismiss');
    assert.equal(button.tagName, 'button');
    assert.equal(button.textContent, 'Dismiss');
    assert.equal(button.attrs.type, 'button');
    assert.equal(button.attrs['data-wait-dismiss'], 'sess-1|toolu_01');
    assert.equal(button.attrs['data-wait-kind'], 'question');
    assert.equal(button.attrs['data-repo'], '/src/payments');
  });

  test('Dismiss of a permission wait has an empty toolUseId in its key and kind permission', () => {
    const button = oneByClass(draw(PERMISSION), 'wait-dismiss');
    assert.equal(button.attrs['data-wait-dismiss'], 'sess-2|');
    assert.equal(button.attrs['data-wait-kind'], 'permission');
  });

  test('the key of Dismiss splits back into the sessionId and the toolUseId of the request', () => {
    [QUESTION, PERMISSION].forEach((wait) => {
      const key = oneByClass(draw(wait), 'wait-dismiss').attrs['data-wait-dismiss'];
      const cut = key.indexOf('|');
      assert.equal(key.slice(0, cut), wait.sessionId);
      assert.equal(key.slice(cut + 1), wait.toolUseId);
    });
  });

  test('the card has one button, and no fold button, station track or Archive button', () => {
    const card = draw(QUESTION);
    assert.equal(findAll(card, (n) => n.tagName === 'button').length, 1);
    assert.equal(byClass(card, 'fold-btn').length, 0);
    assert.equal(byClass(card, 'track').length, 0);
    assert.equal(byClass(card, 'archive-btn').length, 0);
    assert.equal(card.attrs['data-key'], undefined);
  });

  test('markup in the branch, header and text stays text', () => {
    const card = draw(Object.assign({}, QUESTION, { branch: '<b>x</b>', header: '<i>h</i>', text: '<script>1</script>' }));
    assert.equal(card.children[1].textContent, '<i>h</i>: "<script>1</script>"');
    assert.equal(card.children[1].children.length, 0);
    assert.equal(oneByClass(card, 'pipe-branch').textContent, '<b>x</b>');
    assert.equal(oneByClass(card, 'pipe-branch').children.length, 0);
    findAll(card, () => true).forEach((n) => {
      ['innerHTML', 'outerHTML', 'insertAdjacentHTML'].forEach((sink) => {
        assert.equal(sink in n, false, `${n.tagName} has ${sink}`);
      });
    });
  });

  test('the source of loneWaitCard writes no HTML string', () => {
    const source = fs.readFileSync(path.join(__dirname, '../static/render.js'), 'utf8');
    const start = source.indexOf('function loneWaitCard(');
    assert.ok(start > 0, 'render.js has no loneWaitCard');
    const body = source.slice(start, source.indexOf('\n  }\n', start));
    for (const sink of ['innerHTML', 'outerHTML', 'insertAdjacentHTML', 'document.write', 'createContextualFragment']) {
      assert.ok(!body.includes(sink), `loneWaitCard uses ${sink}`);
    }
  });

  test('tickElapsed rewrites the age of the card from data-asked', () => {
    const card = draw(QUESTION);
    const tickDoc = {
      querySelectorAll(sel) { return sel === '.attn-elapsed' ? byClass(card, 'attn-elapsed') : []; },
    };
    // The fake nodes have no getAttribute; give them one for this check.
    byClass(card, 'attn-elapsed').forEach((n) => { n.getAttribute = (k) => n.attrs[k]; });
    render.tickElapsed(tickDoc, view, NOW_WAIT + 60000);
    assert.equal(oneByClass(card, 'attn-elapsed').textContent, '5m 12s');
  });
});

describe('render scopedTitle', () => {
  const BASE = 'SDLC dashboard';
  const waiting = { status: 'running', attention: ATTENTION };
  const repos = [
    { root: '/a', pipelines: [waiting, { status: 'running' }] },
    { root: '/b', pipelines: [{ status: 'running' }] },
    { root: '/c', pipelines: [waiting] },
  ];

  test('an empty scope counts the waiting runs of every repo', () => {
    assert.equal(render.scopedTitle(view, BASE, repos, new Set()), '(2) SDLC dashboard');
  });

  test('a missing scope counts every repo', () => {
    assert.equal(render.scopedTitle(view, BASE, repos, undefined), '(2) SDLC dashboard');
  });

  test('a scope that leaves out every waiting repo gives the base title', () => {
    assert.equal(render.scopedTitle(view, BASE, repos, new Set(['/b'])), 'SDLC dashboard');
  });

  test('a scope that holds one waiting repo counts only that repo', () => {
    assert.equal(render.scopedTitle(view, BASE, repos, new Set(['/a', '/b'])), '(1) SDLC dashboard');
    assert.equal(render.scopedTitle(view, BASE, repos, new Set(['/c'])), '(1) SDLC dashboard');
  });

  test('a scope that holds both waiting repos counts both', () => {
    assert.equal(render.scopedTitle(view, BASE, repos, new Set(['/a', '/c'])), '(2) SDLC dashboard');
  });

  test('no repo gives the base title', () => {
    assert.equal(render.scopedTitle(view, BASE, [], new Set(['/a'])), 'SDLC dashboard');
  });

  test('the lone waits of a repo outside the scope are not counted', () => {
    const lone = { kind: 'question', sessionId: 's1', toolUseId: 'toolu_1', askedAt: '2026-10-08T10:00:00Z' };
    const withLone = [
      { root: '/a', pipelines: [], loneWaits: [lone, lone] },
      { root: '/b', pipelines: [], loneWaits: [lone] },
    ];
    assert.equal(render.scopedTitle(view, BASE, withLone, new Set(['/a'])), '(2) SDLC dashboard');
    assert.equal(render.scopedTitle(view, BASE, withLone, new Set(['/b'])), '(1) SDLC dashboard');
    assert.equal(render.scopedTitle(view, BASE, withLone, new Set()), '(3) SDLC dashboard');
  });
});

// A fake wait-banner node: only getAttribute and textContent, the two members tickElapsed uses.
function fakeElapsedNode(askedAt, text) {
  return {
    textContent: text,
    getAttribute(name) {
      return name === 'data-asked' ? askedAt : null;
    },
  };
}

// A fake duration node: only getAttribute and textContent, the two members tickElapsed uses.
function fakeDurNode(since, text) {
  return {
    textContent: text,
    getAttribute(name) {
      return name === 'data-since' ? since : null;
    },
  };
}

// A fake document for tickElapsed: querySelectorAll gives nodes for '.attn-elapsed', durNodes for
// '.dur-live', and nothing for any other selector; queries records every selector asked.
function fakeElapsedDoc(nodes, durNodes = []) {
  const queries = [];
  return {
    queries,
    querySelectorAll(selector) {
      queries.push(selector);
      if (selector === '.attn-elapsed') return nodes;
      return selector === '.dur-live' ? durNodes : [];
    },
  };
}

describe('render tickElapsed', () => {
  const ASKED = '2026-10-08T14:00:00Z';
  const ASKED_MS = Date.parse(ASKED);

  test('a readable data-asked rewrites the text from now', () => {
    const node = fakeElapsedNode(ASKED, '0s');
    const doc = fakeElapsedDoc([node]);
    render.tickElapsed(doc, view, ASKED_MS + 252000);
    assert.equal(node.textContent, '4m 12s');
    assert.deepEqual(doc.queries, ['.attn-elapsed', '.dur-live']);
  });

  test('now can be a Date', () => {
    const node = fakeElapsedNode(ASKED, '0s');
    render.tickElapsed(fakeElapsedDoc([node]), view, new Date(ASKED_MS + 26000));
    assert.equal(node.textContent, '26s');
  });

  test('an unreadable data-asked keeps the old text', () => {
    for (const asked of ['not a time', '', null]) {
      const node = fakeElapsedNode(asked, '4m 12s');
      render.tickElapsed(fakeElapsedDoc([node]), view, ASKED_MS + 300000);
      assert.equal(node.textContent, '4m 12s', `data-asked ${JSON.stringify(asked)}`);
    }
  });

  test('every node is handled, and a bad node does not stop the next one', () => {
    const first = fakeElapsedNode(ASKED, '0s');
    const bad = fakeElapsedNode('not a time', 'kept');
    const second = fakeElapsedNode('2026-10-08T13:59:00Z', '0s');
    render.tickElapsed(fakeElapsedDoc([first, bad, second]), view, ASKED_MS + 26000);
    assert.equal(first.textContent, '26s');
    assert.equal(bad.textContent, 'kept');
    assert.equal(second.textContent, '1m 26s');
  });

  test('a page with no wait banner changes nothing', () => {
    const doc = fakeElapsedDoc([]);
    render.tickElapsed(doc, view, ASKED_MS);
    assert.deepEqual(doc.queries, ['.attn-elapsed', '.dur-live']);
  });

  test('a readable data-since rewrites the text of a .dur-live node from now', () => {
    const chip = fakeDurNode(ASKED, '0s');
    const step = fakeDurNode('2026-10-08T14:03:00Z', '0s');
    render.tickElapsed(fakeElapsedDoc([], [chip, step]), view, ASKED_MS + 252000);
    assert.equal(chip.textContent, '4m 12s');
    assert.equal(step.textContent, '1m 12s');
  });

  test('one pass rewrites the wait banner and the duration nodes together', () => {
    const banner = fakeElapsedNode(ASKED, '0s');
    const dur = fakeDurNode(ASKED, '0s');
    render.tickElapsed(fakeElapsedDoc([banner], [dur]), view, new Date(ASKED_MS + 26000));
    assert.equal(banner.textContent, '26s');
    assert.equal(dur.textContent, '26s');
  });

  test('an unreadable data-since keeps the old text, and the next node is still handled', () => {
    for (const since of ['not a time', '', null]) {
      const bad = fakeDurNode(since, '4m 12s');
      const good = fakeDurNode(ASKED, '0s');
      render.tickElapsed(fakeElapsedDoc([], [bad, good]), view, ASKED_MS + 26000);
      assert.equal(bad.textContent, '4m 12s', `data-since ${JSON.stringify(since)}`);
      assert.equal(good.textContent, '26s');
    }
  });

  test('a start time after now gives 0s, not a negative time', () => {
    const node = fakeDurNode(ASKED, '5m 0s');
    render.tickElapsed(fakeElapsedDoc([], [node]), view, ASKED_MS - 60000);
    assert.equal(node.textContent, '0s');
  });

  test('a hidden document changes no text and queries no node', () => {
    const banner = fakeElapsedNode(ASKED, '0s');
    const dur = fakeDurNode(ASKED, '0s');
    const doc = fakeElapsedDoc([banner], [dur]);
    doc.hidden = true;
    render.tickElapsed(doc, view, ASKED_MS + 26000);
    assert.equal(banner.textContent, '0s');
    assert.equal(dur.textContent, '0s');
    assert.deepEqual(doc.queries, []);
  });

  test('a visible document (hidden false) rewrites the text', () => {
    const banner = fakeElapsedNode(ASKED, '0s');
    const doc = fakeElapsedDoc([banner]);
    doc.hidden = false;
    render.tickElapsed(doc, view, ASKED_MS + 26000);
    assert.equal(banner.textContent, '26s');
  });
});

describe('render headerTotals', () => {
  test('running, stalled, failed and waiting over every repo', () => {
    const repos = [
      { root: '/a', pipelines: [{ status: 'running' }, { status: 'failed' }] },
      { root: '/b', pipelines: [{ status: 'running' }, { status: 'completed' }] },
    ];
    const out = render.headerTotals(fakeDoc(), view, repos);
    assert.deepEqual(out.map((n) => n.className), ['c-run', 'c-stall', 'c-fail', 'c-wait']);
    assert.deepEqual(out.map(textOf), ['running · 2', 'stalled · 0', 'failed · 1', 'waiting · 0']);
    assert.equal(out[0].children[0].tagName, 'strong');
  });

  test('the waiting span counts the pipelines with an attention, in every repo', () => {
    const repos = [
      { root: '/a', pipelines: [{ status: 'running', attention: ATTENTION }, { status: 'running' }] },
      { root: '/b', pipelines: [{ status: 'running', attention: ATTENTION }] },
    ];
    const out = render.headerTotals(fakeDoc(), view, repos);
    assert.deepEqual(out.map(textOf), ['running · 3', 'stalled · 0', 'failed · 0', 'waiting · 2']);
    assert.equal(out[3].className, 'c-wait');
    assert.equal(out[3].children[0].tagName, 'strong');
    assert.equal(out[3].children[0].textContent, '2');
  });
});

describe('render activityPanel', () => {
  const repos = [
    {
      root: '/a',
      name: 'a',
      deferred: [
        { id: 'd-1', priority: 'high', description: 'fix the cursor' },
        { id: 'd-2', priority: 'low', description: 'rename a helper' },
      ],
      learnings: [{ id: 'l-1', date: '2026-10-08', heading: 'plan: keep maps small', branch: 'main' }],
    },
    { root: '/b', name: 'b', deferred: [{ id: 'd-9', priority: 'medium', description: 'other repo' }], learnings: [] },
  ];

  test('deferred panel first, then learnings, with counts', () => {
    const grid = render.activityPanel(fakeDoc(), view, repos, new Set());
    assert.equal(grid.className, 'act-grid');
    const titles = byClass(grid, 'list-title').map(textOf);
    assert.deepEqual(titles, ['Open deferred (3)', 'Learnings (1)', 'Preplans (0)', 'Research (0)']);
  });

  test('a deferred row: severity chip, text, then repo · id, and the hint', () => {
    const grid = render.activityPanel(fakeDoc(), view, repos, new Set());
    const deferredPanel = grid.children[0];
    const row = byClass(deferredPanel, 'act-row')[0];
    assert.equal(row.children[0].className, 'sev sev-high');
    assert.equal(row.children[0].textContent, 'high');
    assert.equal(oneByClass(row, 'act-text').textContent, 'fix the cursor');
    assert.equal(oneByClass(row, 'act-meta').textContent, 'a · d-1');
    assert.equal(textOf(oneByClass(deferredPanel, 'hint')), 'Triage these with /sdlc:deferred');
  });

  test('a learning row: chip learning, heading, then repo · branch', () => {
    const grid = render.activityPanel(fakeDoc(), view, repos, new Set());
    const row = oneByClass(grid.children[1], 'act-row');
    assert.equal(row.children[0].className, 'sev');
    assert.equal(row.children[0].textContent, 'learning');
    assert.equal(oneByClass(row, 'act-text').textContent, 'plan: keep maps small');
    assert.equal(oneByClass(row, 'act-meta').textContent, 'a · main');
  });

  test('every row is a button with the data-detail key of its item id, and the repo of the item', () => {
    const grid = render.activityPanel(fakeDoc(), view, repos, new Set());
    const rows = byClass(grid, 'act-row');
    assert.deepEqual(rows.map((r) => r.tagName), ['button', 'button', 'button', 'button']);
    assert.deepEqual(rows.map((r) => r.attrs.type), ['button', 'button', 'button', 'button']);
    assert.deepEqual(rows.map((r) => r.attrs['data-detail']), [
      'deferred:d-1', 'deferred:d-2', 'deferred:d-9', 'learning:l-1',
    ]);
    assert.deepEqual(rows.map((r) => r.attrs['data-repo']), ['/a', '/a', '/b', '/a']);
    for (const row of rows) assert.ok(view.detailItem({ repos }, row.attrs['data-detail']), row.attrs['data-detail']);
  });

  test('a row with no id has no data-detail, so a click opens nothing', () => {
    const grid = render.activityPanel(fakeDoc(), view, [
      { root: '/c', name: 'c', deferred: [{ priority: 'low', description: 'x' }], learnings: [{ heading: 'h', branch: 'main' }] },
    ], new Set());
    const rows = byClass(grid, 'act-row');
    assert.equal(rows.length, 2);
    for (const row of rows) assert.equal(row.attrs['data-detail'], undefined);
  });

  test('the list keeps the first 200 characters and has no tooltip; the viewer shows the full text', () => {
    const long = 'x'.repeat(250);
    const grid = render.activityPanel(fakeDoc(), view, [
      { root: '/c', name: 'c', deferred: [{ id: 'd-7', priority: 'low', description: long }], learnings: [] },
    ], new Set());
    const row = oneByClass(grid, 'act-row');
    const text = oneByClass(row, 'act-text');
    assert.equal(text.textContent, 'x'.repeat(200) + '…');
    assert.equal(text.attrs.title, undefined);
    assert.equal(view.detailItem({ repos: [{ root: '/c', deferred: [{ id: 'd-7', priority: 'low', description: long }] }] }, 'deferred:d-7').text, long);
  });

  test('the scope hides rows of other repos', () => {
    const grid = render.activityPanel(fakeDoc(), view, repos, new Set(['/b']));
    const titles = byClass(grid, 'list-title').map(textOf);
    assert.deepEqual(titles, ['Open deferred (1)', 'Learnings (0)', 'Preplans (0)', 'Research (0)']);
    assert.equal(oneByClass(grid.children[0], 'act-meta').textContent, 'b · d-9');
    assert.equal(textOf(oneByClass(grid.children[1], 'generic-line')), 'No learnings.');
  });

  test('empty lists show their empty states and no hint', () => {
    const grid = render.activityPanel(fakeDoc(), view, [{ root: '/c', name: 'c' }], new Set());
    assert.equal(oneByClass(grid.children[0], 'generic-line').textContent, 'No open deferred items.');
    assert.equal(byClass(grid.children[0], 'hint').length, 0);
    assert.equal(oneByClass(grid.children[1], 'generic-line').textContent, 'No learnings.');
  });
});

describe('render activityPanel priority chips', () => {
  const repos = [
    { root: '/a', name: 'a', deferred: [
      { id: 'd-1', priority: 'high', description: 'fix the cursor' },
      { id: 'd-2', priority: 'low', description: 'rename a helper' },
      { id: 'd-3', priority: 'low', description: 'trim a log line' },
    ], learnings: [] },
    { root: '/b', name: 'b', deferred: [{ id: 'd-9', priority: 'medium', description: 'other repo' }], learnings: [] },
  ];
  const chipsOf = (grid) => byClass(byClass(grid.children[0], 'act-filter')[0], 'chip');
  const chipText = (chip) => chip.children.filter((c) => c.className !== 'chip-n').map(textOf).join('');

  test('all, high, medium, low chips with counts over the repos in scope; all is chosen by default', () => {
    const grid = render.activityPanel(fakeDoc(), view, repos, new Set());
    const bar = byClass(grid.children[0], 'act-filter')[0];
    assert.equal(bar.className, 'act-filter chips');
    assert.equal(bar.attrs.role, 'group');
    const chips = chipsOf(grid);
    assert.deepEqual(chips.map((c) => c.attrs['data-act-priority']), ['all', 'high', 'medium', 'low']);
    assert.deepEqual(chips.map((c) => oneByClass(c, 'chip-n').textContent), ['4', '1', '1', '2']);
    assert.deepEqual(chips.map((c) => c.attrs['aria-pressed']), ['true', 'false', 'false', 'false']);
    assert.deepEqual(chips.map(chipText), ['all', 'high', 'medium', 'low']);
    assert.equal(byClass(chips[0], 'chip-dot').length, 0);
    assert.equal(oneByClass(chips[3], 'chip-dot').className, 'chip-dot sev-low');
  });

  test('a priority chip shows only the deferred rows with that priority; learnings stay', () => {
    const ui = view.defaultUi();
    ui.deferredPriority = 'low';
    const grid = render.activityPanel(fakeDoc(), view, [
      Object.assign({}, repos[0], { learnings: [{ date: '2026-10-08', heading: 'h', branch: 'main' }] }),
    ], new Set(), ui);
    assert.deepEqual(byClass(grid.children[0], 'act-row').map((r) => r.attrs['data-detail']), ['deferred:d-2', 'deferred:d-3']);
    assert.equal(textOf(oneByClass(grid.children[0], 'list-title')), 'Open deferred (2)');
    assert.equal(byClass(grid.children[1], 'act-row').length, 1);
  });

  test('drawn twice with the same ui and new data, the panel keeps the chosen chip', () => {
    const ui = view.defaultUi();
    ui.deferredPriority = 'high';
    render.activityPanel(fakeDoc(), view, repos, new Set(), ui);
    const fresh = [{ root: '/a', name: 'a', deferred: repos[0].deferred.concat([
      { id: 'd-4', priority: 'high', description: 'new item' },
    ]), learnings: [] }];
    const grid = render.activityPanel(fakeDoc(), view, fresh, new Set(), ui);
    const active = chipsOf(grid).filter((c) => c.attrs['aria-pressed'] === 'true');
    assert.deepEqual(active.map((c) => c.attrs['data-act-priority']), ['high']);
    assert.deepEqual(byClass(grid.children[0], 'act-row').map((r) => r.attrs['data-detail']), ['deferred:d-1', 'deferred:d-4']);
  });

  test('a chosen chip with no rows left stays chosen with 0 and shows the filter line', () => {
    const ui = view.defaultUi();
    ui.deferredPriority = 'medium';
    const grid = render.activityPanel(fakeDoc(), view, [repos[0]], new Set(), ui);
    const medium = chipsOf(grid).find((c) => c.attrs['data-act-priority'] === 'medium');
    assert.equal(medium.attrs['aria-pressed'], 'true');
    assert.equal(oneByClass(medium, 'chip-n').textContent, '0');
    const line = oneByClass(grid.children[0], 'generic-line');
    assert.equal(line.attrs['data-empty'], 'no-deferred-priority');
    assert.equal(line.textContent, 'No deferred items match this filter');
    assert.equal(byClass(grid.children[0], 'hint').length, 0);
  });

  test('with no deferred items the chips are hidden', () => {
    const ui = view.defaultUi();
    ui.deferredPriority = 'high';
    const grid = render.activityPanel(fakeDoc(), view, [{ root: '/c', name: 'c', deferred: [], learnings: [] }], new Set(), ui);
    assert.equal(byClass(grid, 'act-filter').length, 0);
    assert.equal(oneByClass(grid.children[0], 'generic-line').textContent, 'No open deferred items.');
  });
});

describe('render preplanPanel', () => {
  const repos = [
    { root: '/a', name: 'a', warnings: [], preplans: [
      { slug: 'old', topic: 'Old topic', status: 'paused', path: '.sdlc-v2/preplan/old.md', updatedAt: '2026-10-01T10:00:00Z' },
      { slug: 'zeta', topic: 'Zeta topic', status: 'in progress', path: '.sdlc-v2/preplan/zeta.md', updatedAt: '2026-10-08T10:00:00Z' },
    ] },
    { root: '/b', name: 'b', warnings: [], preplans: [
      { slug: 'alpha', topic: 'Alpha topic', status: 'ready for plan', path: '.sdlc-v2/preplan/alpha.md', updatedAt: '2026-10-08T10:00:00Z' },
    ] },
  ];
  const rowsOf = (panel) => findAll(oneByClass(panel, 'pp'), (n) => n.tagName === 'tbody')[0].children;
  const chipsOf = (panel) => oneByClass(panel, 'pp-filter').children;
  const slugsOf = (panel) => rowsOf(panel).map((r) => oneByClass(r, 'pp-path').textContent);

  test('Preplans (n), one row per topic file, newest first, equal times by slug', () => {
    const panel = render.preplanPanel(fakeDoc(), view, repos, new Set());
    assert.equal(panel.className, 'list-panel hist-panel pp-panel');
    assert.equal(textOf(oneByClass(panel, 'list-title')), 'Preplans (3)');
    assert.deepEqual(findAll(oneByClass(panel, 'pp'), (n) => n.tagName === 'th').map(textOf), ['status', 'topic', 'repo↕', 'updated↕', 'duration↕', '']);
    assert.deepEqual(slugsOf(panel), ['.sdlc-v2/preplan/alpha.md', '.sdlc-v2/preplan/zeta.md', '.sdlc-v2/preplan/old.md']);
    const first = rowsOf(panel)[0];
    assert.equal(oneByClass(first, 'pp-name').textContent, 'Alpha topic');
    assert.equal(oneByClass(first, 'h-repo').textContent, 'b');
    assert.equal(oneByClass(first, 'h-repo').attrs.title, '/b');
    assert.equal(oneByClass(first, 'h-when').attrs.title, '2026-10-08T10:00:00Z');
    assert.equal(oneByClass(first, 'h-when').textContent, view.dateLabel('2026-10-08T10:00:00Z'));
    assert.equal(oneByClass(first, 'pp-status').className, 'pp-status pp-set pp-ready');
    // The tag holds the glyph and a status menu with the status of the file chosen.
    assert.equal(oneByClass(first, 'pp-glyph').textContent, '●');
    const menu = oneByClass(first, 'pp-menu');
    assert.equal(menu.tagName, 'select');
    assert.deepEqual(menu.children.filter((o) => o.selected).map((o) => o.value), ['ready for plan']);
  });

  test('status chips: all, then each status with its count; all is chosen by default', () => {
    const panel = render.preplanPanel(fakeDoc(), view, repos, new Set());
    const chips = chipsOf(panel);
    assert.equal(oneByClass(panel, 'pp-filter').className, 'pp-filter chips');
    assert.deepEqual(chips.map((c) => c.attrs['data-pp-status']), ['all', 'in progress', 'ready for plan', 'paused', 'planned', 'unknown']);
    assert.deepEqual(chips.map((c) => oneByClass(c, 'chip-n').textContent), ['3', '1', '1', '1', '0', '0']);
    assert.deepEqual(chips.map((c) => c.attrs['aria-pressed']), ['true', 'false', 'false', 'false', 'false', 'false']);
    assert.equal(byClass(chips[0], 'pp-status').length, 0);
    assert.equal(oneByClass(chips[3], 'pp-status').className, 'pp-status pp-paused');
    assert.equal(oneByClass(chips[4], 'pp-status').className, 'pp-status pp-planned');
  });

  test('a planned topic file gets the planned glyph, count and menu choice', () => {
    const planned = [{ root: '/a', name: 'a', preplans: [
      { slug: 'done', topic: 'Done topic', status: 'planned', path: '.sdlc-v2/preplan/done.md', updatedAt: '2026-10-08T10:00:00Z' },
    ] }];
    const panel = render.preplanPanel(fakeDoc(), view, planned, new Set());
    const tag = oneByClass(rowsOf(panel)[0], 'pp-status');
    assert.equal(tag.className, 'pp-status pp-set pp-planned');
    assert.equal(oneByClass(tag, 'pp-glyph').textContent, '✓');
    const menu = oneByClass(tag, 'pp-menu');
    assert.ok(menu.children.map((o) => o.value).includes('planned'));
    assert.deepEqual(menu.children.filter((o) => o.selected).map((o) => o.value), ['planned']);
    const chip = chipsOf(panel).find((c) => c.attrs['data-pp-status'] === 'planned');
    assert.equal(oneByClass(chip, 'chip-n').textContent, '1');
    const ui = view.defaultUi();
    ui.preplanStatus = 'planned';
    assert.deepEqual(slugsOf(render.preplanPanel(fakeDoc(), view, planned, new Set(), ui)), ['.sdlc-v2/preplan/done.md']);
  });

  test('the repo, updated and duration headers are sort buttons; no sort marks none', () => {
    const panel = render.preplanPanel(fakeDoc(), view, repos, new Set());
    const sortable = byClass(oneByClass(panel, 'pp'), 'sortable');
    assert.deepEqual(sortable.map((th) => th.tagName), ['th', 'th', 'th']);
    assert.deepEqual(sortable.map((th) => th.attrs['aria-sort']), ['none', 'none', 'none']);
    const buttons = sortable.map((th) => th.children[0]);
    assert.deepEqual(buttons.map((b) => b.tagName), ['button', 'button', 'button']);
    assert.deepEqual(buttons.map((b) => b.attrs['data-pp-sort']), ['repo', 'updated', 'duration']);
    assert.deepEqual(buttons.map((b) => b.className), ['sort-btn', 'sort-btn', 'sort-btn']);
  });

  test('the duration cell: h-dur with a title, a time for a positive durationMs, a dash for 0', () => {
    const timed = [{ root: '/a', name: 'a', preplans: [
      { slug: 'long', topic: 'Long', status: 'paused', path: '.sdlc-v2/preplan/long.md', updatedAt: '2026-10-08T10:00:00Z', durationMs: 4800000 },
      { slug: 'short', topic: 'Short', status: 'paused', path: '.sdlc-v2/preplan/short.md', updatedAt: '2026-10-07T10:00:00Z', durationMs: 26000 },
      { slug: 'none', topic: 'None', status: 'paused', path: '.sdlc-v2/preplan/none.md', updatedAt: '2026-10-06T10:00:00Z', durationMs: 0 },
    ] }];
    const panel = render.preplanPanel(fakeDoc(), view, timed, new Set());
    const cells = rowsOf(panel).map((r) => oneByClass(r, 'h-dur'));
    assert.deepEqual(cells.map((c) => c.tagName), ['td', 'td', 'td']);
    assert.deepEqual(cells.map(textOf), ['1h 20m', '26s', '—']);
    assert.deepEqual(cells.map((c) => c.attrs.title), Array(3).fill('Time from the start of the preplan to its last change'));
    // The duration cell sits after the updated cell and before the bin cell.
    const row = rowsOf(panel)[0];
    assert.deepEqual(row.children.map((c) => c.className), ['', 'pp-topic', 'h-repo', 'h-when', 'h-dur', 'pp-act']);
  });

  test('a preplan with no durationMs field shows a dash', () => {
    const panel = render.preplanPanel(fakeDoc(), view, repos, new Set());
    assert.deepEqual(rowsOf(panel).map((r) => textOf(oneByClass(r, 'h-dur'))), ['—', '—', '—']);
  });

  test('the duration header sorts the longest first; a row with no duration is last', () => {
    const timed = [{ root: '/a', name: 'a', preplans: [
      { slug: 'none', topic: 'None', status: 'paused', path: '.sdlc-v2/preplan/none.md', updatedAt: '2026-10-09T10:00:00Z', durationMs: 0 },
      { slug: 'short', topic: 'Short', status: 'paused', path: '.sdlc-v2/preplan/short.md', updatedAt: '2026-10-08T10:00:00Z', durationMs: 26000 },
      { slug: 'long', topic: 'Long', status: 'paused', path: '.sdlc-v2/preplan/long.md', updatedAt: '2026-10-07T10:00:00Z', durationMs: 4800000 },
    ] }];
    const ui = view.defaultUi();
    ui.preplanSort = view.nextHistorySort(null, 'duration', view.PREPLAN_SORT_FIRST);
    const panel = render.preplanPanel(fakeDoc(), view, timed, new Set(), ui);
    const sortable = byClass(oneByClass(panel, 'pp'), 'sortable');
    assert.deepEqual(sortable.map((th) => th.attrs['aria-sort']), ['none', 'none', 'descending']);
    assert.deepEqual(slugsOf(panel), ['.sdlc-v2/preplan/long.md', '.sdlc-v2/preplan/short.md', '.sdlc-v2/preplan/none.md']);
    ui.preplanSort = view.nextHistorySort(ui.preplanSort, 'duration', view.PREPLAN_SORT_FIRST);
    const flipped = render.preplanPanel(fakeDoc(), view, timed, new Set(), ui);
    assert.deepEqual(slugsOf(flipped), ['.sdlc-v2/preplan/short.md', '.sdlc-v2/preplan/long.md', '.sdlc-v2/preplan/none.md']);
  });

  test('the active sort header has aria-sort and the class on, and the rows follow the sort', () => {
    const ui = view.defaultUi();
    ui.preplanSort = view.nextHistorySort(null, 'repo', view.PREPLAN_SORT_FIRST);
    let panel = render.preplanPanel(fakeDoc(), view, repos, new Set(), ui);
    let sortable = byClass(oneByClass(panel, 'pp'), 'sortable');
    assert.deepEqual(sortable.map((th) => th.attrs['aria-sort']), ['ascending', 'none', 'none']);
    assert.deepEqual(sortable.map((th) => th.children[0].className), ['sort-btn on', 'sort-btn', 'sort-btn']);
    assert.deepEqual(sortable.map(textOf), ['repo▲', 'updated↕', 'duration↕']);
    // Repo a first; inside a, the newest change first.
    assert.deepEqual(slugsOf(panel), ['.sdlc-v2/preplan/zeta.md', '.sdlc-v2/preplan/old.md', '.sdlc-v2/preplan/alpha.md']);

    ui.preplanSort = { key: 'updated', dir: 'asc' };
    panel = render.preplanPanel(fakeDoc(), view, repos, new Set(), ui);
    sortable = byClass(oneByClass(panel, 'pp'), 'sortable');
    assert.deepEqual(sortable.map((th) => th.attrs['aria-sort']), ['none', 'ascending', 'none']);
    assert.deepEqual(slugsOf(panel), ['.sdlc-v2/preplan/old.md', '.sdlc-v2/preplan/alpha.md', '.sdlc-v2/preplan/zeta.md']);
  });

  test('a status chip shows only the rows with that status', () => {
    const ui = view.defaultUi();
    ui.preplanStatus = 'paused';
    const panel = render.preplanPanel(fakeDoc(), view, repos, new Set(), ui);
    assert.equal(textOf(oneByClass(panel, 'list-title')), 'Preplans (1)');
    assert.deepEqual(slugsOf(panel), ['.sdlc-v2/preplan/old.md']);
  });

  test('drawn twice with the same ui and new data, the panel keeps the chosen chip', () => {
    const ui = view.defaultUi();
    ui.preplanStatus = 'in progress';
    render.preplanPanel(fakeDoc(), view, repos, new Set(), ui);
    const fresh = [{ root: '/a', name: 'a', preplans: repos[0].preplans.concat([
      { slug: 'new', topic: 'New topic', status: 'in progress', path: '.sdlc-v2/preplan/new.md', updatedAt: '2026-10-09T10:00:00Z' },
    ]) }];
    const panel = render.preplanPanel(fakeDoc(), view, fresh, new Set(), ui);
    const active = chipsOf(panel).filter((c) => c.attrs['aria-pressed'] === 'true');
    assert.deepEqual(active.map((c) => c.attrs['data-pp-status']), ['in progress']);
    assert.deepEqual(slugsOf(panel), ['.sdlc-v2/preplan/new.md', '.sdlc-v2/preplan/zeta.md']);
  });

  test('a chosen chip with no rows left stays chosen with 0 and shows the filter line', () => {
    const ui = view.defaultUi();
    ui.preplanStatus = 'ready for plan';
    const panel = render.preplanPanel(fakeDoc(), view, [repos[0]], new Set(), ui);
    const chip = chipsOf(panel).find((c) => c.attrs['data-pp-status'] === 'ready for plan');
    assert.equal(chip.attrs['aria-pressed'], 'true');
    assert.equal(oneByClass(chip, 'chip-n').textContent, '0');
    assert.equal(byClass(panel, 'pp').length, 0);
    const line = oneByClass(panel, 'generic-line');
    assert.equal(line.attrs['data-empty'], 'no-preplans-status');
    assert.equal(line.textContent, 'No preplans match this filter');
  });

  test('a status outside PREPLAN_STATUSES renders as unknown, with an unknown chip', () => {
    const odd = [{ root: '/c', name: 'c', preplans: [
      { slug: 'odd', topic: 'Odd', status: 'archived', path: '.sdlc-v2/preplan/odd.md', updatedAt: '2026-10-08T10:00:00Z' },
    ] }];
    const panel = render.preplanPanel(fakeDoc(), view, odd, new Set());
    const tag = oneByClass(rowsOf(panel)[0], 'pp-status');
    assert.equal(tag.className, 'pp-status pp-set pp-unknown');
    assert.equal(oneByClass(tag, 'pp-glyph').textContent, '?');
    const options = oneByClass(tag, 'pp-menu').children;
    assert.deepEqual(options.filter((o) => o.selected).map((o) => o.value), ['unknown']);
    assert.equal(options[0].disabled, true);
    const chips = chipsOf(panel);
    assert.deepEqual(chips.map((c) => c.attrs['data-pp-status']), ['all', 'in progress', 'ready for plan', 'paused', 'planned', 'unknown']);
    assert.equal(oneByClass(chips[5], 'chip-n').textContent, '1');
    const ui = view.defaultUi();
    ui.preplanStatus = 'unknown';
    assert.deepEqual(slugsOf(render.preplanPanel(fakeDoc(), view, odd, new Set(), ui)), ['.sdlc-v2/preplan/odd.md']);
  });

  test('the unknown chip stays in the row with count 0 when no topic file has an unknown status', () => {
    const panel = render.preplanPanel(fakeDoc(), view, repos, new Set());
    const unknown = chipsOf(panel).filter((c) => c.attrs['data-pp-status'] === 'unknown');
    assert.equal(unknown.length, 1);
    assert.equal(oneByClass(unknown[0], 'chip-n').textContent, '0');
  });

  test('each repo warning in scope renders one Warning line above the chips', () => {
    const warned = [
      Object.assign({}, repos[0], { warnings: ['preplan folder not read: permission denied', 'second warning'] }),
      Object.assign({}, repos[1], { warnings: ['out of scope'] }),
    ];
    const panel = render.preplanPanel(fakeDoc(), view, warned, new Set(['/a']));
    const lines = byClass(panel, 'generic-line');
    assert.deepEqual(lines.map((l) => l.attrs['data-empty']), ['repo-warning', 'repo-warning']);
    assert.deepEqual(lines.map((l) => l.textContent), [
      'Warning for a: preplan folder not read: permission denied',
      'Warning for a: second warning',
    ]);
    const kids = panel.children;
    assert.ok(kids.indexOf(lines[1]) < kids.indexOf(oneByClass(panel, 'pp-filter')));
    assert.equal(byClass(panel, 'pp').length, 1);
  });

  test('an empty list renders No preplans and no chips; warnings still show', () => {
    const panel = render.preplanPanel(fakeDoc(), view, [{ root: '/c', name: 'c', warnings: ['folder gone'], preplans: [] }], new Set());
    assert.equal(textOf(oneByClass(panel, 'list-title')), 'Preplans (0)');
    assert.equal(byClass(panel, 'pp-filter').length, 0);
    assert.deepEqual(byClass(panel, 'generic-line').map((l) => l.textContent), ['Warning for c: folder gone', 'No preplans']);
    assert.equal(byClass(panel, 'generic-line')[1].attrs['data-empty'], 'no-preplans');
  });
});

// --- Delete flows: bin buttons, keys, requests, prompts, and results ------------

// The data-* keys of a bin button, by name without the data- prefix, in order.
function dataKeys(button) {
  return Object.keys(button.attrs).filter((k) => k.startsWith('data-')).map((k) => k.slice(5));
}

// The dataset the browser gives app.js for a bin button of a fake node.
function datasetOf(button) {
  const ds = {};
  for (const k of dataKeys(button)) ds[k] = button.attrs['data-' + k];
  return ds;
}

describe('render bin buttons on Activity rows', () => {
  const repos = [{
    root: '/a', name: 'a',
    deferred: [{ id: 'review-deferred-a1', priority: 'high', description: 'fix the cursor' }],
    learnings: [{ id: 'l-1', date: '2026-10-08', heading: 'plan: keep maps small', branch: 'main' }],
  }];

  test('a deferred row is a div.act-item with a select box, the row button and one bin: kind, repo, id, label', () => {
    const grid = render.activityPanel(fakeDoc(), view, repos, new Set());
    const item = oneByClass(grid.children[0], 'act-item');
    assert.equal(item.tagName, 'div');
    assert.deepEqual(item.children.map((c) => c.className), ['act-pick', 'act-row', 'archive-btn act-del']);
    const bin = oneByClass(item, 'act-del');
    assert.equal(bin.tagName, 'button');
    assert.equal(bin.attrs.type, 'button');
    assert.equal(bin.attrs['aria-label'], 'Delete deferred item');
    assert.equal(bin.attrs['data-detail'], undefined);
    assert.deepEqual(dataKeys(bin), ['kind', 'repo', 'id', 'label']);
    assert.deepEqual(datasetOf(bin), { kind: 'item', repo: '/a', id: 'review-deferred-a1', label: 'review-deferred-a1' });
  });

  test('a learning row has one bin: kind, repo, id, label (= heading)', () => {
    const grid = render.activityPanel(fakeDoc(), view, repos, new Set());
    const item = oneByClass(grid.children[1], 'act-item');
    const bin = oneByClass(item, 'act-del');
    assert.equal(bin.className, 'archive-btn act-del');
    assert.equal(bin.attrs['aria-label'], 'Delete learning');
    assert.deepEqual(dataKeys(bin), ['kind', 'repo', 'id', 'label']);
    assert.deepEqual(datasetOf(bin), {
      kind: 'item', repo: '/a', id: 'l-1', label: 'plan: keep maps small',
    });
  });

  test('a row with an empty key keeps its act-item and renders no bin and no select control', () => {
    const grid = render.activityPanel(fakeDoc(), view, [{
      root: '/c', name: 'c',
      deferred: [{ priority: 'low', description: 'x' }],
      learnings: [{ heading: 'h', branch: 'main' }, { date: '2026-10-08', heading: '', branch: 'main' }],
    }], new Set());
    assert.equal(byClass(grid, 'act-item').length, 3);
    assert.equal(byClass(grid, 'act-row').length, 3);
    assert.equal(byClass(grid, 'act-del').length, 0);
    assert.equal(byClass(grid, 'act-pick').length, 0);
    assert.equal(byClass(grid, 'act-tools').length, 0);
  });

  test('a repo with no root renders no bin', () => {
    const grid = render.activityPanel(fakeDoc(), view, [{ name: 'x', deferred: [{ id: 'd-1', priority: 'low', description: 'x' }] }], new Set());
    assert.equal(byClass(grid, 'act-del').length, 0);
  });

  test('every bin maps back to a delete key', () => {
    const grid = render.activityPanel(fakeDoc(), view, repos, new Set());
    for (const bin of byClass(grid, 'act-del')) assert.ok(view.deleteKeyFromDataset(datasetOf(bin)));
  });
});

describe('render bin buttons on Preplans rows', () => {
  const repos = [{ root: '/a', name: 'a', preplans: [
    { slug: 'zeta', topic: 'Zeta topic', status: 'in progress', path: '.sdlc-v2/preplan/zeta.md', updatedAt: '2026-10-08T10:00:00Z' },
    { slug: 'bare', topic: '', status: 'paused', path: '.sdlc-v2/preplan/bare.md', updatedAt: '2026-10-07T10:00:00Z' },
  ] }];
  const rowsOf = (panel) => findAll(oneByClass(panel, 'pp'), (n) => n.tagName === 'tbody')[0].children;

  test('each row has one bin in its last cell: kind, repo, slug, path, status, label (= topic)', () => {
    const panel = render.preplanPanel(fakeDoc(), view, repos, new Set());
    const row = rowsOf(panel)[0];
    const cell = row.children[row.children.length - 1];
    assert.equal(cell.className, 'pp-act');
    const bin = oneByClass(cell, 'pp-remove');
    assert.equal(bin.className, 'archive-btn pp-remove');
    assert.equal(bin.tagName, 'button');
    assert.equal(bin.attrs.type, 'button');
    assert.equal(bin.attrs['aria-label'], 'Delete preplan');
    assert.deepEqual(dataKeys(bin), ['kind', 'repo', 'slug', 'path', 'status', 'label']);
    assert.deepEqual(datasetOf(bin), {
      kind: 'preplan', repo: '/a', slug: 'zeta', path: '.sdlc-v2/preplan/zeta.md', status: 'in progress', label: 'Zeta topic',
    });
    assert.equal(byClass(panel, 'pp-remove').length, 2);
  });

  test('a topic file with no topic uses the slug as the label, as the row shows', () => {
    const panel = render.preplanPanel(fakeDoc(), view, repos, new Set());
    const bin = oneByClass(rowsOf(panel)[1], 'pp-remove');
    assert.equal(bin.attrs['data-label'], 'bare');
  });

  test('a row with an empty slug keeps its cell and renders no bin', () => {
    const panel = render.preplanPanel(fakeDoc(), view, [{ root: '/a', name: 'a', preplans: [
      { slug: '', topic: 'No slug', status: 'paused', path: '.sdlc-v2/preplan/x.md', updatedAt: '2026-10-08T10:00:00Z' },
    ] }], new Set());
    const row = rowsOf(panel)[0];
    assert.equal(row.children[row.children.length - 1].className, 'pp-act');
    assert.equal(byClass(panel, 'pp-remove').length, 0);
  });
});

describe('deleteKeyFromDataset', () => {
  test('maps a preplan dataset, and an item dataset with one id', () => {
    assert.deepEqual(view.deleteKeyFromDataset({ kind: 'item', repo: '/r', id: 'd-1', label: 'h one' }),
      { kind: 'item', repo: '/r', key: { ids: ['d-1'] }, label: 'h one' });
    assert.equal(view.deleteKeyFromDataset({ kind: 'item', repo: '/r', id: 'd-1' }).label, 'd-1');
    assert.deepEqual(
      view.deleteKeyFromDataset({ kind: 'preplan', repo: '/r', slug: 'a', path: '.sdlc-v2/preplan/a.md', status: 'paused', label: 'a b' }),
      { kind: 'preplan', repo: '/r', key: { slug: 'a' }, label: 'a b', path: '.sdlc-v2/preplan/a.md', status: 'paused' });
  });

  test('returns null for each bad input', () => {
    for (const ds of [
      null,
      undefined,
      {},
      { kind: 'run', repo: '/r', id: 'd-1' },
      { kind: 'deferred', repo: '/r', id: 'd-1' },
      { kind: 'item', repo: '', id: 'd-1' },
      { kind: 'item', id: 'd-1' },
      { kind: 'item', repo: '/r', id: '' },
      { kind: 'preplan', repo: '/r', slug: '' },
    ]) {
      assert.equal(view.deleteKeyFromDataset(ds), null, JSON.stringify(ds));
    }
  });
});

describe('deleteRequest', () => {
  test('builds the URL and body of each kind, with the token header', () => {
    const cases = [
      ['preplan', { slug: 'a' }, '/api/preplan-delete', { repo: '/r', slug: 'a' }],
      ['item', { ids: ['20261213T101500Z-3f9a1c'] }, '/api/item-delete', { repo: '/r', ids: ['20261213T101500Z-3f9a1c'] }],
    ];
    for (const [kind, key, url, body] of cases) {
      const req = view.deleteRequest('tok', kind, '/r', key);
      assert.equal(req.method, 'POST', kind);
      assert.equal(req.url, url, kind);
      assert.equal(req.headers['X-Sdlc-Token'], 'tok', kind);
      assert.equal(req.headers['Content-Type'], 'application/json', kind);
      assert.deepEqual(JSON.parse(req.body), body, kind);
    }
  });

  test('takes the key of a deleteKeyFromDataset target as it is', () => {
    const t = view.deleteKeyFromDataset({ kind: 'preplan', repo: '/r', slug: 'a', path: 'p', status: 'paused', label: 'A' });
    assert.deepEqual(JSON.parse(view.deleteRequest('tok', t.kind, t.repo, t.key).body), { repo: '/r', slug: 'a' });
  });

  test('returns null for an empty key field, an empty token or repo, or an unknown kind', () => {
    assert.equal(view.deleteRequest('tok', 'preplan', '/r', { slug: '' }), null);
    assert.equal(view.deleteRequest('tok', 'item', '/r', { ids: [] }), null);
    assert.equal(view.deleteRequest('tok', 'item', '/r', { ids: ['d-1', ''] }), null);
    assert.equal(view.deleteRequest('tok', 'item', '/r', null), null);
    assert.equal(view.deleteRequest('', 'item', '/r', { ids: ['d-1'] }), null);
    assert.equal(view.deleteRequest('tok', 'item', '', { ids: ['d-1'] }), null);
    assert.equal(view.deleteRequest('tok', 'run', '/r', { id: 'd-1' }), null);
  });
});

describe('deleteResultText', () => {
  test('a 200 with deleted:true is a success', () => {
    assert.deepEqual(view.deleteResultText(200, { deleted: true }), { ok: true, text: '' });
  });

  test('a 200 with alreadyGone:true is a success', () => {
    assert.deepEqual(view.deleteResultText(200, { alreadyGone: true }), { ok: true, text: '' });
  });

  test('an error shows its message, then its suggestion', () => {
    const body = { error: {
      code: 'DELETE_FAILED',
      message: 'write learnings log: permission denied',
      suggestion: 'Check write permission on .sdlc-v2/learnings/ and free disk space, then retry.',
    } };
    assert.deepEqual(view.deleteResultText(500, body), {
      ok: false,
      text: 'write learnings log: permission denied Check write permission on .sdlc-v2/learnings/ and free disk space, then retry.',
    });
    assert.deepEqual(view.deleteResultText(400, { error: { code: 'BAD_REQUEST', message: 'bad slug' } }),
      { ok: false, text: 'bad slug' });
  });

  test('an error with no body names the HTTP status', () => {
    assert.deepEqual(view.deleteResultText(502, null), { ok: false, text: 'Delete failed (HTTP 502).' });
  });

  test('a network failure tells the person to check the dashboard', () => {
    assert.deepEqual(view.deleteResultText(0, null), {
      ok: false,
      text: 'The request did not reach the dashboard. Check that it runs, then retry.',
    });
  });
});

// --- Activity tab: severity filter, selection, and delete of items ---------------

describe('severityChipOf', () => {
  test('critical counts under high; an empty or unknown severity is none', () => {
    const cases = { critical: 'high', high: 'high', medium: 'medium', low: 'low', info: 'info', none: 'none', '': 'none', urgent: 'none', all: 'none' };
    for (const [severity, chip] of Object.entries(cases)) assert.equal(view.severityChipOf(severity), chip, severity);
    assert.equal(view.severityChipOf(undefined), 'none');
  });
});

describe('filterDeferred and severityCounts', () => {
  const rows = [
    { id: '1', priority: 'high', severity: 'critical' },
    { id: '2', priority: 'high', severity: 'low' },
    { id: '3', priority: 'low', severity: 'high' },
    { id: '4', priority: 'low', severity: '' },
  ];
  const ids = (priority, severity) => view.filterDeferred(rows, priority, severity).map((row) => row.id);

  test('an item must match both filters', () => {
    assert.deepEqual(ids('all', 'all'), ['1', '2', '3', '4']);
    assert.deepEqual(ids('high', 'all'), ['1', '2']);
    assert.deepEqual(ids('all', 'high'), ['1', '3']);
    assert.deepEqual(ids('high', 'high'), ['1']);
    assert.deepEqual(ids('high', 'none'), []);
    assert.deepEqual(view.filterDeferred(undefined, 'all', 'all'), []);
  });

  test('severityCounts has one count for each chip, in chip order', () => {
    const counts = view.severityCounts(rows);
    assert.deepEqual(Object.keys(counts), view.SEVERITY_CHIPS);
    assert.deepEqual(counts, { all: 4, high: 2, medium: 0, low: 1, info: 0, none: 1 });
  });
});

describe('selection of items', () => {
  test('itemPickKey holds the repo and the id, and is empty when one of them is empty', () => {
    assert.equal(view.itemPickKey('/a', 'd-1'), '/a\nd-1');
    assert.equal(view.itemPickKey('', 'd-1'), '');
    assert.equal(view.itemPickKey('/a', undefined), '');
  });

  test('prunePicked drops each key that is not shown or not selected', () => {
    const picked = { a: true, b: true, c: false };
    assert.deepEqual(view.prunePicked(picked, ['a', 'c', 'd', '']), { a: true });
    assert.deepEqual(picked, { a: true, b: true, c: false });
    assert.deepEqual(view.prunePicked(undefined, ['a']), {});
  });

  test('setPicked changes only its keys and returns a new object', () => {
    const picked = { a: true };
    assert.deepEqual(view.setPicked(picked, ['b', 'c'], true), { a: true, b: true, c: true });
    assert.deepEqual(view.setPicked(picked, ['a'], false), {});
    assert.deepEqual(picked, { a: true });
  });

  test('activityRows gives the rows that the scope and both filters show, so an item that left is pruned', () => {
    const repos = [
      { root: '/a', deferred: [
        { id: 'd-1', priority: 'high', severity: 'low' }, { id: 'd-2', priority: 'high', severity: 'high' },
      ], learnings: [{ id: 'l-1' }] },
      { root: '/b', deferred: [{ id: 'd-3', priority: 'high', severity: 'low' }] },
    ];
    const ui = Object.assign(view.defaultUi(), { deferredPriority: 'high', deferredSeverity: 'low' });
    const keys = (rows) => rows.map((row) => row.key);
    const all = view.activityRows(repos, new Set(), ui);
    assert.deepEqual(keys(all.deferred), ['/a\nd-1', '/b\nd-3']);
    assert.deepEqual(keys(all.learnings), ['/a\nl-1']);
    assert.deepEqual(keys(view.activityRows(repos, new Set(['/b']), ui).deferred), ['/b\nd-3']);

    const picked = view.setPicked({}, keys(all.deferred), true);
    const later = view.activityRows([repos[0]], new Set(), ui);
    assert.deepEqual(view.prunePicked(picked, keys(later.deferred)), { '/a\nd-1': true });
  });
});

describe('deleteItemsQuestion', () => {
  const items = (inGit, notInGit) => [
    ...Array.from({ length: inGit }, () => ({ inGit: true })),
    ...Array.from({ length: notInGit }, () => ({ inGit: false })),
  ];
  for (const [inGit, notInGit, want] of [
    [1, 0, 'Delete 1 item?'],
    [3, 0, 'Delete 3 items?'],
    [59, 5, 'Delete 64 items? 5 are not in git yet, so you cannot restore them.'],
    [2, 1, 'Delete 3 items? 1 is not in git yet, so you cannot restore it.'],
    [0, 1, 'Delete 1 item? It is not in git yet, so you cannot restore it.'],
  ]) {
    test(`${inGit} in git, ${notInGit} not in git`, () => {
      assert.equal(view.deleteItemsQuestion(items(inGit, notInGit)), want);
    });
  }

  test('an item with no inGit counts as not in git', () => {
    assert.match(view.deleteItemsQuestion([{}]), /It is not in git yet/);
  });
});

describe('deleteBatches', () => {
  test('one repo for each batch, in the order of the first item of each repo', () => {
    assert.deepEqual(
      view.deleteBatches([{ repo: '/b', id: '1' }, { repo: '/a', id: '2' }, { repo: '/b', id: '3' }], view.DELETE_BATCH_MAX),
      [{ repo: '/b', ids: ['1', '3'] }, { repo: '/a', ids: ['2'] }]);
    assert.deepEqual(view.deleteBatches([], view.DELETE_BATCH_MAX), []);
  });

  test('a batch holds at most 500 ids', () => {
    assert.equal(view.DELETE_BATCH_MAX, 500);
    const items = Array.from({ length: 1001 }, (_, i) => ({ repo: '/a', id: String(i) }));
    const batches = view.deleteBatches(items, view.DELETE_BATCH_MAX);
    assert.deepEqual(batches.map((b) => b.ids.length), [500, 500, 1]);
    assert.deepEqual(batches.flatMap((b) => b.ids), items.map((item) => item.id));
  });
});

describe('deleteItemsRun', () => {
  const batches = [{ repo: '/a', ids: ['1', '2'] }, { repo: '/b', ids: ['3'] }, { repo: '/c', ids: ['4'] }];
  // Answers the batches in order and keeps the repos that got a request.
  function server(answers) {
    const sent = [];
    return { sent, post: (batch) => {
      sent.push(batch.repo);
      return Promise.resolve(answers[sent.length - 1]);
    } };
  }
  const ok = (deleted, failed = []) => ({ status: 200, body: { deleted, alreadyGone: 0, failed, message: '' } });

  test('sends each batch in order and gives null when all are done', async () => {
    const s = server([ok(2), ok(1), ok(0)]);
    assert.equal(await view.deleteItemsRun(batches, s.post), null);
    assert.deepEqual(s.sent, ['/a', '/b', '/c']);
    assert.equal(await view.deleteItemsRun([], s.post), null);
  });

  test('stops at the first failed request and shows what was deleted', async () => {
    const s = server([ok(2), { status: 500, body: { error: { message: 'The item store failed.', suggestion: 'Retry.' } } }]);
    assert.equal(await view.deleteItemsRun(batches, s.post),
      'Deleted 2 items.\n/b:\nThe item store failed. Retry.\nThe delete stopped. It did not try 1 more item.');
    assert.deepEqual(s.sent, ['/a', '/b']);
  });

  test('a 200 with failed items stops too and shows the error text of each entry', async () => {
    const s = server([ok(0, [{ id: '1', error: 'permission denied' }, { id: '2', error: 'file is refused' }])]);
    assert.equal(await view.deleteItemsRun(batches, s.post),
      'Deleted 0 items.\n/a:\n1: permission denied\n2: file is refused\nThe delete stopped. It did not try 2 more items.');
    assert.deepEqual(s.sent, ['/a']);
  });

  test('a failure of the last batch names no item that was not tried', async () => {
    const s = server([{ status: 0, body: null }]);
    assert.equal(await view.deleteItemsRun([batches[1]], s.post),
      'Deleted 0 items.\n/b:\nThe request did not reach the dashboard. Check that it runs, then retry.');
  });
});

describe('render Activity severity chips and select controls', () => {
  const repos = [
    { root: '/a', name: 'a', deferred: [
      { id: 'd-1', priority: 'high', severity: 'critical', description: 'one' },
      { id: 'd-2', priority: 'high', severity: 'low', description: 'two' },
      { id: 'd-3', priority: 'low', severity: 'high', description: 'three' },
    ], learnings: [{ id: 'l-1', date: '2026-10-08', heading: 'h', branch: 'main' }] },
  ];
  const draw = (ui) => render.activityPanel(fakeDoc(), view, repos, new Set(), Object.assign(view.defaultUi(), ui));
  const withAttr = (node, attr) => findAll(node, (n) => attr in n.attrs);
  const chipCounts = (grid, attr) => Object.fromEntries(
    withAttr(grid, attr).map((c) => [c.attrs[attr], oneByClass(c, 'chip-n').textContent]));

  test('the severity row has the chips of SEVERITY_CHIPS after the priority row', () => {
    const grid = draw({});
    assert.deepEqual(byClass(grid, 'act-filter').map((bar) => bar.attrs['aria-label']),
      ['Filter deferred items by priority', 'Filter deferred items by severity']);
    assert.deepEqual(withAttr(grid, 'data-act-severity').map((c) => c.attrs['data-act-severity']), view.SEVERITY_CHIPS);
    assert.deepEqual(chipCounts(grid, 'data-act-severity'), { all: '3', high: '2', medium: '0', low: '1', info: '0', none: '0' });
  });

  test('with both filters set, the list, its count and the chip counts hold only items that match both', () => {
    const grid = draw({ deferredPriority: 'high', deferredSeverity: 'high' });
    assert.deepEqual(byClass(grid.children[0], 'act-row').map((row) => row.attrs['data-detail']), ['deferred:d-1']);
    assert.equal(textOf(oneByClass(grid.children[0], 'list-title')), 'Open deferred (1)');
    assert.deepEqual(chipCounts(grid, 'data-act-priority'), { all: '2', high: '1', medium: '0', low: '1' });
    assert.deepEqual(chipCounts(grid, 'data-act-severity'), { all: '2', high: '1', medium: '0', low: '1', info: '0', none: '0' });
  });

  test('each box has its own controls; data-item-pick is the itemPickKey of each row shown', () => {
    const grid = draw({ deferredSeverity: 'low' });
    const picks = (box) => withAttr(box, 'data-item-pick').map((n) => n.attrs['data-item-pick']);
    assert.deepEqual(picks(grid.children[0]), [view.itemPickKey('/a', 'd-2')]);
    assert.deepEqual(picks(grid.children[1]), [view.itemPickKey('/a', 'l-1')]);
    assert.deepEqual(withAttr(grid, 'data-item-pick-all').map((n) => n.attrs['data-item-pick-all']), ['deferred', 'learnings']);
    assert.deepEqual(withAttr(grid, 'data-item-delete').map((n) => n.attrs['data-item-delete']), ['deferred', 'learnings']);
    for (const box of byClass(grid, 'act-pick')) assert.equal(box.attrs.type, 'checkbox');
  });

  test('the count, the select-all state and Delete selected follow the selection of the box', () => {
    const none = draw({}).children[0];
    assert.equal(textOf(oneByClass(none, 'act-picked')), 'Select rows to delete them');
    assert.equal(oneByClass(none, 'act-delete').disabled, true);
    assert.equal(textOf(oneByClass(none, 'act-all')), 'select all shown');

    const some = draw({ itemPicked: { '/a\nd-1': true } });
    const all = withAttr(some.children[0], 'data-item-pick-all')[0];
    assert.equal(textOf(oneByClass(some.children[0], 'act-picked')), '1 selected');
    assert.ok(!oneByClass(some.children[0], 'act-delete').disabled);
    assert.deepEqual([all.checked, all.indeterminate], [false, true]);
    assert.deepEqual(withAttr(some.children[0], 'data-item-pick').map((n) => n.checked), [true, false, false]);
    assert.equal(oneByClass(some.children[1], 'act-delete').disabled, true);

    const full = draw({ itemPicked: { '/a\nd-1': true, '/a\nd-2': true, '/a\nd-3': true } }).children[0];
    const fullAll = withAttr(full, 'data-item-pick-all')[0];
    assert.deepEqual([fullAll.checked, fullAll.indeterminate], [true, false]);
  });

  test('a filter with no match hides the controls and keeps both chip rows', () => {
    const box = draw({ deferredSeverity: 'info' }).children[0];
    assert.equal(byClass(box, 'act-tools').length, 0);
    assert.equal(byClass(box, 'act-filter').length, 2);
    assert.equal(oneByClass(box, 'generic-line').textContent, 'No deferred items match this filter');
  });
});

describe('app.js tab wiring', () => {
  const app = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');

  test('app.js count loop skips setup and stats', () => {
    const at = app.indexOf('view.TAB_NAMES.forEach(function (name) {');
    assert.ok(at >= 0, 'app.js has no count loop');
    const loop = app.slice(at, app.indexOf('});', at));
    assert.ok(loop.includes("if (name !== 'setup' && name !== 'stats') tabs[name].count.textContent"));
  });

  test('app.js hides the filter bar on setup and stats', () => {
    const at = app.indexOf("document.querySelector('.filter-bar').hidden");
    assert.ok(at >= 0, 'app.js has no filter bar toggle');
    const line = app.slice(at, app.indexOf(';', at));
    assert.ok(line.includes("name === 'setup' || name === 'stats'"));
    assert.ok(!line.includes('research'), 'the Research tab keeps the filter bar');
  });

  test('every tab of TAB_NAMES has an entry in the tabs map', () => {
    for (const name of view.TAB_NAMES) {
      assert.ok(app.includes(`  ${name}: { tab: byId('tab-${name}')`), name);
    }
  });
});

describe('app.js selection wiring', () => {
  const app = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');
  // The source text from the first use of from up to the next use of to.
  function between(from, to) {
    const start = app.indexOf(from);
    assert.ok(start >= 0, `app.js has no ${from}`);
    return app.slice(start, app.indexOf(to, start));
  }

  test('a change of a filter or of the scope clears the selection', () => {
    assert.ok(between('function applyScope(', '\n}\n').includes('ui.itemPicked = {};'));
    for (const name of ['ui.deferredPriority = ', 'ui.deferredSeverity = ']) {
      assert.ok(between(name, '}').includes('ui.itemPicked = {'), name);
    }
  });

  test('render prunes the selection before the draw, whatever tab is open', () => {
    const r = between('function render(', '\n}\n');
    assert.ok(r.indexOf('view.prunePicked(') >= 0);
    assert.ok(r.indexOf('view.prunePicked(') < r.indexOf('view.panelsToDraw('));
  });

  test('focusKeyOf and restoreFocus know each new control', () => {
    for (const attr of ['data-act-severity', 'data-item-pick', 'data-item-pick-all', 'data-item-delete']) {
      assert.ok(between('function focusKeyOf(', '\n}\n').includes(`hasAttribute('${attr}')`), attr);
      assert.ok(between('function restoreFocus(', '\n}\n').includes(`[${attr}]`), attr);
    }
  });
});

// --- Status menu and History delete: requests, grouping, pairing, and question ---

// The data-hist-pick key of a History row: repo root, kind, branch and end time.
const histKey = (repo, kind, branch, endedAt) => [repo, kind, branch, endedAt].join('\n');

describe('preplanStatusRequest', () => {
  test('builds the POST to /api/preplan-status: token header, JSON type, and the repo, slug and status', () => {
    const req = view.preplanStatusRequest('tok', '/r', 'zeta', 'paused');
    assert.equal(req.method, 'POST');
    assert.equal(req.url, '/api/preplan-status');
    assert.equal(req.headers['X-Sdlc-Token'], 'tok');
    assert.equal(req.headers['Content-Type'], 'application/json');
    assert.deepEqual(JSON.parse(req.body), { repo: '/r', slug: 'zeta', status: 'paused' });
  });

  test('returns null for an empty token, repo, slug, or status', () => {
    assert.equal(view.preplanStatusRequest('', '/r', 'zeta', 'paused'), null);
    assert.equal(view.preplanStatusRequest('tok', '', 'zeta', 'paused'), null);
    assert.equal(view.preplanStatusRequest('tok', '/r', '', 'paused'), null);
    assert.equal(view.preplanStatusRequest('tok', '/r', 'zeta', ''), null);
  });
});

describe('waitDismissRequest', () => {
  const question = { kind: 'question', sessionId: 'sess-1', toolUseId: 'toolu_01', branch: 'main' };
  const permission = { kind: 'permission', sessionId: 'sess-2', toolUseId: '', branch: 'main' };

  test('builds the POST to /api/wait-dismiss: token header, JSON type, and the four body fields of the server', () => {
    const req = view.waitDismissRequest('tok', '/r', question);
    assert.equal(req.method, 'POST');
    assert.equal(req.url, '/api/wait-dismiss');
    assert.equal(req.headers['X-Sdlc-Token'], 'tok');
    assert.equal(req.headers['Content-Type'], 'application/json');
    assert.deepEqual(JSON.parse(req.body), { repo: '/r', kind: 'question', sessionId: 'sess-1', toolUseId: 'toolu_01' });
  });

  test('a permission wait sends an empty toolUseId', () => {
    const req = view.waitDismissRequest('tok', '/r', permission);
    assert.deepEqual(JSON.parse(req.body), { repo: '/r', kind: 'permission', sessionId: 'sess-2', toolUseId: '' });
  });

  test('a missing toolUseId is sent as an empty string', () => {
    const req = view.waitDismissRequest('tok', '/r', { kind: 'permission', sessionId: 'sess-2' });
    assert.equal(JSON.parse(req.body).toolUseId, '');
  });

  test('sends the four fields and nothing else', () => {
    const req = view.waitDismissRequest('tok', '/r', Object.assign({ header: 'H', text: 'T', askedAt: 'A' }, question));
    assert.deepEqual(Object.keys(JSON.parse(req.body)).sort(), ['kind', 'repo', 'sessionId', 'toolUseId']);
  });

  test('returns null for an empty token or repo, or a wait with no kind or sessionId', () => {
    assert.equal(view.waitDismissRequest('', '/r', question), null);
    assert.equal(view.waitDismissRequest('tok', '', question), null);
    assert.equal(view.waitDismissRequest('tok', '/r', null), null);
    assert.equal(view.waitDismissRequest('tok', '/r', undefined), null);
    assert.equal(view.waitDismissRequest('tok', '/r', { kind: '', sessionId: 'sess-1', toolUseId: 'toolu_01' }), null);
    assert.equal(view.waitDismissRequest('tok', '/r', { kind: 'question', sessionId: '', toolUseId: 'toolu_01' }), null);
  });

  test('the body field names are the JSON tags of waitDismissRequest in server.go', () => {
    const source = fs.readFileSync(path.join(__dirname, '../server.go'), 'utf8');
    const block = source.match(/type waitDismissRequest struct \{([^}]*)\}/);
    assert.ok(block, 'server.go has no waitDismissRequest struct');
    const tags = [...block[1].matchAll(/json:"([A-Za-z]+)"/g)].map((m) => m[1]).sort();
    const req = view.waitDismissRequest('tok', '/r', question);
    assert.deepEqual(Object.keys(JSON.parse(req.body)).sort(), tags);
  });
});

describe('historyDeleteRequest', () => {
  test('builds the POST to /api/history-delete: token header, JSON type, the repo, and the rows', () => {
    const rows = [
      { kind: 'ship', branch: 'feat/a', endedAt: '2026-10-08T14:00:00Z' },
      { kind: 'plan', branch: '', endedAt: '2026-10-08T10:00:00Z' },
    ];
    const req = view.historyDeleteRequest('tok', '/a', rows);
    assert.equal(req.method, 'POST');
    assert.equal(req.url, '/api/history-delete');
    assert.equal(req.headers['X-Sdlc-Token'], 'tok');
    assert.equal(req.headers['Content-Type'], 'application/json');
    assert.deepEqual(JSON.parse(req.body), { repo: '/a', rows });
  });

  test('sends the three key fields of a row and nothing else', () => {
    const req = view.historyDeleteRequest('tok', '/a', [{ kind: 'ship', branch: 'b', endedAt: 'T', repo: '/a', extra: 1 }]);
    assert.deepEqual(JSON.parse(req.body).rows, [{ kind: 'ship', branch: 'b', endedAt: 'T' }]);
  });

  test('returns null for an empty token or repo, or for no rows', () => {
    const rows = [{ kind: 'ship', branch: 'b', endedAt: 'T' }];
    assert.equal(view.historyDeleteRequest('', '/a', rows), null);
    assert.equal(view.historyDeleteRequest('tok', '', rows), null);
    assert.equal(view.historyDeleteRequest('tok', '/a', []), null);
    assert.equal(view.historyDeleteRequest('tok', '/a', null), null);
  });
});

describe('historyPicksByRepo', () => {
  test('gives one entry for each repo, in key order, with the rows of that repo', () => {
    const keys = [
      histKey('/a', 'ship', 'feat/a', 'T1'),
      histKey('/b', 'execute', 'fix/b', 'T2'),
      histKey('/a', 'plan', 'main', 'T3'),
    ];
    assert.deepEqual(view.historyPicksByRepo(keys), [
      { repo: '/a', rows: [{ kind: 'ship', branch: 'feat/a', endedAt: 'T1' }, { kind: 'plan', branch: 'main', endedAt: 'T3' }] },
      { repo: '/b', rows: [{ kind: 'execute', branch: 'fix/b', endedAt: 'T2' }] },
    ]);
  });

  test('a repeated key adds one row', () => {
    const key = histKey('/a', 'ship', 'feat/a', 'T1');
    assert.deepEqual(view.historyPicksByRepo([key, key]), [{ repo: '/a', rows: [{ kind: 'ship', branch: 'feat/a', endedAt: 'T1' }] }]);
  });

  test('an empty branch stays an empty string', () => {
    assert.deepEqual(view.historyPicksByRepo([histKey('/a', 'plan', '', 'T1')]),
      [{ repo: '/a', rows: [{ kind: 'plan', branch: '', endedAt: 'T1' }] }]);
  });

  test('a key with no four parts adds nothing; no keys give no entry', () => {
    assert.deepEqual(view.historyPicksByRepo(['/a\nship\nT1', '', null, 5]), []);
    assert.deepEqual(view.historyPicksByRepo([]), []);
    assert.deepEqual(view.historyPicksByRepo(null), []);
  });
});

describe('pairedShipCount', () => {
  const T_PLAN = '2026-10-08T10:00:00Z';
  const T_SHIP = '2026-10-08T14:00:00Z';
  const snapshot = { repos: [
    { root: '/a', name: 'a', history: [
      { kind: 'plan', branch: 'feat/a', endedAt: T_PLAN },
      { kind: 'ship', branch: 'feat/a', endedAt: T_SHIP, planPaired: true, planEndedAt: T_PLAN },
      // The same branch and plan time in another repo is another plan row.
      { kind: 'plan', branch: 'feat/c', endedAt: '2026-10-07T10:00:00Z' },
      { kind: 'ship', branch: 'feat/c', endedAt: '2026-10-07T12:00:00Z', planPaired: true, planEndedAt: '2026-10-07T10:00:00Z' },
      { kind: 'ship', branch: 'other', endedAt: T_SHIP, planPaired: true, planEndedAt: T_PLAN },
      { kind: 'ship', branch: 'feat/a', endedAt: '2026-10-09T14:00:00Z', planStartedAt: T_PLAN },
    ] },
    { root: '/b', name: 'b', history: [
      { kind: 'ship', branch: 'feat/a', endedAt: T_SHIP, planPaired: true, planEndedAt: T_PLAN },
    ] },
  ] };
  const planKey = histKey('/a', 'plan', 'feat/a', T_PLAN);
  const shipKey = histKey('/a', 'ship', 'feat/a', T_SHIP);

  test('a selected plan row counts the planPaired ship rows of its repo and branch with its end time', () => {
    assert.equal(view.pairedShipCount(snapshot, [planKey]), 1);
  });

  test('a ship row that is selected too does not count', () => {
    assert.equal(view.pairedShipCount(snapshot, [planKey, shipKey]), 0);
  });

  test('a selected ship row alone, and a row of another kind with the same branch and time, count nothing', () => {
    assert.equal(view.pairedShipCount(snapshot, [shipKey]), 0);
    assert.equal(view.pairedShipCount(snapshot, [histKey('/a', 'execute', 'feat/a', T_PLAN)]), 0);
  });

  test('two selected plan rows count the ship row of each', () => {
    assert.equal(view.pairedShipCount(snapshot, [planKey, histKey('/a', 'plan', 'feat/c', '2026-10-07T10:00:00Z')]), 2);
  });

  test('a snapshot with no repos or history, and an empty selection, count 0', () => {
    assert.equal(view.pairedShipCount(null, [planKey]), 0);
    assert.equal(view.pairedShipCount({ repos: [{ root: '/a' }] }, [planKey]), 0);
    assert.equal(view.pairedShipCount(snapshot, []), 0);
  });
});

describe('historyDeleteQuestion', () => {
  const ONE = 'Delete 1 run from the history?\nThis removes the rows from .sdlc-v2/history/runs.jsonl for good. The History tab and the run times lose them.';
  const THREE = 'Delete 3 runs from the history?\nThis removes the rows from .sdlc-v2/history/runs.jsonl for good. The History tab and the run times lose them.';

  test('1 run, no paired ship row: the draft text', () => {
    assert.equal(view.historyDeleteQuestion(1, 0), ONE);
  });

  test('3 runs, no paired ship row: the draft text with the plural noun', () => {
    assert.equal(view.historyDeleteQuestion(3, 0), THREE);
  });

  test('3 runs, 1 paired ship row: one more last line in the singular', () => {
    assert.equal(view.historyDeleteQuestion(3, 1), THREE + '\n1 ship row loses its plan time.');
  });

  test('3 runs, 2 paired ship rows: one more last line in the plural', () => {
    assert.equal(view.historyDeleteQuestion(3, 2), THREE + '\n2 ship rows lose their plan time.');
  });
});

describe('render status menu and History pick controls', () => {
  const T_PLAN = '2026-10-08T10:00:00Z';
  const repos = [
    { root: '/a', name: 'a', history: [
      { kind: 'ship', branch: 'feat/a', outcome: 'success', endedAt: '2026-10-08T14:00:00Z', durationMs: 2460000,
        planStartedAt: '2026-10-08T09:00:00Z', planDurationMs: 3600000, totalMs: 18000000, planPaired: true, planEndedAt: T_PLAN },
      { kind: 'plan', branch: 'feat/a', outcome: 'done', endedAt: T_PLAN, durationMs: 3600000, totalMs: 3600000 },
    ] },
    { root: '/b', name: 'b', history: [
      { kind: 'execute', branch: '', outcome: 'partial', endedAt: '2026-10-08T12:00:00Z', durationMs: 3720000, totalMs: 3720000 },
    ] },
  ];
  const now = Date.parse('2026-10-08T14:30:00Z');
  const rowsOf = (panel) => findAll(oneByClass(panel, 'hist'), (n) => n.tagName === 'tbody')[0].children;
  const picksOf = (panel) => findAll(panel, (n) => 'data-hist-pick' in n.attrs);
  const history = (ui) => render.historyTable(fakeDoc(), view, repos, new Set(), now, 'UTC', ui);

  test('each History row has a checkbox whose data-hist-pick is the key: repo root, kind, branch, end time', () => {
    const panel = history();
    const boxes = picksOf(panel);
    assert.deepEqual(boxes.map((b) => b.attrs['data-hist-pick']), [
      histKey('/a', 'ship', 'feat/a', '2026-10-08T14:00:00Z'),
      histKey('/b', 'execute', '', '2026-10-08T12:00:00Z'),
      histKey('/a', 'plan', 'feat/a', T_PLAN),
    ]);
    for (const b of boxes) {
      assert.equal(b.tagName, 'input');
      assert.equal(b.attrs.type, 'checkbox');
      assert.equal(b.className, 'hist-pick');
    }
  });

  test('every key of a checkbox maps back to its row through historyPicksByRepo', () => {
    const keys = picksOf(history()).map((b) => b.attrs['data-hist-pick']);
    assert.deepEqual(view.historyPicksByRepo(keys), [
      { repo: '/a', rows: [
        { kind: 'ship', branch: 'feat/a', endedAt: '2026-10-08T14:00:00Z' },
        { kind: 'plan', branch: 'feat/a', endedAt: T_PLAN },
      ] },
      { repo: '/b', rows: [{ kind: 'execute', branch: '', endedAt: '2026-10-08T12:00:00Z' }] },
    ]);
  });

  test('the head holds the select-all box; with nothing picked the count text asks for rows and Delete is off', () => {
    const panel = history();
    const all = findAll(panel, (n) => 'data-hist-pick-all' in n.attrs);
    assert.equal(all.length, 1);
    assert.equal(all[0].className, 'hist-pick');
    assert.equal(all[0].checked, false);
    assert.equal(all[0].indeterminate, false);
    assert.equal(textOf(oneByClass(panel, 'hist-picked')), 'Select rows to delete them');
    const del = oneByClass(panel, 'hist-delete');
    assert.equal(del.tagName, 'button');
    assert.ok('data-hist-delete' in del.attrs);
    assert.equal(del.disabled, true);
  });

  test('a picked row is checked and counted; select-all shows the middle state, then the full state', () => {
    const ui = Object.assign(view.defaultUi(), { historyPicked: { [histKey('/a', 'plan', 'feat/a', T_PLAN)]: true } });
    const panel = history(ui);
    assert.deepEqual(picksOf(panel).map((b) => b.checked), [false, false, true]);
    assert.equal(textOf(oneByClass(panel, 'hist-picked')), '1 selected');
    assert.ok(!oneByClass(panel, 'hist-delete').disabled);
    const all = findAll(panel, (n) => 'data-hist-pick-all' in n.attrs)[0];
    assert.equal(all.checked, false);
    assert.equal(all.indeterminate, true);
    assert.deepEqual(rowsOf(panel).map((r) => r.className), ['', '', 'picked']);

    const everyKey = picksOf(panel).map((b) => b.attrs['data-hist-pick']);
    const full = history(Object.assign(view.defaultUi(), { historyPicked: Object.fromEntries(everyKey.map((k) => [k, true])) }));
    const fullAll = findAll(full, (n) => 'data-hist-pick-all' in n.attrs)[0];
    assert.equal(textOf(oneByClass(full, 'hist-picked')), '3 selected');
    assert.equal(fullAll.checked, true);
    assert.equal(fullAll.indeterminate, false);
  });

  test('ui.historyDeleted hides no row: the rows follow the snapshot', () => {
    const ui = Object.assign(view.defaultUi(), {
      historyDeleted: { [histKey('/a', 'plan', 'feat/a', T_PLAN)]: true },
    });
    assert.equal(rowsOf(history(ui)).length, 3);
  });

  const ppRepos = [{ root: '/a', name: 'a', preplans: [
    { slug: 'zeta', topic: 'Zeta topic', status: 'in progress', path: '.sdlc-v2/preplan/zeta.md', updatedAt: '2026-10-08T10:00:00Z' },
  ] }];

  test('the status menu names its topic in data-pp-set and its repo in data-repo', () => {
    const panel = render.preplanPanel(fakeDoc(), view, ppRepos, new Set());
    const menu = oneByClass(panel, 'pp-menu');
    assert.equal(menu.tagName, 'select');
    assert.equal(menu.attrs['data-pp-set'], 'zeta');
    assert.equal(menu.attrs['data-repo'], '/a');
    assert.deepEqual(menu.children.map((o) => o.value), view.PREPLAN_STATUSES);
  });

  test('ui.preplanEdits changes no status: the menu shows the status of the snapshot', () => {
    const ui = Object.assign(view.defaultUi(), { preplanEdits: { '/a\nzeta': 'paused' } });
    const panel = render.preplanPanel(fakeDoc(), view, ppRepos, new Set(), ui);
    const menu = oneByClass(panel, 'pp-menu');
    assert.deepEqual(menu.children.filter((o) => o.selected).map((o) => o.value), ['in progress']);
    const row = findAll(oneByClass(panel, 'pp'), (n) => n.tagName === 'tbody')[0].children[0];
    assert.equal(oneByClass(row, 'pp-status').className, 'pp-status pp-set pp-progress');
  });
});

describe('static files', () => {
  test('no design-preview marker is left in the page files', () => {
    const dir = path.join(__dirname, '../static');
    for (const name of fs.readdirSync(dir).filter((n) => /\.(js|css|html)$/.test(n))) {
      const text = fs.readFileSync(path.join(dir, name), 'utf8');
      assert.doesNotMatch(text, /design preview|\(D[0-9]\)/i, name);
    }
  });
});

describe('deletePrompt', () => {
  const preplan = (status) => ({ kind: 'preplan', repo: '/r', key: { slug: 'a' }, label: 'A topic', path: '.sdlc-v2/preplan/a.md', status });

  test('preplan', () => {
    assert.equal(view.deletePrompt(preplan('paused')),
      'Delete preplan "A topic"?\nThis deletes the topic file: .sdlc-v2/preplan/a.md\nYou cannot undo this.');
  });

  test('preplan, status in progress, adds the session line', () => {
    assert.equal(view.deletePrompt(preplan('in progress')),
      'Delete preplan "A topic"?\nThis deletes the topic file: .sdlc-v2/preplan/a.md\nYou cannot undo this.' +
      '\nA preplan session can still use this topic file.');
  });

  test('only in progress gets the session line', () => {
    for (const status of ['paused', 'ready for plan', 'archived', '']) {
      assert.ok(!view.deletePrompt(preplan(status)).includes('session'), status);
    }
  });

  test('a null target or an unknown kind gives an empty text', () => {
    assert.equal(view.deletePrompt(null), '');
    assert.equal(view.deletePrompt({ kind: 'run', label: 'x' }), '');
    assert.equal(view.deletePrompt({ kind: 'item', label: 'x' }), '');
  });
});

describe('render emptyState', () => {
  const cases = [
    ['none-in-scope', undefined, 'No pipelines for the selected repos.'],
    ['no-deferred', undefined, 'No open deferred items.'],
    ['no-learnings', undefined, 'No learnings.'],
    ['no-history', undefined, 'No finished runs for the selected repos.'],
    ['no-history-outcome', undefined, 'No runs match this filter'],
    ['no-pipelines', view.emptyText({ repos: [] }), view.emptyText({ repos: [] })],
    ['repo-error', { name: 'app', error: 'open state: permission denied' }, 'Cannot read app: open state: permission denied'],
    ['repo-warning', { name: 'app', warning: 'preplan folder not read: permission denied' }, 'Warning for app: preplan folder not read: permission denied'],
    ['no-deferred-priority', undefined, 'No deferred items match this filter'],
    ['no-preplans', undefined, 'No preplans'],
    ['no-preplans-status', undefined, 'No preplans match this filter'],
  ];
  for (const [kind, detail, want] of cases) {
    test(`${kind} has its own text`, () => {
      const line = render.emptyState(fakeDoc(), kind, detail);
      assert.equal(line.tagName, 'p');
      assert.equal(line.className, 'generic-line');
      assert.equal(line.attrs['data-empty'], kind);
      assert.equal(line.textContent, want);
      assert.equal(line.children.length, 0);
    });
  }

  test('no-pipelines takes its text from view.emptyText', () => {
    assert.match(render.emptyState(fakeDoc(), 'no-pipelines', view.emptyText({ repos: [] })).textContent, /Nothing is running/);
  });
});

// --- render.js: tiles and the History table --------------------------------------

const FIXTURE = JSON.parse(fs.readFileSync(path.join(__dirname, 'snapshot.fixture.json'), 'utf8'));
const FIXTURE_NOW = Date.parse(FIXTURE.generatedAt);

function fixtureRepo(name) {
  const repo = FIXTURE.repos.find((r) => r.name === name);
  assert.ok(repo, `fixture has no repo ${name}`);
  return repo;
}

function fixturePipeline(repoName, match) {
  const p = fixtureRepo(repoName).pipelines.find(match);
  assert.ok(p, `fixture repo ${repoName} has no matching pipeline`);
  return p;
}

function fixtureBlock(repoName, match, state) {
  const repo = fixtureRepo(repoName);
  const p = fixturePipeline(repoName, match);
  const s = Object.assign({ collapsed: false, closed: {}, now: FIXTURE_NOW, tz: 'UTC' }, state);
  return render.pipelineBlock(fakeDoc(), view, repo, p, s);
}

// The tiles of a block. The end group of instructions is a div, not a tile, so it is left out.
function tilesOf(block) {
  return oneByClass(block, 'step-detail').children.filter((c) => !classesOf(c).includes('end-group'));
}

function tileByName(block, name) {
  return tilesOf(block).find((t) => t.attrs['data-section'] === name);
}

function stepOf(p, name) {
  return p.steps.find((s) => s.name === name);
}

const SHIP = (p) => p.kind === 'ship';
const PLAN = (p) => p.kind === 'plan';
const EXECUTE = (p) => p.kind === 'execute';
const REVIEW = (p) => p.kind === 'review';

// --- The Activity tab Preplans box -----------------------------------------------

// The fixture topic files in fixture order: one repo, three rows.
const FIXTURE_PREPLAN_SLUGS = ['user-config-autostart', 'dashboard-life-cycle-controls', 'review-dimension-cap'];

// The preplanSummaryItems entry of one fixture topic file.
function summaryItem(slug) {
  const item = view.preplanSummaryItems(FIXTURE.repos, new Set()).find((i) => i.slug === slug);
  assert.ok(item, `fixture has no topic file ${slug}`);
  return item;
}

const summaryLine = (slug, extra) => view.preplanSummaryLine(Object.assign({}, summaryItem(slug), extra), 'UTC');

describe('preplanSummaryLine', () => {
  test('preplanSummaryLine: full row', () => {
    const line = view.preplanSummaryLine(summaryItem('user-config-autostart'), 'UTC');
    assert.equal(
      line.meta,
      'live 3 · kept 1 · dropped 1 · checked ' + view.dateLabel('2026-10-08T13:58:00Z', 'UTC') + ' · 1 open questions · gaps: none · cut set'
    );
    assert.equal(
      line.title,
      'user config autostart · in progress · ' + view.dateLabel('2026-10-08T14:05:00Z', 'UTC') + ' · ' + fixtureRepo('sdlc-plugin').name
    );
    assert.equal(line.goal, 'Start the dashboard when the user logs in.');
  });

  test('preplanSummaryLine: no goal', () => {
    assert.equal(summaryLine('review-dimension-cap').goal, 'No goal yet');
  });

  test('preplanSummaryLine: gaps none', () => {
    assert.ok(summaryLine('user-config-autostart').meta.includes('gaps: none'));
  });

  test('preplanSummaryLine: gaps named', () => {
    const meta = summaryLine('review-dimension-cap').meta;
    assert.ok(meta.includes('gaps: Flows'));
    assert.ok(meta.includes('cut not set'));
    assert.ok(!meta.includes('gaps: none'));
    // Two names are joined by a comma and a space.
    assert.ok(summaryLine('review-dimension-cap', { gaps: ['Flows', 'Risks'] }).meta.includes('gaps: Flows, Risks'));
  });

  test('preplanSummaryLine: unread fields', () => {
    const meta = summaryLine('dashboard-life-cycle-controls').meta;
    assert.ok(meta.includes('proposals unreadable'));
    assert.ok(meta.includes('check unreadable'));
    assert.ok(meta.includes('cut unreadable'));
    // An unread field shows no value: not 0, and not an empty date.
    assert.ok(!meta.includes('live 0'));
    assert.ok(!meta.includes('checked'));
    assert.ok(!meta.includes('cut not set'));
    // The fields that are read keep their text.
    assert.ok(meta.includes('0 open questions'));
    assert.ok(meta.includes('gaps: none'));
    // An unread check is not a topic that was never checked.
    assert.ok(!meta.includes('not checked'));
  });

  test('preplanSummaryLine: never checked', () => {
    // No check time and lastCheck not unread: the topic file has no check line yet.
    const meta = summaryLine('user-config-autostart', { lastCheckAt: '', unread: [] }).meta;
    assert.ok(meta.includes('live 3 · kept 1 · dropped 1 · not checked · '), meta);
    assert.ok(!meta.includes('· checked '), meta);
    assert.ok(!meta.includes('unreadable'), meta);
  });

  test('preplanSummaryLine: goal unread', () => {
    // The row has a goal, and unread wins over it.
    const item = summaryItem('user-config-autostart');
    assert.notEqual(item.goal, '');
    assert.equal(summaryLine('user-config-autostart', { unread: ['goal'] }).goal, 'goal unreadable');
  });

  test('preplanSummaryLine: questions and gaps unread', () => {
    const meta = summaryLine('user-config-autostart', { unread: ['openQuestions', 'gaps'] }).meta;
    assert.ok(meta.includes('open questions unreadable'));
    assert.ok(meta.includes('gaps unreadable'));
    assert.ok(!meta.includes('1 open questions'));
    assert.ok(!meta.includes('gaps: none'));
    // A part that is not unread keeps its text.
    assert.ok(meta.startsWith('live 3 · kept 1 · dropped 1 · checked '));
    assert.ok(meta.endsWith(' · cut set'));
  });

  test('preplanSummaryLine: the cut shows set or not set, and not set for another value', () => {
    assert.ok(summaryLine('user-config-autostart', { smallestCut: 'set' }).meta.endsWith(' · cut set'));
    assert.ok(summaryLine('user-config-autostart', { smallestCut: 'not set' }).meta.endsWith(' · cut not set'));
    assert.ok(summaryLine('user-config-autostart', { smallestCut: '' }).meta.endsWith(' · cut not set'));
  });

  test('preplanSummaryLine: the title drops an empty status and date, and falls back to the slug', () => {
    const item = view.preplanSummaryItems([{ root: '/r', preplans: [{ slug: 'only-slug' }] }], new Set())[0];
    assert.equal(view.preplanSummaryLine(item, 'UTC').title, 'only-slug');
    const named = Object.assign({}, item, { topic: 'A topic', status: 'paused' });
    assert.equal(view.preplanSummaryLine(named, 'UTC').title, 'A topic · paused');
  });
});

// The collector source that holds the unread names and the cut values of a preplan row.
const GO_FILE = path.join(__dirname, '..', '..', '..', 'tools', 'dashboard_preplans.go');

describe('preplanSummaryLine: the repo in the title', () => {
  // The same topic file in two repos.
  const topic = { slug: 'same', topic: 'same topic', status: 'paused', updatedAt: '2026-10-08T10:00:00Z' };
  const repos = [
    { root: '/a', name: 'alpha', preplans: [topic] },
    { root: '/b', name: 'beta', preplans: [topic] },
  ];

  test('preplanSummaryLine: two repos with the same topic give titles that differ by repo', () => {
    const [a, b] = view.preplanSummaryItems(repos, new Set()).map((item) => view.preplanSummaryLine(item, 'UTC').title);
    const when = view.dateLabel(topic.updatedAt, 'UTC');
    assert.equal(a, 'same topic · paused · ' + when + ' · alpha');
    assert.equal(b, 'same topic · paused · ' + when + ' · beta');
    assert.notEqual(a, b);
  });

  test('preplanSummaryLine: the repo name is the last part of the title, and a repo with no name adds no trailing separator', () => {
    const [item] = view.preplanSummaryItems([{ root: '/n', name: 'named', preplans: [{ slug: 's', topic: 'T', status: 'paused' }] }], new Set());
    assert.equal(view.preplanSummaryLine(item, 'UTC').title, 'T · paused · named');
    const [noName] = view.preplanSummaryItems([{ root: '/n', preplans: [{ slug: 's', topic: 'T', status: 'paused' }] }], new Set());
    assert.equal(view.preplanSummaryLine(noName, 'UTC').title, 'T · paused');
  });
});

describe('preplan unread names', () => {
  // The string constants dashboardPreplanUnread* of the collector.
  const goNames = () => {
    const source = fs.readFileSync(GO_FILE, 'utf8');
    return Array.from(source.matchAll(/^\s*dashboardPreplanUnread\w+\s*=\s*"(\w+)"/gm), (m) => m[1]);
  };
  // The text of the part that each name replaces, and the text of the same part when it is read.
  const PARTS = {
    goal: { label: 'goal unreadable', read: 'Start the dashboard when the user logs in.' },
    proposals: { label: 'proposals unreadable', read: 'live 3 · kept 1 · dropped 1' },
    smallestCut: { label: 'cut unreadable', read: 'cut set' },
    lastCheck: { label: 'check unreadable', read: 'checked ' },
    openQuestions: { label: 'open questions unreadable', read: '1 open questions' },
    gaps: { label: 'gaps unreadable', read: 'gaps: none' },
  };

  test('the names of the label table equal the Go constants of dashboard_preplans.go', () => {
    const names = goNames();
    assert.equal(names.length, 6, `found ${names.length} constants in ${GO_FILE}`);
    assert.deepEqual(Object.keys(view.PREPLAN_UNREAD_LABELS).sort(), names.slice().sort());
    assert.deepEqual(Object.keys(PARTS).sort(), names.slice().sort());
  });

  test('the label table maps each name to its label', () => {
    const want = {};
    Object.keys(PARTS).forEach((name) => { want[name] = PARTS[name].label; });
    assert.deepEqual(view.PREPLAN_UNREAD_LABELS, want);
  });

  for (const name of Object.keys(PARTS)) {
    test(`unread ${name}: the row shows its label in place of the value`, () => {
      const line = summaryLine('user-config-autostart', { unread: [name] });
      const text = name === 'goal' ? line.goal : line.meta;
      const other = name === 'goal' ? line.meta : line.goal;
      assert.ok(text.includes(PARTS[name].label), text);
      assert.ok(!text.includes(PARTS[name].read), text);
      // The other line keeps the read values.
      assert.ok(!other.includes('unreadable'), other);
    });
  }

  test('a name that is not in the label table changes nothing', () => {
    const base = summaryLine('user-config-autostart');
    assert.deepEqual(summaryLine('user-config-autostart', { unread: ['bogus'] }), base);
  });
});

describe('preplan cut values', () => {
  // The values of the string constants dashboardPreplanCutSet and dashboardPreplanCutNotSet, by constant name.
  const goCutValues = (name) => {
    const source = fs.readFileSync(GO_FILE, 'utf8');
    return Array.from(source.matchAll(new RegExp('^\\s*' + name + '\\s*=\\s*"([^"]+)"', 'gm')), (m) => m[1]);
  };

  test('the collector defines each cut value one time', () => {
    assert.equal(goCutValues('dashboardPreplanCutSet').length, 1, 'dashboardPreplanCutSet in ' + GO_FILE);
    assert.equal(goCutValues('dashboardPreplanCutNotSet').length, 1, 'dashboardPreplanCutNotSet in ' + GO_FILE);
    assert.notEqual(goCutValues('dashboardPreplanCutSet')[0], goCutValues('dashboardPreplanCutNotSet')[0]);
  });

  test('the Go set value shows as cut set, and the Go not-set value shows as cut not set', () => {
    const [goSet] = goCutValues('dashboardPreplanCutSet');
    const [goNotSet] = goCutValues('dashboardPreplanCutNotSet');
    assert.ok(summaryLine('review-dimension-cap', { smallestCut: goSet }).meta.endsWith(' · cut set'));
    assert.ok(summaryLine('user-config-autostart', { smallestCut: goNotSet }).meta.endsWith(' · cut not set'));
  });
});

describe('preplanSummaryItems', () => {
  const other = { root: '/o', name: 'o', preplans: [{ slug: 'other-topic', topic: 'other topic', status: 'paused' }] };
  const repos = FIXTURE.repos.concat([other]);

  test('preplanSummaryItems: scope', () => {
    const fixtureRoot = fixtureRepo('sdlc-plugin').root;
    assert.deepEqual(view.preplanSummaryItems(repos, new Set([fixtureRoot])).map((i) => i.slug), FIXTURE_PREPLAN_SLUGS);
    assert.deepEqual(view.preplanSummaryItems(repos, new Set(['/o'])).map((i) => i.slug), ['other-topic']);
    assert.deepEqual(view.preplanSummaryItems(repos, new Set([fixtureRepo('identity-service').root])), []);
    // An empty scope keeps every repo, in the order of repos and then of repo.preplans.
    assert.deepEqual(view.preplanSummaryItems(repos, new Set()).map((i) => i.slug), FIXTURE_PREPLAN_SLUGS.concat(['other-topic']));
  });

  test('preplanSummaryItems: the item holds the summary fields of its row, and its repo', () => {
    const item = summaryItem('review-dimension-cap');
    const row = fixtureRepo('sdlc-plugin').preplans.find((p) => p.slug === 'review-dimension-cap');
    assert.equal(item.repo, fixtureRepo('sdlc-plugin'));
    assert.deepEqual(Object.keys(item).sort(), [
      'dropped', 'gaps', 'goal', 'kept', 'lastCheckAt', 'live', 'openQuestions', 'repo', 'slug', 'smallestCut', 'status',
      'topic', 'unread', 'updatedAt',
    ]);
    // This row holds live 2 and 0 for the other numbers. The next test gives each number its own value.
    assert.deepEqual(
      { live: item.live, kept: item.kept, dropped: item.dropped, openQuestions: item.openQuestions },
      { live: 2, kept: 0, dropped: 0, openQuestions: 0 }
    );
    assert.deepEqual(item.gaps, ['Flows']);
    assert.equal(item.lastCheckAt, row.lastCheckAt);
    assert.equal(item.updatedAt, row.updatedAt);
    assert.equal(item.smallestCut, 'not set');
    assert.equal(summaryItem('user-config-autostart').kept, 1);
    assert.equal(summaryItem('user-config-autostart').openQuestions, 1);
    assert.equal(summaryItem('user-config-autostart').dropped, 1);
    assert.deepEqual(summaryItem('dashboard-life-cycle-controls').unread, ['proposals', 'smallestCut', 'lastCheck']);
  });

  test('preplanSummaryItems: each number has its own field and its own place in the meta line', () => {
    const row = { slug: 'numbers', topic: 'numbers', live: 5, kept: 2, dropped: 3, openQuestions: 4, lastCheckAt: '2026-10-08T13:58:00Z' };
    const [item] = view.preplanSummaryItems([{ root: '/n', preplans: [row] }], new Set());
    assert.equal(item.live, 5);
    assert.equal(item.kept, 2);
    assert.equal(item.dropped, 3);
    assert.equal(item.openQuestions, 4);
    const meta = view.preplanSummaryLine(item, 'UTC').meta;
    assert.ok(meta.startsWith('live 5 · kept 2 · dropped 3 · '), meta);
    assert.ok(meta.includes(' · 4 open questions · '), meta);
  });

  test('preplanSummaryItems: missing keys', () => {
    const [item] = view.preplanSummaryItems([{ root: '/r', preplans: [{ slug: 'bare' }] }], new Set());
    assert.deepEqual(item.gaps, []);
    assert.deepEqual(item.unread, []);
    assert.deepEqual([item.live, item.kept, item.dropped, item.openQuestions], [0, 0, 0, 0]);
    assert.deepEqual([item.goal, item.lastCheckAt, item.smallestCut, item.topic, item.status, item.updatedAt], ['', '', '', '', '', '']);
    assert.equal(item.slug, 'bare');
  });

  test('preplanSummaryItems: a value of the wrong type falls back, and a null row or a missing list gives no item', () => {
    const [item] = view.preplanSummaryItems([{ root: '/r', preplans: [
      { slug: 's', live: '3', kept: NaN, goal: 7, gaps: 'Flows', unread: [1, 'goal'] },
      null,
    ] }], new Set());
    assert.equal(item.live, 0);
    assert.equal(item.kept, 0);
    assert.equal(item.goal, '');
    assert.deepEqual(item.gaps, []);
    assert.deepEqual(item.unread, ['goal']);
    assert.deepEqual(view.preplanSummaryItems([{ root: '/c' }], new Set()), []);
    assert.deepEqual(view.preplanSummaryItems(undefined, new Set()), []);
  });

  test('view.js exports the Preplans box helpers, and the Activity count badge stays learnings plus deferred', () => {
    ['preplanSummaryItems', 'preplanSummaryLine'].forEach((name) => {
      assert.equal(typeof view[name], 'function', name);
    });
    const counts = view.scopedCounts(FIXTURE.repos, new Set());
    const activity = FIXTURE.repos.reduce((n, r) => n + (r.learnings || []).length + (r.deferred || []).length, 0);
    assert.equal(counts.preplans, 3);
    assert.equal(counts.activity, activity);
  });
});

describe('render activityPanel Preplans box', () => {
  const boxOf = (repos, scope) => {
    const grid = render.activityPanel(fakeDoc(), view, repos, scope || new Set());
    assert.equal(grid.children.length, 4);
    return grid.children[2];
  };

  test('activity: preplans box rows', () => {
    const box = boxOf(FIXTURE.repos);
    assert.equal(textOf(oneByClass(box, 'list-title')), 'Preplans (3)');
    const rows = byClass(box, 'act-preplan');
    assert.equal(rows.length, 3);
    assert.deepEqual(rows.map((r) => textOf(oneByClass(r, 'pp-name')).split(' · ')[0]), [
      'user config autostart', 'dashboard life cycle controls', 'review dimension cap',
    ]);
    const unreadRow = textOf(rows[1]);
    assert.ok(unreadRow.includes('proposals unreadable'), unreadRow);
    assert.ok(unreadRow.includes('Stop and restart the dashboard from the page.'), unreadRow);
    // Each row holds one div.act-main, and that div holds its three lines in order: title, goal and meta.
    rows.forEach((r) => {
      assert.equal(r.children.length, 1);
      assert.equal(r.children[0], oneByClass(r, 'act-main'));
      assert.deepEqual(r.children[0].children.map((c) => c.className), ['pp-name', 'act-text', 'act-meta']);
    });
    assert.equal(oneByClass(rows[0], 'act-text').textContent, 'Start the dashboard when the user logs in.');
    assert.ok(oneByClass(rows[0], 'act-meta').textContent.startsWith('live 3 · kept 1 · dropped 1 · checked '));
    assert.equal(oneByClass(rows[2], 'act-text').textContent, 'No goal yet');
  });

  test('activity: preplans box rows of two repos with the same topic show their repo', () => {
    const topic = { slug: 'same', topic: 'same topic', status: 'paused', updatedAt: '2026-10-08T10:00:00Z' };
    const box = boxOf([
      { root: '/a', name: 'alpha', preplans: [topic] },
      { root: '/b', name: 'beta', preplans: [topic] },
    ]);
    const titles = byClass(box, 'act-preplan').map((r) => oneByClass(r, 'pp-name').textContent);
    assert.equal(titles.length, 2);
    assert.ok(titles[0].startsWith('same topic · paused · '), titles[0]);
    assert.ok(titles[0].endsWith(' · alpha'), titles[0]);
    assert.ok(titles[1].endsWith(' · beta'), titles[1]);
    assert.notEqual(titles[0], titles[1]);
  });

  test('activity: preplans box is the third box, spans the grid row, and is not a button', () => {
    const box = boxOf(FIXTURE.repos);
    assert.equal(box.tagName, 'section');
    assert.deepEqual(classesOf(box), ['list-panel', 'act-wide']);
    assert.equal(oneByClass(box, 'list-title').tagName, 'h2');
    assert.equal(findAll(box, (n) => n.tagName === 'button').length, 0);
    assert.equal(findAll(box, (n) => n.attrs && n.attrs['data-detail'] !== undefined).length, 0);
    assert.deepEqual(byClass(box, 'act-preplan').map((r) => r.tagName), ['div', 'div', 'div']);
    // The first two boxes do not span the row.
    const grid = render.activityPanel(fakeDoc(), view, FIXTURE.repos, new Set());
    assert.equal(classesOf(grid.children[0]).includes('act-wide'), false);
    assert.equal(classesOf(grid.children[1]).includes('act-wide'), false);
  });

  test('activity: preplans box empty', () => {
    const box = boxOf([{ root: '/c', name: 'c' }]);
    assert.equal(textOf(oneByClass(box, 'list-title')), 'Preplans (0)');
    const line = oneByClass(box, 'generic-line');
    assert.equal(line.textContent, 'No preplans.');
    assert.equal(line.attrs['data-empty'], 'no-preplans-activity');
    assert.equal(byClass(box, 'act-preplan').length, 0);
  });

  test('activity: preplans box follows the scope', () => {
    const repos = FIXTURE.repos.concat([{ root: '/o', name: 'o', preplans: [{ slug: 'other-topic', topic: 'other topic' }] }]);
    assert.equal(textOf(oneByClass(boxOf(repos, new Set(['/o'])), 'list-title')), 'Preplans (1)');
    assert.equal(textOf(oneByClass(boxOf(repos, new Set([fixtureRepo('sdlc-plugin').root])), 'list-title')), 'Preplans (3)');
    assert.equal(textOf(oneByClass(boxOf(repos, new Set([fixtureRepo('identity-service').root])), 'list-title')), 'Preplans (0)');
  });

  test('activity: the text of a topic file goes in as text', () => {
    const hostile = '<img src=x onerror=alert(1)>';
    const box = boxOf([{ root: '/r', name: 'r', preplans: [{ slug: 'x', topic: '<b>t</b>', goal: hostile, gaps: [hostile] }] }]);
    const row = oneByClass(box, 'act-preplan');
    assert.equal(oneByClass(row, 'act-text').textContent, hostile);
    assert.ok(oneByClass(row, 'pp-name').textContent.startsWith('<b>t</b>'));
    assert.ok(oneByClass(row, 'act-meta').textContent.includes('gaps: ' + hostile));
    assert.equal(findAll(box, (n) => 'innerHTML' in n || 'outerHTML' in n).length, 0);
  });
});

describe('render tiles from the shared fixture', () => {
  // One check for each item of the fixture content table: each gives at least one node.
  const items = [
    ['repos: a failed run in one repo', () =>
      FIXTURE.repos.map((r) => r.pipelines.filter((p) => p.status === 'failed')).flat().map((p) =>
        oneByClass(render.blockHead(fakeDoc(), view, fixtureRepo('identity-service'), p, false, 0), 'pipe-status'))
        .filter((n) => n.textContent === 'failed')],
    ['ship: nested execute waves', () => byClass(tileByName(fixtureBlock('sdlc-plugin', SHIP), 'execute'), 'wave-block')],
    ['ship: review totals with unaccounted', () =>
      byClass(tileByName(fixtureBlock('sdlc-plugin', SHIP), 'review'), 'round-sum').filter((n) => /1 unaccounted/.test(n.textContent))],
    ['ship: plan station', () => byClass(tileByName(fixtureBlock('sdlc-plugin', SHIP), 'plan'), 'wave-block')],
    ['plan: explorers', () => byClass(tileByName(fixtureBlock('sdlc-plugin', PLAN), 'explore'), 'wave-block')],
    ['plan: rounds', () => byClass(tileByName(fixtureBlock('sdlc-plugin', PLAN), 'review'), 'round-n')],
    ['plan: setup guardrails line', () => byClass(tileByName(fixtureBlock('sdlc-plugin', PLAN), 'setup'), 'generic-line')],
    ['plan: review totals, repair limit flag, and answered findings', () => {
      const t = tileByName(fixtureBlock('payments-service', PLAN), 'review');
      return [...byClass(t, 'round-sum'), ...byClass(t, 'lens-chips'), ...byClass(t, 'find-row')];
    }],
    ['ship: commit result line', () => byClass(tileByName(fixtureBlock('identity-service', SHIP), 'commit'), 'generic-line')],
    ['standalone execute: waves', () =>
      tilesOf(fixtureBlock('payments-service', EXECUTE)).filter((t) => byClass(t, 'wave-block').length > 0)],
    ['standalone execute: queued tasks', () => byClass(tileByName(fixtureBlock('payments-service', EXECUTE), 'queued'), 'task-row')],
    ['standalone review: findings tile with a finding', () =>
      byClass(tileByName(fixtureBlock('payments-service', REVIEW), 'correctness'), 'dim-row')],
    ['standalone review: findings tile with none', () =>
      byClass(tileByName(fixtureBlock('payments-service', REVIEW), 'security'), 'generic-line')],
    ['stalled run: stalled issue', () =>
      byClass(tileByName(fixtureBlock('payments-service', EXECUTE), 'issues'), 'issue-path').filter((n) => /^last update /.test(n.textContent))],
    ['issues: one chip for each severity', () =>
      byClass(tileByName(fixtureBlock('sdlc-plugin', SHIP), 'issues'), 'sev')],
    ['harden step: track station only', () =>
      byClass(fixtureBlock('sdlc-plugin', SHIP), 'station').filter((n) => n.attrs.title === 'harden, in progress')],
    ['activity: session by sessionId', () => [tileByName(fixtureBlock('sdlc-plugin', SHIP), 'session')].filter(Boolean)],
    ['activity: session by branch fallback', () => [tileByName(fixtureBlock('payments-service', EXECUTE), 'session')].filter(Boolean)],
    ['history: rows in two repos', () =>
      findAll(render.historyTable(fakeDoc(), view, FIXTURE.repos, new Set(), FIXTURE_NOW, 'UTC'), (n) => n.tagName === 'tr')],
  ];
  for (const [name, nodes] of items) {
    test(`fixture item gives a node: ${name}`, () => {
      assert.ok(nodes().length >= 1);
    });
  }

  test('every pipeline: the details count is the number of tiles, each a details element with data-section', () => {
    for (const repo of FIXTURE.repos) {
      for (const p of repo.pipelines) {
        const block = render.pipelineBlock(fakeDoc(), view, repo, p, { collapsed: false, closed: {}, now: FIXTURE_NOW, tz: 'UTC' });
        const tiles = tilesOf(block);
        assert.equal(oneByClass(block, 'fold-count').textContent, String(tiles.length), p.id);
        for (const t of tiles) {
          assert.equal(t.tagName, 'details');
          assert.ok(t.attrs['data-section']);
          // data-section sits on the tile only, never on a child.
          assert.equal(findAll(t, (n) => n !== t && 'data-section' in n.attrs).length, 0);
        }
      }
    }
  });

  test('every node: no link, no href, no style, no inline handler', () => {
    const all = [];
    for (const repo of FIXTURE.repos) {
      for (const p of repo.pipelines) {
        all.push(...findAll(render.pipelineBlock(fakeDoc(), view, repo, p, { now: FIXTURE_NOW, tz: 'UTC' }), () => true));
      }
    }
    all.push(...findAll(render.historyTable(fakeDoc(), view, FIXTURE.repos, new Set(), FIXTURE_NOW, 'UTC'), () => true));
    assert.equal(all.filter((n) => n.tagName === 'a').length, 0);
    for (const n of all) {
      for (const k of Object.keys(n.attrs)) {
        assert.ok(k !== 'href' && k !== 'style' && !/^on/.test(k), `attribute ${k} on ${n.tagName}`);
      }
    }
  });

  test('tiles follow track order, then issues, then session; a step with no detail and no instruction gives no tile', () => {
    const block = fixtureBlock('sdlc-plugin', SHIP);
    assert.deepEqual(tilesOf(block).map((t) => t.attrs['data-section']), [
      'plan', 'execute', 'commit', 'review', 'received-review', 'harden', 'pr', 'issues', 'session',
    ]);
  });

  test('a ship execute tile: three waves, committed with the short sha, a task with no name shows its id only', () => {
    const p = fixturePipeline('sdlc-plugin', SHIP);
    const t = tileByName(fixtureBlock('sdlc-plugin', SHIP), 'execute');
    const waves = byClass(t, 'wave-block');
    assert.equal(waves.length, 3);
    assert.ok(classesOf(t).includes('wide'));
    const first = stepOf(p, 'execute').detail.waves[0];
    const badge = oneByClass(waves[0], 'commit-badge');
    assert.equal(badge.className, 'commit-badge committed');
    assert.equal(badge.textContent, 'committed ' + first.committedSha.slice(0, 7));
    assert.equal(badge.attrs.title, 'Wave commit ' + first.committedSha);
    assert.equal(waves[0].children[0].textContent, 'wave 1');
    assert.equal(oneByClass(waves[0], 'wave-count').textContent, '3/3');
    const noName = byClass(waves[2], 'task-row').find((r) => oneByClass(r, 'task-id').textContent === 'T8');
    assert.equal(byClass(noName, 'task-name').length, 0);
    assert.equal(textOf(noName), 'T8');
    assert.equal(oneByClass(noName, 'lamp').className, 'lamp completed');
  });

  test('a review dimensions tile: totals line above the rows, an amber count above 0', () => {
    // A review step with no review queue draws the dimensions tile.
    const p = structuredClone(fixturePipeline('sdlc-plugin', SHIP));
    delete stepOf(p, 'review').detail.reviewQueue;
    const block = render.pipelineBlock(fakeDoc(), view, fixtureRepo('sdlc-plugin'), p, { collapsed: false, closed: {}, now: FIXTURE_NOW, tz: 'UTC' });
    const t = tileByName(block, 'review');
    const body = t.children[1];
    assert.equal(body.children[0].className, 'round-sum');
    assert.equal(body.children[0].textContent, view.reviewTotalsText(stepOf(p, 'review').detail.reviewTotals));
    const rows = byClass(t, 'dim-cols');
    assert.equal(rows.length, 5);
    assert.equal(byClass(t, 'dim-find').length, 5);
    assert.equal(oneByClass(rows[0], 'dim-name').textContent, 'security');
    assert.equal(oneByClass(rows[0], 'dim-meta').className, 'dim-meta has-findings');
    assert.equal(oneByClass(rows[0], 'dim-meta').textContent, '2 findings');
    assert.equal(oneByClass(rows[2], 'dim-meta').className, 'dim-meta');
    assert.equal(oneByClass(rows[2], 'lamp').className, 'lamp completed');
  });

  test('a running dimension reads running, a pending one queued', () => {
    const body = render.dimensionsBody(fakeDoc(), view, { kind: 'dimensions', dimensions: [
      { name: 'a', status: 'in_progress', findings: 0 },
      { name: 'b', status: 'pending', findings: 0 },
      { name: 'c', status: 'failed', findings: 0 },
    ] });
    assert.deepEqual(byClass(body, 'dim-meta').map((n) => n.textContent), ['running', 'queued', '0 findings']);
    assert.deepEqual(byClass(body, 'lamp').map((n) => n.className), ['lamp running', 'lamp stalled', 'lamp failed']);
    assert.equal(byClass(body, 'round-sum').length, 0);
  });

  test('a skipped dimension reads skipped with its reason, or skipped alone', () => {
    const body = render.dimensionsBody(fakeDoc(), view, { kind: 'dimensions', dimensions: [
      { name: 'a', status: 'skipped', reason: 'stalled', findings: 0 },
      { name: 'b', status: 'skipped', reason: 'unstopped', findings: 0 },
      { name: 'c', status: 'skipped', findings: 0 },
    ] });
    assert.deepEqual(byClass(body, 'dim-meta').map((n) => n.textContent), ['skipped · stalled', 'skipped · unstopped', 'skipped']);
    assert.deepEqual(byClass(body, 'dim-meta').map((n) => n.className), ['dim-meta', 'dim-meta', 'dim-meta']);
  });

  test('dimensions with a wave sit under one Wave heading for each wave, lowest wave first', () => {
    const body = render.dimensionsBody(fakeDoc(), view, { kind: 'dimensions', dimensions: [
      { name: 'docs-review', status: 'pending', findings: 0, wave: 2 },
      { name: 'security-review', status: 'completed', findings: 2, wave: 1 },
      { name: 'perf-review', status: 'skipped', reason: 'stalled', findings: 0, wave: 1 },
      { name: 'style-review', status: 'pending', findings: 0, wave: 3 },
    ] });
    const heads = byClass(body, 'wave-head');
    assert.deepEqual(heads.map((n) => n.textContent), ['Wave 1', 'Wave 2', 'Wave 3']);
    // Document order: each heading is followed by the rows of its wave.
    const grid = oneByClass(body, 'dim-grid');
    const sequence = grid.children.map((n) => (classesOf(n).includes('wave-head') ? n.textContent : oneByClass(n, 'dim-name').textContent));
    assert.deepEqual(sequence, [
      'Wave 1', 'security-review', 'perf-review',
      'Wave 2', 'docs-review',
      'Wave 3', 'style-review',
    ]);
    const metas = byClass(body, 'dim-meta').map((n) => n.textContent);
    assert.deepEqual(metas, ['2 findings', 'skipped · stalled', 'queued', 'queued']);
  });

  test('dimensions without a wave render as a flat list with no heading', () => {
    const body = render.dimensionsBody(fakeDoc(), view, { kind: 'dimensions', dimensions: [
      { name: 'a', status: 'completed', findings: 1 },
      { name: 'b', status: 'pending', findings: 0, wave: 0 },
    ] });
    assert.equal(byClass(body, 'wave-head').length, 0);
    const grid = oneByClass(body, 'dim-grid');
    assert.deepEqual(grid.children.map((n) => n.className), ['dim-card', 'dim-card']);
    assert.deepEqual(grid.children.map((n) => oneByClass(n, 'dim-name').textContent), ['a', 'b']);
  });

  test('rows without a wave come first, before the first Wave heading', () => {
    const body = render.dimensionsBody(fakeDoc(), view, { kind: 'dimensions', dimensions: [
      { name: 'planned', status: 'completed', findings: 0, wave: 1 },
      { name: 'loose', status: 'completed', findings: 0 },
    ] });
    const grid = oneByClass(body, 'dim-grid');
    const sequence = grid.children.map((n) => (classesOf(n).includes('wave-head') ? n.textContent : oneByClass(n, 'dim-name').textContent));
    assert.deepEqual(sequence, ['loose', 'Wave 1', 'planned']);
  });

  test('a review plan adds the totals line under the review totals line', () => {
    const reviewTotals = { found: 2, fixed: 1, deferred: 0, unaccounted: 1 };
    const reviewPlan = { wavesPlanned: 3, wavesRun: 1, dimensionsPlanned: 23, dimensionsRun: 8, neverStarted: 15 };
    const body = render.dimensionsBody(fakeDoc(), view, { kind: 'dimensions', reviewTotals, reviewPlan, dimensions: [
      { name: 'a', status: 'completed', findings: 2, wave: 1 },
    ] });
    const sums = byClass(body, 'round-sum');
    assert.deepEqual(sums.map((n) => n.textContent), [
      '2 findings · 1 fixed · 0 deferred · 1 unaccounted',
      'waves 1/3 run · dimensions 8/23 run · 15 never started',
    ]);
    assert.deepEqual(body.children.slice(0, 2), sums);
  });

  test('a review plan without review totals still shows the totals line first', () => {
    const reviewPlan = { wavesPlanned: 1, wavesRun: 1, dimensionsPlanned: 1, dimensionsRun: 1, neverStarted: 0 };
    const body = render.dimensionsBody(fakeDoc(), view, { kind: 'dimensions', reviewPlan, dimensions: [] });
    assert.equal(body.children.length, 2);
    assert.equal(body.children[0].textContent, 'waves 1/1 run · dimensions 1/1 run · 0 never started');
    assert.equal(body.children[1].className, 'dim-grid');
  });

  test('a plan explorers tile: name, N findings, 2 findings and N more; an unreadable explorer has no rows', () => {
    const t = tileByName(fixtureBlock('sdlc-plugin', PLAN), 'explore');
    assert.ok(classesOf(t).includes('wide'));
    const blocks = byClass(t, 'wave-block');
    const big = blocks.find((b) => textOf(b.children[0]).startsWith('pipeline-state-progress-model'));
    assert.equal(oneByClass(big, 'count-badge').textContent, '23 findings');
    assert.equal(byClass(big, 'find-row').length, 2);
    assert.equal(oneByClass(big, 'find-more').textContent, '21 more');
    const unreadable = blocks.find((b) => textOf(b.children[0]).startsWith('telemetry'));
    assert.equal(oneByClass(unreadable, 'lamp').className, 'lamp failed');
    assert.equal(byClass(unreadable, 'find-row').length, 0);
    assert.equal(byClass(unreadable, 'find-more').length, 0);
  });

  test('a plan rounds tile with no roundTotals: no totals line, none and – when a round found 0, one chip for each lens', () => {
    const t = tileByName(fixtureBlock('sdlc-plugin', PLAN), 'review');
    assert.ok(classesOf(t).includes('wide'));
    assert.equal(byClass(t, 'round-sum').length, 0);
    assert.equal(byClass(t, 'find-row').length, 0);
    assert.equal(byClass(t, 'lens-chips').filter((n) => textOf(n) === 'REPAIR LIMIT REACHED').length, 0);
    const rows = byClass(t, 'round-row').filter((r) => !classesOf(r).includes('head'));
    assert.equal(rows.length, 5);
    assert.deepEqual(rows[0].children.slice(0, 3).map((c) => c.textContent), ['round 1', '8', '8']);
    assert.deepEqual(rows[4].children.slice(0, 3).map((c) => c.textContent), ['round 5', 'none', '–']);
    const chips = byClass(rows[1], 'lens-chip');
    assert.deepEqual(chips.map((c) => c.className), ['lens-chip issues', 'lens-chip ok', 'lens-chip issues']);
    assert.equal(chips[1].textContent, 'requirements · approved');
    assert.equal(chips[0].textContent, 'architecture · issues');
  });

  test('a plan review tile with roundTotals: totals line, repair limit flag, and the answered finding', () => {
    const p = fixturePipeline('payments-service', PLAN);
    const detail = stepOf(p, 'review').detail;
    const t = tileByName(fixtureBlock('payments-service', PLAN), 'review');
    assert.equal(textOf(oneByClass(t, 'round-sum')), '5 iterations · 7 violations · 6 fixes');
    assert.deepEqual(byClass(t, 'lens-chip').filter((c) => c.className === 'lens-chip issues').map((c) => c.textContent).filter((x) => x === 'REPAIR LIMIT REACHED'), ['REPAIR LIMIT REACHED']);
    const outcome = detail.outcomes[0];
    const rows = byClass(t, 'find-row');
    assert.equal(rows.length, 1);
    assert.equal(textOf(rows[0]), `${outcome.choice} · ${outcome.id} · ${outcome.text} — ${outcome.reason}`);
  });

  test('a plan setup tile: one guardrails line; a ship commit tile: one result line', () => {
    const setup = tileByName(fixtureBlock('sdlc-plugin', PLAN), 'setup');
    assert.equal(oneByClass(setup, 'sec-meta').textContent, '3 guardrails');
    assert.equal(textOf(oneByClass(setup, 'generic-line')), '3 guardrails loaded (2 error, 1 warning)');
    assert.ok(!classesOf(setup).includes('wide'));
    const commit = tileByName(fixtureBlock('identity-service', SHIP), 'commit');
    const result = stepOf(fixturePipeline('identity-service', SHIP), 'commit').detail.result;
    assert.equal(oneByClass(commit, 'sec-meta').textContent, 'nothing to commit');
    assert.equal(textOf(oneByClass(commit, 'generic-line')), result);
    assert.ok(!classesOf(commit).includes('wide'));
  });

  test('a standalone execute: commits off on every wave, queued shows its tasks', () => {
    const block = fixtureBlock('payments-service', EXECUTE);
    const badges = byClass(oneByClass(block, 'step-detail'), 'commit-badge');
    assert.equal(badges.length, 3);
    for (const b of badges) assert.equal(b.textContent, 'commits off');
    const queued = tileByName(block, 'queued');
    assert.equal(textOf(oneByClass(queued, 'wave-head')), 'queued2');
    assert.deepEqual(byClass(queued, 'task-id').map((n) => n.textContent), ['T7', 'T8']);
    assert.ok(classesOf(queued).includes('wide'));
  });

  test('the stalled issue shows the age of the pipeline updatedAt through relativeWhen', () => {
    const p = fixturePipeline('payments-service', EXECUTE);
    const issues = tileByName(fixtureBlock('payments-service', EXECUTE), 'issues');
    const row = byClass(issues, 'issue-row').find((r) => oneByClass(r, 'issue-text').textContent === 'no update for 30+ min');
    const want = 'last update ' + view.relativeWhen(p.updatedAt, FIXTURE_NOW, 'UTC');
    assert.equal(oneByClass(row, 'issue-path').textContent, want);
    assert.equal(want, 'last update 1h ago');
  });

  test('a standalone review: No findings. on an empty tile, a row for a finding, no tile for a running step', () => {
    const block = fixtureBlock('payments-service', REVIEW);
    assert.deepEqual(tilesOf(block).map((t) => t.attrs['data-section']), ['security', 'correctness', 'issues']);
    assert.equal(oneByClass(tileByName(block, 'security'), 'generic-line').textContent, 'No findings.');
    const row = oneByClass(tileByName(block, 'correctness'), 'dim-row');
    assert.equal(oneByClass(row, 'lamp').className, 'lamp running');
    assert.equal(oneByClass(row, 'dim-meta').textContent, 'medium');
    assert.equal(oneByClass(row, 'dim-name').attrs.title, 'internal/payout/batch.go:88');
  });

  test('the session tile: closed, counts in the summary, short id and timeline rows', () => {
    const repo = fixtureRepo('sdlc-plugin');
    const session = repo.sessions[0];
    const t = tileByName(fixtureBlock('sdlc-plugin', SHIP), 'session');
    assert.equal(t.open, false);
    assert.ok(classesOf(t).includes('span2'));
    assert.equal(oneByClass(t, 'sec-meta').textContent, '3 prompts · 3 commands · 2 mcp calls');
    assert.equal(oneByClass(t, 'sec-id').textContent, 'id ' + view.shortId(session.id));
    const rows = byClass(t, 'timeline-row');
    assert.equal(rows.length, session.timeline.length);
    assert.deepEqual(rows[0].children.map((c) => c.textContent), [
      view.clockLabel(session.timeline[0].at, 'UTC'),
      session.timeline[0].kind,
      session.timeline[0].text,
    ]);
  });

  test('no issues tile and no session tile when there is nothing to show', () => {
    const plan = fixtureBlock('sdlc-plugin', PLAN);
    assert.equal(tileByName(plan, 'issues'), undefined);
    const review = fixtureBlock('payments-service', REVIEW);
    assert.equal(tileByName(review, 'session'), undefined);
    assert.equal(render.issuesTile(fakeDoc(), view, pipeline({ issues: [] }), true, FIXTURE_NOW, 'UTC'), null);
    assert.equal(render.issuesTile(fakeDoc(), view, pipeline({ issues: undefined }), true, FIXTURE_NOW, 'UTC'), null);
    assert.equal(render.sessionTile(fakeDoc(), view, null, false, 'UTC'), null);
  });
});

describe('render stepTile and stepTiles', () => {
  const step = { name: 'review', status: 'in_progress', detail: { kind: 'dimensions', dimensions: [{ name: 'a', status: 'completed', findings: 0 }] } };

  test('summary holds chevron, lamp, step name, and sectionMeta in that order', () => {
    const t = render.stepTile(fakeDoc(), view, pipeline(), step, 2, true, false);
    assert.equal(t.tagName, 'details');
    assert.equal(t.attrs['data-section'], 'review');
    assert.equal(t.open, true);
    const summary = t.children[0];
    assert.equal(summary.tagName, 'summary');
    assert.deepEqual(summary.children.map((c) => c.className), ['chev', 'lamp running', 'sec-name', 'sec-meta']);
    assert.equal(summary.children[0].attrs['aria-hidden'], 'true');
    assert.equal(summary.children[1].attrs['aria-hidden'], 'true');
    assert.equal(summary.children[2].textContent, 'review');
    assert.equal(summary.children[3].textContent, view.sectionMeta(step));
  });

  test('a wide section gets the wide class; an execute tile is wide with 0, 1, or 2 waves; the selected step is marked', () => {
    const none = { name: 'execute', status: 'completed', detail: { kind: 'waves', waves: [] } };
    const one = { name: 'execute', status: 'completed', detail: { kind: 'waves', waves: [{ number: 1, tasks: [] }] } };
    const two = { name: 'execute', status: 'completed', detail: { kind: 'waves', waves: [{ number: 1, tasks: [] }, { number: 2, tasks: [] }] } };
    assert.equal(render.stepTile(fakeDoc(), view, pipeline(), none, 0, true, false).className, 'step-sec wide');
    assert.equal(render.stepTile(fakeDoc(), view, pipeline(), one, 0, true, false).className, 'step-sec wide');
    assert.equal(render.stepTile(fakeDoc(), view, pipeline(), two, 0, true, true).className, 'step-sec wide selected');
    const dims = { name: 'review', status: 'completed', detail: { kind: 'dimensions', dimensions: [] } };
    assert.equal(render.stepTile(fakeDoc(), view, pipeline(), dims, 0, true, false).className, 'step-sec wide');
    const rounds = { name: 'review', status: 'completed', detail: { kind: 'rounds', rounds: [], maxRounds: 5 } };
    assert.equal(render.stepTile(fakeDoc(), view, pipeline(), rounds, 0, true, false).className, 'step-sec wide');
  });

  test('every detail kind has a body builder', () => {
    assert.deepEqual(Object.keys(render.TILE_BODIES).sort(), [
      'dimensions', 'explorers', 'findings', 'fixes', 'guardrails', 'harden', 'result', 'rounds', 'waves',
    ]);
  });

  test('a tile the user closed stays closed; the others stay open', () => {
    const p = pipeline();
    const key = view.pipelineKey(REPO, p);
    const closed = {};
    closed[view.sectionKey(key, 'review')] = true;
    closed[view.sectionKey(key, 'execute')] = false;
    const tiles = render.stepTiles(fakeDoc(), view, p, { key: key, closed: closed, selected: 2 });
    assert.deepEqual(tiles.map((t) => [t.attrs['data-section'], t.open]), [['execute', true], ['review', false]]);
    assert.ok(classesOf(tiles[1]).includes('selected'));
    assert.ok(!classesOf(tiles[0]).includes('selected'));
  });

  test('pipelineBlock: issues open and session closed by default; the user choice wins over both', () => {
    const repo = Object.assign({}, REPO, { sessions: [{ id: 's1', branch: 'feat/x', lastSeen: '2026-01-01T00:00:00Z', counts: {}, timeline: [] }] });
    const p = pipeline({ issues: [{ source: 'step', severity: 'high', text: 'x', file: '', line: '', ref: 'pr' }] });
    const key = view.pipelineKey(repo, p);
    const plain = render.pipelineBlock(fakeDoc(), view, repo, p, { closed: {} });
    assert.equal(tileByName(plain, 'issues').open, true);
    assert.equal(tileByName(plain, 'session').open, false);
    const closed = {};
    closed[view.sectionKey(key, 'issues')] = true;
    closed[view.sectionKey(key, 'session')] = false;
    const chosen = render.pipelineBlock(fakeDoc(), view, repo, p, { closed: closed });
    assert.equal(tileByName(chosen, 'issues').open, false);
    assert.equal(tileByName(chosen, 'session').open, true);
  });

  test('markup in snapshot text stays text in a tile', () => {
    const t = render.stepTile(fakeDoc(), view, pipeline(), {
      name: '<i>s</i>', status: 'completed', detail: { kind: 'findings', findings: [{ text: '<img src=x>', severity: 'low', file: '', line: '' }] },
    }, 0, true, false);
    assert.equal(oneByClass(t, 'sec-name').textContent, '<i>s</i>');
    const text = oneByClass(t, 'dim-name');
    assert.equal(text.textContent, '<img src=x>');
    assert.equal(text.children.length, 0);
  });
});

describe('render tile bodies', () => {
  test('waves: commits off, committed, not committed, and a due wave in amber', () => {
    const detail = { kind: 'waves', waves: [
      { number: 1, committedSha: 'abcdef0123456789abcdef0123456789abcdef01', tasks: [{ id: 'T1', name: 'a', status: 'completed' }] },
      { number: 2, committedSha: '', tasks: [{ id: 'T2', name: 'b', status: 'completed' }] },
      { number: 3, committedSha: '', tasks: [{ id: 'T3', name: 'c', status: 'in_progress' }] },
    ] };
    const on = byClass(render.wavesBody(fakeDoc(), view, detail, { commitWaves: true }), 'commit-badge');
    assert.deepEqual(on.map((b) => [b.className, b.textContent]), [
      ['commit-badge committed', 'committed abcdef0'],
      ['commit-badge pending-commit', 'not committed'],
      ['commit-badge', 'not committed'],
    ]);
    const off = byClass(render.wavesBody(fakeDoc(), view, detail, { commitWaves: false }), 'commit-badge');
    assert.deepEqual(off.map((b) => b.textContent), ['commits off', 'commits off', 'commits off']);
  });

  test('waves: a pending wave is a block with its tasks and no commit badge', () => {
    const detail = { kind: 'waves', waves: [
      { number: 1, status: 'pending', committedSha: '', tasks: [{ id: 'T1', name: 'a', status: 'pending' }, { id: 'T2', name: 'b', status: 'pending' }] },
      { number: 2, status: 'pending', committedSha: '', tasks: [{ id: 'T3', name: 'c', status: 'pending' }] },
    ] };
    for (const commitWaves of [true, false]) {
      const body = render.wavesBody(fakeDoc(), view, detail, { commitWaves });
      const blocks = byClass(body, 'wave-block');
      assert.deepEqual(blocks.map((b) => textOf(oneByClass(b, 'wave-head'))), ['wave 10/2', 'wave 20/1']);
      assert.deepEqual(blocks.map((b) => byClass(b, 'task-id').map((n) => n.textContent)), [['T1', 'T2'], ['T3']]);
      assert.equal(byClass(body, 'commit-badge').length, 0);
    }
  });

  test('waves: a started wave keeps its badge beside a pending wave', () => {
    const detail = { kind: 'waves', waves: [
      { number: 1, status: 'completed', committedSha: '', tasks: [{ id: 'T1', name: 'a', status: 'completed' }] },
      { number: 2, status: 'pending', committedSha: '', tasks: [{ id: 'T2', name: 'b', status: 'pending' }] },
    ] };
    const blocks = byClass(render.wavesBody(fakeDoc(), view, detail, { commitWaves: true }), 'wave-block');
    assert.deepEqual(byClass(blocks[0], 'commit-badge').map((b) => b.textContent), ['not committed']);
    assert.equal(byClass(blocks[1], 'commit-badge').length, 0);
  });

  test('waves: the queued block shows only when queued is not empty', () => {
    const waves = [{ number: 1, status: 'pending', tasks: [{ id: 'T1', name: 'a', status: 'pending' }] }];
    const heads = (queued) => byClass(render.wavesBody(fakeDoc(), view, { kind: 'waves', waves, queued }, {}), 'wave-head').map((h) => textOf(h));
    assert.deepEqual(heads(undefined), ['wave 10/1']);
    assert.deepEqual(heads([]), ['wave 10/1']);
    assert.deepEqual(heads([{ id: 'T9', name: 'z', status: 'pending' }]), ['wave 10/1', 'queued1']);
  });

  test('waves: a task row has a lamp, the id, and the name', () => {
    const body = render.wavesBody(fakeDoc(), view, { kind: 'waves', waves: [{ number: 1, tasks: [{ id: 'T1', name: 'Add x', status: 'failed' }] }] }, {});
    const row = oneByClass(body, 'task-row');
    assert.deepEqual(row.children.map((c) => c.className), ['lamp failed', 'task-id', 'task-name']);
    assert.equal(textOf(row), 'T1Add x');
    assert.equal(oneByClass(row, 'task-name').attrs.title, 'Add x');
  });

  test('explorers: 2 of N findings, N more, and a running explorer lamp', () => {
    const explorer = { name: 'area', status: 'running', total: 7, findings: [
      { summary: 'one', ref: 'a.go:1' }, { summary: 'two', ref: 'b.go:2' }, { summary: 'three', ref: 'c.go:3' },
    ] };
    const body = render.explorersBody(fakeDoc(), view, { kind: 'explorers', explorers: [explorer] });
    assert.deepEqual(byClass(body, 'find-text').map((n) => n.textContent), ['one', 'two']);
    assert.equal(oneByClass(body, 'find-more').textContent, view.explorerMore(explorer, 2) + ' more');
    assert.equal(oneByClass(body, 'find-more').textContent, '5 more');
    assert.equal(oneByClass(body, 'count-badge').textContent, '7 findings');
    assert.equal(oneByClass(body, 'lamp').className, 'lamp running');
  });

  test('explorers: no N more line when every finding shows', () => {
    const body = render.explorersBody(fakeDoc(), view, { kind: 'explorers', explorers: [
      { name: 'area', status: 'done', total: 1, findings: [{ summary: 'one', ref: '' }] },
    ] });
    assert.equal(byClass(body, 'find-more').length, 0);
    assert.equal(byClass(body, 'find-ref').length, 0);
  });

  test('explorers: a URL ref is text, with no a element and no href', () => {
    const url = 'https://pkg.go.dev/net/http#ResponseController';
    const body = render.explorersBody(fakeDoc(), view, { kind: 'explorers', explorers: [
      { name: 'web', status: 'done', total: 1, findings: [{ summary: 'flush', ref: url }] },
    ] });
    const ref = oneByClass(body, 'find-ref');
    assert.equal(ref.tagName, 'span');
    assert.equal(ref.textContent, url);
    assert.equal(findAll(body, (n) => n.tagName === 'a').length, 0);
    assert.equal(findAll(body, (n) => 'href' in n.attrs).length, 0);
  });

  test('findings: No findings. on an empty tile', () => {
    const body = render.findingsBody(fakeDoc(), view, { kind: 'findings' });
    assert.equal(body.tagName, 'p');
    assert.equal(body.className, 'generic-line');
    assert.equal(body.textContent, 'No findings.');
  });

  test('findings: one row for each finding, lamp by severity', () => {
    const body = render.findingsBody(fakeDoc(), view, { kind: 'findings', findings: [
      { text: 'a', severity: 'critical', file: 'x.go', line: '3' },
      { text: 'b', severity: 'medium', file: '', line: '' },
      { text: 'c', severity: 'info', file: '', line: '' },
    ] });
    const rows = byClass(body, 'dim-row');
    assert.equal(rows.length, 3);
    assert.deepEqual(rows.map((r) => oneByClass(r, 'lamp').className), ['lamp failed', 'lamp running', 'lamp stalled']);
    assert.deepEqual(rows.map((r) => textOf(r)), ['acritical', 'bmedium', 'cinfo']);
  });

  test('rounds: no roundTotals gives no totals line, no flag, no outcome rows, and the head row stays', () => {
    const body = render.roundsBody(fakeDoc(), view, { kind: 'rounds', maxRounds: 3 });
    assert.equal(byClass(body, 'round-sum').length, 0);
    assert.equal(byClass(body, 'lens-chips').length, 0);
    assert.equal(byClass(body, 'find-row').length, 0);
    assert.deepEqual(byClass(body, 'round-row').map((r) => r.className), ['round-row head']);
  });

  test('rounds: the totals line shows roundTotals, and the page does not add up found and fixed', () => {
    const detail = {
      kind: 'rounds',
      maxRounds: 5,
      rounds: [{ n: 1, found: 4, fixed: 4, lenses: [] }, { n: 2, found: 3, fixed: 3, lenses: [] }],
      roundTotals: { iterations: 2, violations: 5, fixes: 5, distinct: true },
    };
    const sum = oneByClass(render.roundsBody(fakeDoc(), view, detail), 'round-sum');
    assert.equal(textOf(sum), '2 iterations · 5 violations · 5 fixes');
    assert.deepEqual(sum.children.map((c) => c.tagName), ['strong', 'span', 'strong', 'span', 'strong', 'span']);
  });

  test('rounds: (sum) ends the totals line when distinct is false, and only then', () => {
    const totals = { iterations: 3, violations: 7, fixes: 6, distinct: false };
    const sum = render.roundsBody(fakeDoc(), view, { kind: 'rounds', roundTotals: totals });
    assert.equal(textOf(oneByClass(sum, 'round-sum')), '3 iterations · 7 violations · 6 fixes (sum)');
    const distinct = render.roundsBody(fakeDoc(), view, { kind: 'rounds', roundTotals: Object.assign({}, totals, { distinct: true }) });
    assert.equal(textOf(oneByClass(distinct, 'round-sum')), '3 iterations · 7 violations · 6 fixes');
  });

  test('rounds: a count of 1 reads in the singular', () => {
    const body = render.roundsBody(fakeDoc(), view, { kind: 'rounds', roundTotals: { iterations: 1, violations: 1, fixes: 1, distinct: true } });
    assert.equal(textOf(oneByClass(body, 'round-sum')), '1 iteration · 1 violation · 1 fix');
    const zero = render.roundsBody(fakeDoc(), view, { kind: 'rounds', roundTotals: { iterations: 0, violations: 0, fixes: 0, distinct: true } });
    assert.equal(textOf(oneByClass(zero, 'round-sum')), '0 iterations · 0 violations · 0 fixes');
  });

  test('rounds: REPAIR LIMIT REACHED shows when repairLimit is true, never when false or absent', () => {
    const flags = (detail) => byClass(render.roundsBody(fakeDoc(), view, detail), 'lens-chip').map((c) => [c.className, c.textContent]);
    assert.deepEqual(flags({ kind: 'rounds', repairLimit: true }), [['lens-chip issues', 'REPAIR LIMIT REACHED']]);
    assert.deepEqual(flags({ kind: 'rounds', repairLimit: false }), []);
    assert.deepEqual(flags({ kind: 'rounds' }), []);
  });

  test('rounds: each outcome is <choice> · <id> · <text> — <reason>; an empty reason drops the dash', () => {
    const body = render.roundsBody(fakeDoc(), view, { kind: 'rounds', outcomes: [
      { id: 'f-9d01aa42', text: 'Missing test for the stop route', choice: 'accepted', reason: 'Covered by Task 19 flow walk' },
      { id: 'f-0b77d2c4', text: 'Wrong path in Task 4', choice: 'rejected', reason: 'the path exists' },
      { id: 'f-11111111', text: 'Open question', choice: 'stop', reason: '' },
    ] });
    const rows = byClass(body, 'find-row');
    assert.deepEqual(rows.map((r) => textOf(r)), [
      'accepted · f-9d01aa42 · Missing test for the stop route — Covered by Task 19 flow walk',
      'rejected · f-0b77d2c4 · Wrong path in Task 4 — the path exists',
      'stop · f-11111111 · Open question',
    ]);
    assert.equal(oneByClass(rows[2], 'find-text').attrs.title, 'stop · f-11111111 · Open question');
  });

  test('rounds: order is totals line, flag, outcome rows, then the round table', () => {
    const body = render.roundsBody(fakeDoc(), view, {
      kind: 'rounds',
      rounds: [{ n: 1, found: 1, fixed: 0, lenses: [] }],
      roundTotals: { iterations: 1, violations: 1, fixes: 0, distinct: true },
      repairLimit: true,
      outcomes: [{ id: 'f-1', text: 't', choice: 'accepted', reason: 'r' }],
    });
    assert.deepEqual(body.children.map((c) => c.className), ['round-sum', 'lens-chips', 'find-row', 'round-row head', 'round-row']);
  });

  test('guardrails: the loaded line, singular for 1, and the empty line for 0 or no counts', () => {
    const line = (detail) => {
      const p = render.guardrailsBody(fakeDoc(), view, detail);
      assert.equal(p.tagName, 'p');
      assert.equal(p.className, 'generic-line');
      return p.textContent;
    };
    assert.equal(line({ kind: 'guardrails', guardrails: { total: 3, error: 2, warning: 1 } }), '3 guardrails loaded (2 error, 1 warning)');
    assert.equal(line({ kind: 'guardrails', guardrails: { total: 1, error: 1, warning: 0 } }), '1 guardrail loaded (1 error, 0 warning)');
    assert.equal(line({ kind: 'guardrails', guardrails: { total: 0, error: 0, warning: 0 } }), 'No plan guardrails configured');
    assert.equal(line({ kind: 'guardrails' }), 'No plan guardrails configured');
  });

  test('result: one text line, markup stays text, empty when the result is absent', () => {
    const p = render.resultBody(fakeDoc(), view, { kind: 'result', result: 'nothing to commit: <b>x</b>' });
    assert.equal(p.tagName, 'p');
    assert.equal(p.className, 'generic-line');
    assert.equal(p.textContent, 'nothing to commit: <b>x</b>');
    assert.equal(p.children.length, 0);
    assert.equal(render.resultBody(fakeDoc(), view, { kind: 'result' }).textContent, '');
  });
});

describe('render issuesTile', () => {
  const issues = [
    { source: 'review', severity: 'critical', text: 'a', file: 'x.go', line: '1', ref: 'security' },
    { source: 'review', severity: 'high', text: 'b', file: 'x.go', line: '', ref: 'security' },
    { source: 'review', severity: 'medium', text: 'c', file: '', line: '', ref: 'docs' },
    { source: 'review', severity: 'low', text: 'd', file: '', line: '', ref: '' },
    { source: 'state', severity: 'info', text: 'e', file: '', line: '', ref: '' },
  ];

  test('a span2 tile, open, with N open and a red lamp when a critical or high issue exists', () => {
    const t = render.issuesTile(fakeDoc(), view, pipeline({ issues: issues }), true, FIXTURE_NOW, 'UTC');
    assert.equal(t.className, 'step-sec span2');
    assert.equal(t.attrs['data-section'], 'issues');
    assert.equal(t.open, true);
    assert.equal(oneByClass(t, 'sec-meta').textContent, '5 open');
    assert.equal(oneByClass(t, 'lamp').className, 'lamp failed');
  });

  test('an amber lamp when no issue is critical or high', () => {
    const t = render.issuesTile(fakeDoc(), view, pipeline({ issues: issues.slice(2) }), true, FIXTURE_NOW, 'UTC');
    assert.equal(oneByClass(t, 'lamp').className, 'lamp running');
  });

  test('severity chips first, rationale, then the location under it', () => {
    const t = render.issuesTile(fakeDoc(), view, pipeline({ issues: issues }), true, FIXTURE_NOW, 'UTC');
    const rows = byClass(t, 'issue-row');
    assert.deepEqual(rows.map((r) => r.children[0].className), [
      'sev sev-critical', 'sev sev-high', 'sev sev-medium', 'sev sev-low', 'sev sev-info',
    ]);
    assert.deepEqual(rows.map((r) => r.children[0].textContent), ['critical', 'high', 'medium', 'low', 'info']);
    assert.deepEqual(rows.map((r) => byClass(r, 'issue-path').map((n) => n.textContent)), [
      ['x.go:1'], ['x.go'], ['docs'], [], [],
    ]);
    assert.equal(oneByClass(rows[0], 'issue-text').textContent, 'a');
  });

  test('an unsorted issue list renders from critical to info; the key of row N opens the text of that issue', () => {
    const unsorted = [
      { source: 'review', severity: 'low', text: 'low one', file: '', line: '', ref: '' },
      { source: 'review', severity: 'critical', text: 'critical one', file: 'x.go', line: '1', ref: 'security' },
      { source: 'state', severity: 'info', text: 'info one', file: '', line: '', ref: '' },
      { source: 'review', severity: 'high', text: 'high one', file: '', line: '', ref: '' },
      { source: 'review', severity: 'low', text: 'low two', file: '', line: '', ref: '' },
    ];
    const p = pipeline({ id: 'ship-7', issues: unsorted });
    const rows = byClass(render.issuesTile(fakeDoc(), view, p, true, FIXTURE_NOW, 'UTC'), 'issue-row');
    assert.deepEqual(rows.map((r) => r.children[0].textContent), ['critical', 'high', 'low', 'low', 'info']);
    // Equal severities keep the source order.
    assert.deepEqual(rows.map((r) => oneByClass(r, 'issue-text').textContent), ['critical one', 'high one', 'low one', 'low two', 'info one']);
    // The key keeps the position of the issue in the source list.
    assert.deepEqual(rows.map((r) => r.attrs['data-detail']), ['issue:ship-7:1', 'issue:ship-7:3', 'issue:ship-7:0', 'issue:ship-7:4', 'issue:ship-7:2']);
    const snap = { repos: [{ root: '/src/app', name: 'app', pipelines: [p] }] };
    for (const row of rows) {
      assert.equal(view.detailItem(snap, row.attrs['data-detail']).text, oneByClass(row, 'issue-text').textContent);
    }
  });
});

// --- render.js: rows that open the detail viewer, command groups, Archive, viewer body -----

// The structure of a fake node without its methods, so two nodes can be compared.
function shape(node) {
  return { tag: node.tagName, cls: node.className, attrs: node.attrs, text: node.textContent, children: node.children.map(shape) };
}

function detailButtons(node) {
  return findAll(node, (n) => 'data-detail' in n.attrs);
}

describe('render findingRow', () => {
  const finding = { text: 'Missing check', severity: 'high', file: 'a.go', line: '7' };

  test('a button of type button: lamp by severity, text with the location as title, severity', () => {
    const row = render.findingRow(fakeDoc(), view, finding, 'finding:p1:security:0');
    assert.equal(row.tagName, 'button');
    assert.equal(row.attrs.type, 'button');
    assert.equal(row.attrs['data-detail'], 'finding:p1:security:0');
    assert.deepEqual(classesOf(row), ['dim-row', 'dim-find']);
    assert.deepEqual(row.children.map((c) => c.className), ['lamp failed', 'dim-name', 'dim-meta']);
    assert.equal(oneByClass(row, 'dim-name').attrs.title, 'a.go:7');
    assert.equal(textOf(row), 'Missing checkhigh');
  });

  test('an empty key leaves out data-detail', () => {
    assert.equal(render.findingRow(fakeDoc(), view, finding, '').attrs['data-detail'], undefined);
  });

  test('markup in a finding stays text', () => {
    const row = render.findingRow(fakeDoc(), view, { text: '<img src=x>', severity: 'low', file: '', line: '' }, 'k');
    const text = oneByClass(row, 'dim-name');
    assert.equal(text.textContent, '<img src=x>');
    assert.equal(text.children.length, 0);
  });
});

describe('render dimensionsBody finding rows', () => {
  const sec = [
    { text: 'path join', severity: 'critical', file: 'server.go', line: '142' },
    { text: 'no origin check', severity: 'high', file: 'server.go', line: '201-208' },
  ];
  const detail = {
    kind: 'dimensions',
    dimensions: [
      { name: 'security', status: 'completed', findings: 2, wave: 1, findingItems: sec },
      { name: 'docs', status: 'completed', findings: 0, wave: 1, findingItems: [] },
      { name: 'tests', status: 'completed', findings: 1, findingItems: [{ text: 'gap', severity: 'low', file: '', line: '' }] },
    ],
  };
  const P = { id: 'ship-9' };

  test('each dimension row is followed by its finding rows in one div.dim-findings; none for a dimension with no finding', () => {
    const body = render.dimensionsBody(fakeDoc(), view, detail, P);
    // Flat rows first (tests), then Wave 1 (security, docs).
    const grid = oneByClass(body, 'dim-grid');
    assert.deepEqual(grid.children.map((n) => n.className), ['dim-card', 'wave-head dim-wave', 'dim-card', 'dim-card']);
    assert.deepEqual(grid.children.map((n) => n.attrs['data-pos']), ['0', '1', '2', '3']);
    assert.deepEqual(grid.children[2].children.map((n) => n.className), ['dim-row dim-cols', 'dim-findings']);
    assert.deepEqual(grid.children[3].children.map((n) => n.className), ['dim-row dim-cols']);
    assert.equal(byClass(body, 'dim-cols').length, 3);
    assert.equal(byClass(body, 'dim-find').length, 3);
    assert.equal(byClass(grid.children[2], 'dim-find').length, 2);
  });

  test('a finding row key is the pipeline id, the dimension name, and the index in findingItems', () => {
    const body = render.dimensionsBody(fakeDoc(), view, detail, P);
    assert.deepEqual(byClass(body, 'dim-find').map((r) => r.attrs['data-detail']), [
      'finding:ship-9:tests:0', 'finding:ship-9:security:0', 'finding:ship-9:security:1',
    ]);
  });

  test('a finding row is the same row findingsBody builds for the same finding', () => {
    const fromDims = byClass(render.dimensionsBody(fakeDoc(), view, detail, P), 'dim-find').slice(1);
    const fromFindings = byClass(render.findingsBody(fakeDoc(), view, { kind: 'findings', findings: sec }, P, { name: 'security' }), 'dim-find');
    assert.equal(fromFindings.length, 2);
    assert.deepEqual(fromDims.map(shape), fromFindings.map(shape));
  });

  test('without a pipeline the rows still render and carry no data-detail', () => {
    const body = render.dimensionsBody(fakeDoc(), view, detail);
    const rows = byClass(body, 'dim-find');
    assert.equal(rows.length, 3);
    for (const row of rows) assert.equal(row.attrs['data-detail'], undefined);
  });

  test('findingsBody keys use the step name as the dimension', () => {
    const body = render.findingsBody(fakeDoc(), view, { kind: 'findings', findings: sec }, P, { name: 'correctness' });
    assert.deepEqual(byClass(body, 'dim-find').map((r) => r.attrs['data-detail']), [
      'finding:ship-9:correctness:0', 'finding:ship-9:correctness:1',
    ]);
  });

  test('stepTile gives the pipeline and the step to the body builder', () => {
    const p = pipeline({ id: 'ship-3' });
    const review = { name: 'review', status: 'completed', detail: { kind: 'dimensions', dimensions: detail.dimensions } };
    const dims = render.stepTile(fakeDoc(), view, p, review, 2, true, false);
    assert.equal(byClass(dims, 'dim-find')[0].attrs['data-detail'], 'finding:ship-3:tests:0');
    const standalone = { name: 'security', status: 'completed', detail: { kind: 'findings', findings: sec } };
    const tile = render.stepTile(fakeDoc(), view, p, standalone, 0, true, false);
    assert.equal(byClass(tile, 'dim-find')[1].attrs['data-detail'], 'finding:ship-3:security:1');
  });

  test('the key of a finding row inside a card opens the full message of that finding', () => {
    const p = pipeline({ id: 'ship-4', steps: [{ name: 'review', status: 'completed', detail }] });
    const cards = byClass(render.dimensionsBody(fakeDoc(), view, detail, p), 'dim-card');
    const snap = { repos: [{ root: '/src/app', name: 'app', pipelines: [p] }] };
    const opened = [];
    for (const card of cards) {
      for (const row of byClass(card, 'dim-find')) opened.push(view.detailItem(snap, row.attrs['data-detail']).text);
    }
    assert.deepEqual(opened, ['gap', 'path join', 'no origin check']);
  });
});

// A fake document for packDimensionGrid. A node keeps its parent, so
// appendChild moves a node from its old parent, as the DOM does.
// querySelectorAll takes a comma list of class selectors only.
function fakeGridDoc() {
  const doc = {
    createElement(tag) {
      const n = {
        tagName: tag, className: '', attrs: {}, children: [], textContent: '', open: false, hidden: false,
        parent: null, ownerDocument: doc, clientWidth: 0, offsetHeight: 0,
        classList: { contains: (c) => classesOf(n).includes(c) },
        get firstChild() { return n.children[0] || null; },
        setAttribute(k, v) { n.attrs[k] = String(v); },
        getAttribute(k) { return k in n.attrs ? n.attrs[k] : null; },
        appendChild(c) {
          if (c.parent) c.parent.removeChild(c);
          c.parent = n;
          n.children.push(c);
          return c;
        },
        removeChild(c) {
          const i = n.children.indexOf(c);
          assert.ok(i >= 0, 'removeChild of a node that is not a child');
          n.children.splice(i, 1);
          c.parent = null;
          return c;
        },
        querySelectorAll(selector) {
          const wanted = selector.split(',').map((s) => s.trim().replace(/^\./, ''));
          return findAll(n, (m) => m !== n && classesOf(m).some((c) => wanted.includes(c)));
        },
      };
      return n;
    },
  };
  return doc;
}

describe('render packDimensionGrid', () => {
  // Flat cards a to d, then Wave 1 with e and f.
  const detail = {
    kind: 'dimensions',
    dimensions: [
      { name: 'a', status: 'completed', findings: 0 },
      { name: 'b', status: 'completed', findings: 0 },
      { name: 'c', status: 'completed', findings: 0 },
      { name: 'd', status: 'completed', findings: 0 },
      { name: 'e', status: 'completed', findings: 0, wave: 1 },
      { name: 'f', status: 'completed', findings: 0, wave: 1 },
    ],
  };
  const HEIGHTS = { a: 100, b: 300, c: 100, d: 100, e: 50, f: 50 };

  function grid() {
    const g = oneByClass(render.dimensionsBody(fakeGridDoc(), view, detail), 'dim-grid');
    for (const card of byClass(g, 'dim-card')) card.offsetHeight = HEIGHTS[oneByClass(card, 'dim-name').textContent];
    return g;
  }

  // The names of the cards in each column of each run; a wave heading reads as its text.
  function layout(g) {
    return g.children.map((n) => (classesOf(n).includes('dim-wave')
      ? n.textContent
      : n.children.map((lane) => lane.children.map((card) => oneByClass(card, 'dim-name').textContent))));
  }

  test('a grid with no width stays as dimensionsBody built it', () => {
    const g = grid();
    render.packDimensionGrid(g, view);
    assert.deepEqual(g.children.map((n) => n.className), ['dim-card', 'dim-card', 'dim-card', 'dim-card', 'wave-head dim-wave', 'dim-card', 'dim-card']);
    assert.equal(g.getAttribute('data-packed'), null);
  });

  test('two columns: the tallest card first, each card into the shortest column, source order inside a column', () => {
    const g = grid();
    g.clientWidth = 744; // (744 + 12) / (360 + 12) gives 2 columns
    render.packDimensionGrid(g, view);
    assert.deepEqual(g.children.map((n) => n.className), ['dim-lanes', 'wave-head dim-wave', 'dim-lanes']);
    for (const lanes of byClass(g, 'dim-lanes')) assert.deepEqual(lanes.children.map((n) => n.className), ['dim-lane', 'dim-lane']);
    // b (300) goes first into column 1; a, c and d then fill the shorter column 2.
    // The wave heading starts a new set of columns.
    assert.deepEqual(layout(g), [[['b'], ['a', 'c', 'd']], 'Wave 1', [['e'], ['f']]]);
    assert.equal(g.getAttribute('data-packed'), '2:744');
  });

  test('a new width packs again from the source order', () => {
    const g = grid();
    g.clientWidth = 744;
    render.packDimensionGrid(g, view);
    g.clientWidth = 1116; // 3 columns
    render.packDimensionGrid(g, view);
    for (const lanes of byClass(g, 'dim-lanes')) assert.equal(lanes.children.length, 3);
    assert.deepEqual(layout(g), [[['b'], ['a', 'd'], ['c']], 'Wave 1', [['e'], ['f'], []]]);
    assert.equal(g.getAttribute('data-packed'), '3:1116');
    g.clientWidth = 300; // narrower than one column: 1 column
    render.packDimensionGrid(g, view);
    assert.deepEqual(layout(g), [[['a', 'b', 'c', 'd']], 'Wave 1', [['e', 'f']]]);
  });

  test('the same width and column count leave the grid as it is', () => {
    const g = grid();
    g.clientWidth = 744;
    render.packDimensionGrid(g, view);
    const lanes = g.children[0];
    render.packDimensionGrid(g, view);
    assert.equal(g.children[0], lanes);
  });
});

describe('render fixesBody', () => {
  const fixes = render.TILE_BODIES.fixes;
  const item = (status, extra) => Object.assign({ title: 'T ' + status, severity: 'high', file: 'a.go', line: 4, status }, extra);

  test('no fix gives the No fixes yet line', () => {
    for (const detail of [{ kind: 'fixes' }, { kind: 'fixes', fixes: [] }]) {
      const out = fixes(fakeDoc(), view, detail);
      assert.equal(out.tagName, 'p');
      assert.equal(out.className, 'generic-line');
      assert.equal(out.textContent, 'No fixes yet.');
    }
  });

  test('each of the five statuses gives its lamp and its status word', () => {
    const statuses = ['fixed', 'fixing', 'failed', 'queued', 'deferred'];
    const out = fixes(fakeDoc(), view, { kind: 'fixes', fixes: statuses.map((s) => item(s)) });
    const rows = byClass(out, 'fix-row');
    assert.equal(rows.length, 5);
    assert.deepEqual(rows.map((r) => r.children[0].className), [
      'lamp completed', 'lamp running', 'lamp failed', 'lamp stalled', 'lamp stalled',
    ]);
    assert.deepEqual(rows.map((r) => r.children[3].className), statuses.map((s) => 'fix-status ' + s));
    assert.deepEqual(rows.map((r) => r.children[3].textContent), statuses);
    assert.deepEqual(rows[0].children.map((c) => c.className), ['lamp completed', 'sev sev-high', 'fix-main', 'fix-status fixed']);
  });

  test('a row shows the title, then the file and line under it; no file gives no location line', () => {
    const out = fixes(fakeDoc(), view, { kind: 'fixes', fixes: [item('fixed'), item('queued', { file: 'docs/x.md', line: null }), item('fixing', { file: '', line: null })] });
    const rows = byClass(out, 'fix-row');
    assert.deepEqual(rows.map((r) => oneByClass(r, 'fix-title').textContent), ['T fixed', 'T queued', 'T fixing']);
    assert.deepEqual(rows.map((r) => byClass(r, 'fix-where').map((n) => n.textContent)), [['a.go:4'], ['docs/x.md'], []]);
  });

  test('the progress line counts the fixed fixes of the total, then each other status that is not 0', () => {
    const out = fixes(fakeDoc(), view, { kind: 'fixes', fixes: [item('fixed'), item('fixing'), item('queued')] });
    assert.equal(out.className, 'fixes');
    assert.equal(textOf(oneByClass(out, 'round-sum')), '1 of 3 fixed · 1 fixing · 1 queued');
    const none = fixes(fakeDoc(), view, { kind: 'fixes', fixes: [item('failed'), item('deferred'), item('deferred')] });
    assert.equal(textOf(oneByClass(none, 'round-sum')), '0 of 3 fixed · 1 failed · 2 deferred');
  });

  test('the progress bar has max the total and value the fixed count', () => {
    const out = fixes(fakeDoc(), view, { kind: 'fixes', fixes: [item('fixed'), item('fixed'), item('failed')] });
    const bar = oneByClass(out, 'fix-progress');
    assert.equal(bar.tagName, 'progress');
    assert.equal(bar.attrs.max, '3');
    assert.equal(bar.attrs.value, '2');
    assert.equal(bar.attrs['aria-label'], 'Fixes done');
    assert.deepEqual(out.children.map((n) => n.className), ['round-sum', 'fix-progress', 'fix-list']);
  });

  test('the fixture received-review tile lists its fixes', () => {
    const t = tileByName(fixtureBlock('sdlc-plugin', SHIP), 'received-review');
    assert.equal(textOf(oneByClass(t, 'round-sum')), '1 of 3 fixed · 1 failed · 1 deferred');
    assert.deepEqual(byClass(t, 'fix-title').map((n) => n.textContent), [
      'Token expiry check skips equal times', 'Error message leaks the user id', 'Docs miss the new reason field',
    ]);
    assert.deepEqual(byClass(t, 'fix-where').map((n) => n.textContent), ['internal/auth/token.go:42', 'internal/api/errors.go:17', 'docs/errors.md']);
  });
});

describe('render hardenBody', () => {
  const harden = render.TILE_BODIES.harden;
  const draw = (data) => harden(fakeDoc(), view, data === undefined ? { kind: 'harden' } : { kind: 'harden', harden: data });
  const edit = (surface, targetFile, extra) =>
    Object.assign({ surface, action: 'add', targetFile, rationale: 'Why ' + surface + ' ' + targetFile }, extra);

  test('TILE_BODIES.harden is hardenBody', () => {
    assert.equal(render.TILE_BODIES.harden, render.hardenBody);
  });

  test('the edits group by surface in surface order, then by target file in first-edit order', () => {
    const out = draw({
      edits: [
        edit('review-dimensions', 'b.md'),
        edit('plan-guardrails', 'config.toml'),
        edit('review-dimensions', 'a.md'),
        edit('review-dimensions', 'b.md', { action: 'strengthen' }),
      ],
    });
    const surfaces = byClass(out, 'hd-surface');
    assert.deepEqual(surfaces.map((s) => oneByClass(s, 'hd-surface-head').children.map((c) => c.textContent)), [
      ['plan guardrails', '1 edit'],
      ['review dimensions', '3 edits'],
    ]);
    const files = byClass(surfaces[1], 'hd-file');
    assert.deepEqual(files.map((f) => oneByClass(f, 'hd-path').textContent), ['b.md', 'a.md']);
    assert.deepEqual(byClass(files[0], 'hd-act').map((n) => n.textContent), ['add', 'strengthen']);
    assert.deepEqual(byClass(files[0], 'hd-act').map((n) => n.className), ['hd-act act-add', 'hd-act act-strengthen']);
    assert.equal(textOf(oneByClass(byClass(out, 'hd-edits')[0], 'wave-head')), 'edits4');
  });

  test('an old-form edit with no rationale and no patch shows No rationale recorded. and no patch', () => {
    const out = draw({ edits: [{ surface: 'plan-guardrails', action: 'add', targetFile: 'config.toml' }] });
    const why = oneByClass(out, 'hd-why');
    assert.equal(why.className, 'hd-why none');
    assert.equal(why.textContent, 'No rationale recorded.');
    assert.equal(byClass(out, 'hd-patch').length, 0);
  });

  test('a patch shows its line counts and diff lines; patchCut adds the cut flag and the cut line', () => {
    const patch = '@@ -1 +1,2 @@\n-old\n+new\n+more';
    const out = draw({ edits: [edit('plan-guardrails', 'config.toml', { patch, patchCut: true })] });
    const sum = oneByClass(out, 'hd-patch-sum');
    assert.deepEqual(sum.children.map((c) => c.textContent), ['patch', '+2', '−1', 'cut at 1536 bytes']);
    assert.deepEqual(byClass(out, 'hd-line').map((n) => [n.className, n.textContent]), [
      ['hd-line hunk', '@@ -1 +1,2 @@'],
      ['hd-line del', '-old'],
      ['hd-line add', '+new'],
      ['hd-line add', '+more'],
      ['hd-line cut', '… patch cut'],
    ]);
    const whole = draw({ edits: [edit('plan-guardrails', 'config.toml', { patch: '+x' })] });
    assert.equal(byClass(whole, 'hd-cutflag').length, 0);
    assert.equal(byClass(whole, 'cut').length, 0);
  });

  test('the run row shows interrupted and a stalled lamp from record.interrupted, not from phase', () => {
    const out = draw({
      clusters: [
        { trigger: 'cluster:a', phase: 'started', interrupted: false, classification: 'user-code', applied: 1, skipped: 2 },
        { trigger: 'cluster:b', phase: 'done', interrupted: true, classification: 'plugin-defect', applied: 0, skipped: 0 },
      ],
    });
    const rows = byClass(out, 'hd-row');
    assert.equal(rows.length, 2);
    assert.deepEqual(rows.map((r) => r.children[0].className), ['lamp completed', 'lamp stalled']);
    assert.deepEqual(rows.map((r) => byClass(r, 'hd-cutflag').map((n) => n.textContent)), [[], ['interrupted']]);
    assert.deepEqual(rows.map((r) => oneByClass(r, 'hd-row-text').textContent), ['cluster:a', 'cluster:b']);
    assert.equal(oneByClass(rows[0], 'hd-row-text').attrs.title, 'cluster:a');
    assert.deepEqual(rows.map((r) => oneByClass(r, 'lens-chip').className), ['lens-chip', 'lens-chip issues']);
    assert.equal(oneByClass(rows[0], 'hd-row-meta').children[1].textContent, '1 applied · 2 skipped');
  });

  test('the malformed marker counts the records that could not be read', () => {
    const one = oneByClass(draw({ malformed: 1 }), 'hd-bad');
    assert.equal(one.textContent, '1 harden record could not be read. The other records show below.');
    assert.equal(one.attrs.role, 'status');
    const out = draw({ malformed: 3 });
    assert.equal(out.children[0].className, 'hd-bad');
    assert.equal(out.children[0].textContent, '3 harden records could not be read. The other records show below.');
    assert.equal(byClass(draw({ malformed: 0 }), 'hd-bad').length, 0);
  });

  test('an absent funnel shows each funnel row at 0', () => {
    const out = draw({});
    const rows = byClass(out, 'hd-funnel-row');
    assert.deepEqual(rows.map((r) => [r.children[0].textContent, r.children[2].textContent]), [
      ['fix now', '0'], ['stays deferred', '0'], ['evidence only', '0'], ['suppressed', '0'], ['lone disagree', '0'],
    ]);
    assert.deepEqual(byClass(out, 'hd-bar').map((b) => [b.attrs.max, b.attrs.value]), Array(5).fill(['1', '0']));
  });

  test('the funnel bars share the largest count as max', () => {
    const out = draw({ funnel: { fixNow: 4, staysDeferred: 1, evidenceOnly: 0, suppressed: 2, loneDisagree: 0 } });
    assert.deepEqual(byClass(out, 'hd-bar').map((b) => [b.className, b.attrs.max, b.attrs.value]), [
      ['hd-bar fix', '4', '4'], ['hd-bar def', '4', '1'], ['hd-bar ev', '4', '0'], ['hd-bar off', '4', '2'], ['hd-bar off', '4', '0'],
    ]);
  });

  test('empty lists show their empty lines', () => {
    for (const data of [undefined, {}, { edits: [], clusters: [], held: [], timeline: [] }]) {
      const out = draw(data);
      assert.deepEqual(byClass(out, 'generic-line').map((n) => n.textContent), ['No edit applied.', 'No fix pass.', 'Nothing held back.']);
      assert.equal(byClass(out, 'hd-row').length, 0);
      assert.equal(byClass(out, 'hd-tl').length, 0);
      assert.equal(byClass(out, 'hd-bad').length, 0);
    }
  });

  test('the fix pass shows K of T fixed and no failed part', () => {
    const out = draw({ fixPass: { fixed: 1, total: 3, failed: 2 } });
    assert.equal(textOf(oneByClass(out, 'round-sum')), '1 of 3 fixed');
    const bar = oneByClass(out, 'fix-progress');
    assert.deepEqual([bar.attrs.max, bar.attrs.value, bar.attrs['aria-label']], ['3', '1', 'Fixes done']);
  });

  test('the held row shows the target file, the label and the deferred item', () => {
    const out = draw({
      held: [
        { surface: 'review-dimensions', action: 'merge', targetFile: 'cache.md', reason: 'pending-stored', label: 'stored as a deferred item', deferredId: 'd-1' },
        { surface: 'plan-guardrails', action: 'remove', targetFile: 'config.toml', reason: 'pending-not-stored', label: 'not stored' },
      ],
    });
    const held = byClass(out, 'hd-held')[0];
    assert.equal(textOf(oneByClass(held, 'wave-head')), 'held back for a person2');
    assert.deepEqual(byClass(held, 'hd-why').map((n) => n.textContent), ['stored as a deferred item', 'not stored']);
    assert.deepEqual(byClass(held, 'hd-path').map((n) => n.textContent), ['cache.md', 'deferred item d-1', 'config.toml']);
    assert.deepEqual(byClass(held, 'hd-act').map((n) => n.className), ['hd-act act-merge', 'hd-act act-remove']);
  });

  test('the timeline shows a clock time, or a dash for a time that does not parse', () => {
    const out = draw({ timeline: [{ at: '2026-10-27T07:31:00Z', decision: 'fix pass started' }, { at: '', decision: 'held' }] });
    const rows = byClass(out, 'hd-tl');
    assert.match(rows[0].children[0].textContent, /^\d{2}:\d{2}$/);
    assert.equal(rows[1].children[0].textContent, '—');
    assert.deepEqual(rows.map((r) => r.children[1].textContent), ['fix pass started', 'held']);
  });

  test('the fixture identity-service harden tile is wide and shows the stored detail', () => {
    const block = fixtureBlock('identity-service', (p) => p.branch === 'feat/int-4305-http-stat');
    const t = tileByName(block, 'harden');
    assert.ok(t, 'no harden tile');
    assert.ok(classesOf(t).includes('wide'));
    assert.equal(oneByClass(t, 'hd-bad').textContent, '1 harden record could not be read. The other records show below.');
    assert.deepEqual(byClass(t, 'hd-cutflag').map((n) => n.textContent), ['cut at 1536 bytes', 'interrupted']);
    assert.equal(textOf(oneByClass(t, 'round-sum')), '2 of 2 fixed');
    assert.deepEqual(byClass(byClass(t, 'hd-held')[0], 'hd-why').map((n) => n.textContent), ['stored as a deferred item']);
    assert.deepEqual(byClass(t, 'hd-why').map((n) => n.textContent).slice(0, 2), ['Two reviews found the same missing check.', 'No rationale recorded.']);
  });
});

describe('render issue rows', () => {
  const issues = [
    { source: 'review', severity: 'critical', text: 'a', file: 'x.go', line: '1', ref: 'security' },
    { source: 'state', severity: 'info', text: 'b', file: '', line: '', ref: '' },
  ];

  test('each issue row is a button with the key issue:<pipeline id>:<index>', () => {
    const t = render.issuesTile(fakeDoc(), view, pipeline({ id: 'ship-5', issues }), true, FIXTURE_NOW, 'UTC');
    const rows = byClass(t, 'issue-row');
    assert.deepEqual(rows.map((r) => r.tagName), ['button', 'button']);
    assert.deepEqual(rows.map((r) => r.attrs.type), ['button', 'button']);
    assert.deepEqual(rows.map((r) => r.attrs['data-detail']), ['issue:ship-5:0', 'issue:ship-5:1']);
    assert.equal(rows[0].children[0].className, 'sev sev-critical');
  });
});

describe('render rows and the detail lookup, over the fixture', () => {
  const keys = [];
  const rows = [];
  for (const repo of FIXTURE.repos) {
    for (const p of repo.pipelines) {
      rows.push(...detailButtons(render.pipelineBlock(fakeDoc(), view, repo, p, { now: FIXTURE_NOW, tz: 'UTC' })));
    }
  }
  rows.push(...detailButtons(render.activityPanel(fakeDoc(), view, FIXTURE.repos, new Set())));
  for (const row of rows) keys.push(row.attrs['data-detail']);

  test('activity, issue, and finding rows are buttons of type button', () => {
    assert.ok(rows.length > 0);
    for (const row of rows) {
      assert.equal(row.tagName, 'button');
      assert.equal(row.attrs.type, 'button');
    }
  });

  test('the rows cover the five item kinds, and every key is different', () => {
    assert.deepEqual([...new Set(keys.map((k) => k.split(':')[0]))].sort(), ['deferred', 'finding', 'issue', 'learning', 'queue-row']);
    assert.equal(new Set(keys).size, keys.length);
  });

  test('every key finds its item again in the snapshot', () => {
    for (const key of keys) assert.ok(view.detailItem(FIXTURE, key), key);
  });
});

describe('render Archive button', () => {
  const head = (extra) => render.blockHead(fakeDoc(), view, REPO, pipeline(extra), false, 0);

  test('a completed, failed, or stalled row gets one button with the three data attributes', () => {
    for (const status of ['completed', 'failed', 'stalled']) {
      const button = oneByClass(head({ status }), 'archive-btn');
      assert.equal(button.tagName, 'button');
      assert.equal(button.textContent, '');
      assert.deepEqual(button.attrs, {
        type: 'button',
        'data-archive': 'ship-1',
        'data-repo': '/src/app',
        'data-status': status,
        'aria-label': 'Archive',
        title: 'Archive this run',
      });
    }
  });

  test('a running row gets none, and neither does a row with an unknown status or no id', () => {
    assert.equal(byClass(head({ status: 'running' }), 'archive-btn').length, 0);
    assert.equal(byClass(head({ status: 'constructor' }), 'archive-btn').length, 0);
    assert.equal(byClass(head({ status: 'completed', id: '' }), 'archive-btn').length, 0);
  });

  test('the icon is the first item of the side group, before the repo and far from the details toggle', () => {
    const side = oneByClass(head({ status: 'failed', issues: [{ text: 'a' }] }), 'pipe-side');
    assert.deepEqual(side.children.map((c) => c.className), ['archive-btn', 'pipe-repo', 'issue-chip', 'pipe-status failed', 'fold-btn']);
  });

  test('the button is not a step tile: every child of .step-detail stays a details element', () => {
    const block = render.pipelineBlock(fakeDoc(), view, REPO, pipeline({ status: 'completed' }), { collapsed: true, selected: 0 });
    oneByClass(block, 'archive-btn');
    for (const child of oneByClass(block, 'step-detail').children) assert.equal(child.tagName, 'details');
  });

  test('over the fixture: one button for each completed, failed, or stalled pipeline, none for a running one', () => {
    for (const repo of FIXTURE.repos) {
      for (const p of repo.pipelines) {
        const buttons = byClass(render.pipelineBlock(fakeDoc(), view, repo, p, { now: FIXTURE_NOW, tz: 'UTC' }), 'archive-btn');
        const want = ['completed', 'failed', 'stalled'].includes(p.status) ? 1 : 0;
        assert.equal(buttons.length, want, p.id);
        if (want) {
          assert.equal(buttons[0].attrs['data-archive'], p.id);
          assert.equal(buttons[0].attrs['data-repo'], repo.root);
          assert.equal(buttons[0].attrs['data-status'], p.status);
        }
      }
    }
  });
});

describe('render commandGroupTable', () => {
  const groups = [
    { label: 'go', programs: ['go'], count: 2, share: 0.67, majority: true, lastAt: '2026-10-08T14:21:02Z' },
    { label: 'git + go + task', programs: ['git', 'go', 'task'], count: 1, share: 0.33, majority: false, lastAt: '2026-10-08T11:12:08Z' },
  ];

  test('no table for no groups', () => {
    assert.equal(render.commandGroupTable(fakeDoc(), []), null);
    assert.equal(render.commandGroupTable(fakeDoc(), undefined), null);
  });

  test('a head row, then one row for each group: label, count, share as a percent, and the mark', () => {
    const table = render.commandGroupTable(fakeDoc(), groups);
    assert.equal(table.tagName, 'table');
    assert.equal(table.className, 'cmd-groups');
    assert.deepEqual(findAll(table, (n) => n.tagName === 'th').map((n) => n.textContent), ['command', 'count', 'share', 'majority']);
    const body = findAll(table, (n) => n.tagName === 'tbody')[0];
    assert.deepEqual(body.children.map((r) => r.children.slice(0, 3).map((c) => c.textContent)), [
      ['go', '2', '67%'],
      ['git + go + task', '1', '33%'],
    ]);
  });

  test('only the majority group has the mark: a hidden glyph and the word yes for a screen reader', () => {
    const body = findAll(render.commandGroupTable(fakeDoc(), groups), (n) => n.tagName === 'tbody')[0];
    assert.deepEqual(body.children.map((r) => r.className), ['cg-row majority', 'cg-row']);
    const mark = oneByClass(body.children[0], 'cg-mark');
    assert.equal(oneByClass(mark, 'cg-glyph').textContent, '◆');
    assert.equal(oneByClass(mark, 'cg-glyph').attrs['aria-hidden'], 'true');
    assert.equal(oneByClass(mark, 'sr-only').textContent, 'yes');
    assert.equal(oneByClass(body.children[1], 'cg-mark').children.length, 0);
  });

  test('a share of 1 reads 100%, and markup in a label stays text', () => {
    const table = render.commandGroupTable(fakeDoc(), [{ label: '<b>x</b>', programs: [], count: 3, share: 1, majority: true, lastAt: '' }]);
    assert.equal(oneByClass(table, 'cg-share').textContent, '100%');
    const label = oneByClass(table, 'cg-label');
    assert.equal(label.textContent, '<b>x</b>');
    assert.equal(label.children.length, 0);
  });

  test('the session tile puts the table after the short id and before the timeline rows', () => {
    const session = FIXTURE.repos[0].sessions[0];
    const t = render.sessionTile(fakeDoc(), view, session, true, 'UTC');
    assert.deepEqual(t.children.slice(1, 3).map((c) => c.className), ['sec-id', 'cmd-groups']);
    assert.equal(t.children[3].className, 'timeline-row');
    const labels = byClass(t, 'cg-label').map((n) => n.textContent);
    assert.deepEqual(labels, session.commandGroups.map((g) => g.label));
    assert.equal(byClass(t, 'majority').length, 1);
  });

  test('a session with no command groups has no table', () => {
    const t = render.sessionTile(fakeDoc(), view, { id: 's1', counts: {}, commandGroups: [], timeline: [] }, true, 'UTC');
    assert.equal(byClass(t, 'cmd-groups').length, 0);
    const bare = render.sessionTile(fakeDoc(), view, { id: 's1', counts: {}, timeline: [] }, true, 'UTC');
    assert.equal(byClass(bare, 'cmd-groups').length, 0);
  });
});

describe('render detailBody', () => {
  test('title with tabindex -1, a metadata list of dt and dd, and the text, from a deferred item', () => {
    const item = view.detailItem(FIXTURE, 'deferred:d-12');
    const body = render.detailBody(fakeDoc(), item);
    assert.equal(body.className, 'detail-body');
    assert.deepEqual(body.children.map((c) => c.className), ['detail-heading', 'detail-meta', 'detail-text']);
    const heading = body.children[0];
    assert.equal(heading.tagName, 'h2');
    assert.equal(heading.attrs.tabindex, '-1');
    assert.equal(heading.textContent, item.title);
    const list = body.children[1];
    assert.equal(list.tagName, 'dl');
    assert.deepEqual(list.children.map((c) => c.tagName), item.meta.flatMap(() => ['dt', 'dd']));
    assert.deepEqual(list.children.map((c) => c.textContent), item.meta.flat());
    assert.equal(body.children[2].textContent, item.text);
    assert.equal(body.children[2].textContent, 'shipRunInFlight has no failed terminal case');
  });

  test('a learning item has an empty text element that the page fills later', () => {
    const item = view.detailItem(FIXTURE, 'learning:l-21');
    const body = render.detailBody(fakeDoc(), item);
    const text = oneByClass(body, 'detail-text');
    assert.equal(text.textContent, '');
    text.textContent = 'body from the server';
    assert.equal(textOf(oneByClass(body, 'detail-text')), 'body from the server');
  });

  test('an item with no metadata has no dl; a missing item gives an empty title and text', () => {
    const none = render.detailBody(fakeDoc(), { title: 't', text: 'x', meta: [] });
    assert.deepEqual(none.children.map((c) => c.className), ['detail-heading', 'detail-text']);
    const gone = render.detailBody(fakeDoc(), null);
    assert.deepEqual(gone.children.map((c) => [c.className, c.textContent]), [['detail-heading', ''], ['detail-text', '']]);
    assert.equal(gone.children[0].attrs.tabindex, '-1');
  });

  test('markup in the title, the metadata, and the text stays text; no style, link, or handler attribute', () => {
    const body = render.detailBody(fakeDoc(), {
      title: '<b>t</b>',
      text: '<img src=x onerror=alert(1)>\nline two',
      meta: [['<i>k</i>', '<u>v</u>']],
    });
    assert.equal(oneByClass(body, 'detail-heading').textContent, '<b>t</b>');
    assert.equal(oneByClass(body, 'detail-text').textContent, '<img src=x onerror=alert(1)>\nline two');
    assert.deepEqual(byClass(body, 'detail-meta')[0].children.map((c) => c.textContent), ['<i>k</i>', '<u>v</u>']);
    for (const n of findAll(body, (x) => ['h2', 'dt', 'dd'].includes(x.tagName) || classesOf(x).includes('detail-text'))) {
      assert.equal(n.children.length, 0, n.tagName);
    }
    for (const n of findAll(body, () => true)) {
      for (const k of Object.keys(n.attrs)) assert.equal(k, 'tabindex', `attribute ${k} on ${n.tagName}`);
    }
  });
});

describe('render itemEditor', () => {
  const build = (edit) => render.itemEditor(fakeDoc(), view, edit);
  // The fake document has no select: an editor starts with no value.
  const shown = (editor) => ['field', 'save', 'cancel', 'reload'].filter((name) => !editor[name].hidden);

  test('loading, failed and gone show a message and no field', () => {
    const editor = build(editAfter(EDIT_OPEN));
    assert.deepEqual(shown(editor), []);
    assert.equal(oneByClass(editor.node, 'edit-message').textContent, 'Loading…');
    editor.sync(editAfter(EDIT_OPEN, { type: 'read', status: 404, body: null }));
    assert.deepEqual(shown(editor), []);
    assert.equal(oneByClass(editor.node, 'edit-message').textContent, 'This item is no longer open.');
    editor.sync(editAfter(EDIT_OPEN, { type: 'read', status: 500, body: null }));
    assert.deepEqual(shown(editor), ['reload']);
  });

  test('Save and Cancel are active in dirty only', () => {
    const editor = build(editClean());
    assert.deepEqual(shown(editor), ['field', 'save', 'cancel']);
    for (const [edit, active] of [[editClean(), false], [editDirty(), true], [editSaving(), false], [editConflict(), false]]) {
      editor.sync(edit);
      assert.deepEqual([editor.save.disabled, editor.cancel.disabled], [!active, !active], edit.status);
      assert.deepEqual([editor.field.readOnly, editor.menu.disabled], [edit.status === 'saving', edit.status === 'saving']);
    }
  });

  test('sync writes the field only when the text differs, so the cursor stays', () => {
    const editor = build(editClean());
    let value = editor.field.value;
    let writes = 0;
    Object.defineProperty(editor.field, 'value', { get: () => value, set: (v) => { writes += 1; value = v; } });
    value = 'my text';
    editor.sync(editDirty());
    editor.sync(view.editNext(editDirty(), { type: 'warn' }));
    editor.sync(editSaving());
    assert.equal(writes, 0);
    editor.sync(editConflict());
    assert.deepEqual([writes, value], [1, 'text of another session']);
  });

  test('the priority menu shows for a deferred item only', () => {
    const editor = build(editClean());
    const label = oneByClass(editor.node, 'edit-menu');
    assert.equal(label.hidden, false);
    assert.equal(editor.menu.value, 'medium');
    assert.deepEqual(editor.menu.children.map((o) => o.value), ['', 'high', 'medium', 'low']);
    editor.sync(editAfter(EDIT_OPEN, { type: 'read', status: 200, body: itemBody({}, { kind: 'learning', priority: '' }) }));
    assert.equal(label.hidden, true);
  });

  test('a priority outside the menu shows the empty option', () => {
    const editor = build(editAfter(EDIT_OPEN, { type: 'read', status: 200, body: itemBody({}, { priority: 'urgent' }) }));
    assert.equal(editor.menu.value, '');
  });

  test('a refused save shows the new text in the field and the text of the user below it', () => {
    const editor = build(editClean());
    assert.equal(oneByClass(editor.node, 'edit-theirs').hidden, true);
    editor.sync(editConflict());
    assert.equal(editor.field.value, 'text of another session');
    assert.equal(oneByClass(editor.node, 'edit-theirs').hidden, false);
    assert.equal(oneByClass(editor.node, 'edit-theirs-text').textContent, 'my text');
  });

  test('markup in each text stays text', () => {
    const html = '<img src=x onerror=alert(1)>';
    const edit = Object.assign(editConflict(), { body: html, theirs: html, message: html });
    const editor = build(edit);
    assert.equal(editor.field.value, html);
    for (const cls of ['edit-theirs-text', 'edit-message']) {
      const node = oneByClass(editor.node, cls);
      assert.deepEqual([node.textContent, node.children.length], [html, 0], cls);
    }
  });
});

describe('render repeatList', () => {
  test('an item with no repeat has no list', () => {
    assert.equal(render.repeatList(fakeDoc(), view.detailItem(FIXTURE, 'deferred:d-13')), null);
    assert.equal(render.repeatList(fakeDoc(), { title: 't' }), null);
  });

  test('one button for each repeat, with its key; no data-detail, which names a row of the page', () => {
    const list = render.repeatList(fakeDoc(), view.detailItem(FIXTURE, 'deferred:d-12'));
    const buttons = byClass(list, 'repeat-link');
    assert.equal(list.children[0].textContent, 'Repeats (2)');
    assert.deepEqual(buttons.map((b) => [b.tagName, b.attrs.type, b.textContent, b.attrs['data-repeat']]), [
      ['button', 'button', 'Repeat d-9', 'repeat:d-9'],
      ['button', 'button', 'Repeat d-10', 'repeat:d-10'],
    ]);
    for (const b of buttons) assert.equal(b.attrs['data-detail'], undefined);
  });

  test('the list of a repeat starts with the root item and marks the open repeat', () => {
    const list = render.repeatList(fakeDoc(), view.detailItem(FIXTURE, 'repeat:d-10'));
    assert.equal(list.children[0].textContent, 'Repeats (2)');
    assert.deepEqual(byClass(list, 'repeat-link').map((b) => [b.textContent, b.attrs['data-repeat'], b.attrs['aria-current']]), [
      ['Root item d-12', 'deferred:d-12', undefined],
      ['Repeat d-9', 'repeat:d-9', undefined],
      ['Repeat d-10', 'repeat:d-10', 'true'],
    ]);
  });
});

describe('render explorersBody with review rounds', () => {
  const explorers = [{ name: 'area', status: 'done', total: 1, findings: [{ summary: 'one', ref: '' }] }];
  const rounds = [
    { n: 1, status: 'Issues Found', found: 3, fixed: 3, lenses: [{ name: 'risk', verdict: 'Issues Found' }] },
    { n: 2, status: 'Approved', found: 0, fixed: 0, lenses: [{ name: 'risk', verdict: 'Approved' }] },
  ];

  test('no rounds, or an empty list, gives the explorer grid alone', () => {
    for (const detail of [{ kind: 'explorers', explorers }, { kind: 'explorers', explorers, rounds: [], maxRounds: 5 }]) {
      const body = render.explorersBody(fakeDoc(), view, detail);
      assert.equal(body.className, 'waves');
      assert.equal(byClass(body, 'round-row').length, 0);
    }
  });

  test('rounds append the rounds table under the grid, with a review rounds heading', () => {
    const body = render.explorersBody(fakeDoc(), view, { kind: 'explorers', explorers, rounds, maxRounds: 5 });
    assert.deepEqual(body.children.map((c) => c.className), ['waves', 'wave-head', '']);
    assert.equal(body.children[1].textContent, 'review rounds');
    const table = body.children[2];
    assert.equal(byClass(body.children[0], 'round-row').length, 0);
    const rows = byClass(table, 'round-row');
    assert.deepEqual(rows.map((r) => r.className), ['round-row head', 'round-row', 'round-row']);
    assert.deepEqual(rows[1].children.slice(0, 3).map((c) => c.textContent), ['round 1', '3', '3']);
    assert.deepEqual(rows[2].children.slice(0, 3).map((c) => c.textContent), ['round 2', 'none', '–']);
  });

  test('the fixture: the ship plan station lists its rounds, the plan explore station does not', () => {
    const ship = tileByName(fixtureBlock('sdlc-plugin', SHIP), 'plan');
    const detail = stepOf(fixturePipeline('sdlc-plugin', SHIP), 'plan').detail;
    assert.equal(detail.maxRounds, 5);
    assert.equal(byClass(ship, 'round-row').filter((r) => !classesOf(r).includes('head')).length, detail.rounds.length);
    assert.ok(classesOf(ship).includes('wide'));
    assert.equal(byClass(tileByName(fixtureBlock('sdlc-plugin', PLAN), 'explore'), 'round-row').length, 0);
  });
});

describe('render execute stations', () => {
  const step = {
    name: 'execute',
    status: 'completed',
    detail: { kind: 'waves', waves: [{ number: 1, status: 'completed', committedSha: '', tasks: [{ id: 'T1', name: 'a', status: 'completed' }] }] },
  };

  test('a ship execute station and a standalone wave station use the same wavesBody', () => {
    assert.equal(render.TILE_BODIES.waves, render.wavesBody);
    const ship = render.stepTile(fakeDoc(), view, pipeline({ kind: 'ship', commitWaves: true }), step, 0, true, false);
    const solo = render.stepTile(fakeDoc(), view, pipeline({ kind: 'execute', commitWaves: true }), step, 0, true, false);
    assert.deepEqual(shape(ship), shape(solo));
    assert.equal(ship.className, 'step-sec wide');
  });

  test('over the fixture: both stations are wide and each wave is a wave-block with a wave head first', () => {
    const tiles = [
      tileByName(fixtureBlock('sdlc-plugin', SHIP), 'execute'),
      tilesOf(fixtureBlock('payments-service', EXECUTE)).find((t) => byClass(t, 'wave-block').length > 0),
    ];
    for (const t of tiles) {
      assert.ok(classesOf(t).includes('wide'));
      for (const block of byClass(t, 'wave-block')) assert.equal(block.children[0].className, 'wave-head');
    }
  });
});

describe('render historyTable', () => {
  const repos = [
    { root: '/a', name: 'a', history: [
      { kind: 'ship', branch: 'feat/a', outcome: 'success', startedAt: '', endedAt: '2026-10-08T14:00:00Z', durationMs: 2460000,
        planStartedAt: '2026-10-08T12:00:00Z', planDurationMs: 1320000, totalMs: 7200000 },
      { kind: 'plan', branch: 'main', outcome: 'failure', startedAt: '', endedAt: '2026-10-08T10:00:00Z', durationMs: 26000, totalMs: 26000 },
    ] },
    { root: '/b', name: 'b', history: [
      { kind: 'execute', branch: 'fix/b', outcome: 'partial', startedAt: '', endedAt: '2026-10-08T12:00:00Z', durationMs: 3720000, totalMs: 3720000 },
    ] },
  ];
  const now = Date.parse('2026-10-08T14:30:00Z');
  // The head names; a sort control adds an arrow glyph after its name.
  const heads = (table) => findAll(table, (n) => n.tagName === 'th').map((n) => textOf(n).replace(/[↕▲▼]/g, ''));
  const rowsOf = (panel) => findAll(oneByClass(panel, 'hist'), (n) => n.tagName === 'tbody')[0].children;
  const chipsOf = (panel) => oneByClass(panel, 'hist-filter').children;

  // now → after row: History head.
  test('Finished runs (n), the column heads, and one row of each outcome, newest first', () => {
    const panel = render.historyTable(fakeDoc(), view, repos, new Set(), now, 'UTC');
    assert.equal(panel.className, 'list-panel hist-panel');
    assert.equal(textOf(oneByClass(panel, 'list-title')), 'Finished runs (3)');
    const table = oneByClass(panel, 'hist');
    assert.equal(table.tagName, 'table');
    // The first head holds the select-all box and has no name.
    assert.deepEqual(heads(table), ['', 'outcome', 'kind', 'branch', 'repo', 'finished', 'plan', 'ship', 'total']);
    const rows = rowsOf(panel);
    assert.deepEqual(rows.map((r) => oneByClass(r, 'out').className), ['out success', 'out partial', 'out failure']);
    assert.deepEqual(rows.map((r) => textOf(oneByClass(r, 'out'))), ['✓success', '◐partial', '✕failure']);
    assert.equal(oneByClass(rows[0], 'out').children[0].attrs['aria-hidden'], 'true');
    assert.deepEqual(rows[1].children.slice(2).map((c) => c.textContent), [
      'execute', 'fix/b', 'b', view.relativeWhen('2026-10-08T12:00:00Z', now, 'UTC'), '—', '—', view.formatDuration(3720000),
    ]);
    assert.deepEqual(rows[1].children.slice(5).map((c) => c.textContent), ['2h ago', '—', '—', '1h 02m']);
    assert.deepEqual(rows[0].children.map((c) => c.className),
      ['h-pick', '', 'h-kind', 'h-branch', 'h-repo', 'h-when', 'h-dur', 'h-dur', 'h-dur']);
  });

  test('the plan, ship and total cells follow the column table', () => {
    const rows = rowsOf(render.historyTable(fakeDoc(), view, repos, new Set(), now, 'UTC'));
    // ship row: plan from planDurationMs, ship from durationMs, total from totalMs.
    assert.deepEqual(rows[0].children.slice(6).map((c) => c.textContent), ['22m', '41m', '2h 00m']);
    // plan row: plan from durationMs, no ship time.
    assert.deepEqual(rows[2].children.slice(6).map((c) => c.textContent), ['26s', '—', '26s']);
  });

  // now → after row: History controls.
  test('the controls: outcome chips, then finished, plan, ship and total sort buttons, none active at page load', () => {
    const panel = render.historyTable(fakeDoc(), view, repos, new Set(), now, 'UTC');
    const bar = oneByClass(panel, 'hist-filter');
    assert.equal(bar.attrs.role, 'group');
    const chips = chipsOf(panel);
    assert.deepEqual(chips.map((c) => c.attrs['data-hist-outcome']), ['all', 'success', 'failure', 'partial']);
    assert.deepEqual(chips.map((c) => oneByClass(c, 'chip-n').textContent), ['3', '1', '1', '1']);
    assert.deepEqual(chips.map((c) => c.attrs['aria-pressed']), ['true', 'false', 'false', 'false']);
    for (const c of chips) assert.equal(c.attrs.type, 'button');
    const sorts = byClass(panel, 'sort-btn');
    assert.deepEqual(sorts.map((b) => b.attrs['data-hist-sort']), ['finished', 'plan', 'ship', 'total']);
    assert.deepEqual(sorts.map((b) => b.className), ['sort-btn', 'sort-btn', 'sort-btn', 'sort-btn']);
    assert.deepEqual(byClass(panel, 'sortable').map((th) => th.attrs['aria-sort']), ['none', 'none', 'none', 'none']);
  });

  test('a chip filters the rows', () => {
    const ui = Object.assign(view.defaultUi(), { historyOutcome: 'partial' });
    const panel = render.historyTable(fakeDoc(), view, repos, new Set(), now, 'UTC', ui);
    assert.deepEqual(rowsOf(panel).map((r) => oneByClass(r, 'out').className), ['out partial']);
    assert.equal(textOf(oneByClass(panel, 'list-title')), 'Finished runs (1)');
    assert.deepEqual(chipsOf(panel).map((c) => c.attrs['aria-pressed']), ['false', 'false', 'false', 'true']);
  });

  test('another outcome gets its own chip after the three known ones', () => {
    const withDone = [{ root: '/a', name: 'a', history: repos[0].history.concat([
      { kind: 'plan', branch: 'main', outcome: 'done', endedAt: '2026-10-08T09:00:00Z', durationMs: 1000, totalMs: 1000 },
    ]) }];
    const chips = chipsOf(render.historyTable(fakeDoc(), view, withDone, new Set(), now, 'UTC'));
    assert.deepEqual(chips.map((c) => c.attrs['data-hist-outcome']), ['all', 'success', 'failure', 'partial', 'done']);
    assert.deepEqual(chips.map((c) => oneByClass(c, 'chip-n').textContent), ['3', '1', '1', '0', '1']);
  });

  test('a chosen chip with count 0 stays active with the "No runs match this filter" line', () => {
    for (const outcome of ['partial', 'done']) {
      const ui = Object.assign(view.defaultUi(), { historyOutcome: outcome });
      const panel = render.historyTable(fakeDoc(), view, [repos[0]], new Set(), now, 'UTC', ui);
      const chip = chipsOf(panel).find((c) => c.attrs['data-hist-outcome'] === outcome);
      assert.ok(chip, outcome);
      assert.equal(chip.attrs['aria-pressed'], 'true', outcome);
      assert.equal(oneByClass(chip, 'chip-n').textContent, '0', outcome);
      assert.equal(byClass(panel, 'hist').length, 0, outcome);
      const line = oneByClass(panel, 'generic-line');
      assert.equal(line.attrs['data-empty'], 'no-history-outcome');
      assert.equal(line.textContent, 'No runs match this filter');
    }
  });

  test('an active sort control shows its order', () => {
    const ui = Object.assign(view.defaultUi(), { historySort: { key: 'total', dir: 'desc' } });
    const panel = render.historyTable(fakeDoc(), view, repos, new Set(), now, 'UTC', ui);
    assert.deepEqual(byClass(panel, 'sort-btn').map((b) => b.className), ['sort-btn', 'sort-btn', 'sort-btn', 'sort-btn on']);
    assert.deepEqual(byClass(panel, 'sortable').map((th) => th.attrs['aria-sort']), ['none', 'none', 'none', 'descending']);
    assert.deepEqual(byClass(panel, 'sort-arrow').map((a) => a.textContent), ['↕', '↕', '↕', '▼']);
    assert.deepEqual(rowsOf(panel).map((r) => oneByClass(r, 'h-branch').textContent), ['feat/a', 'fix/b', 'main']);
  });

  test('drawn twice with the same ui and new data, the table keeps the active chip and sort', () => {
    const ui = view.defaultUi();
    ui.historyOutcome = 'success';
    ui.historySort = view.nextHistorySort(ui.historySort, 'finished');
    ui.historySort = view.nextHistorySort(ui.historySort, 'finished'); // oldest first
    render.historyTable(fakeDoc(), view, repos, new Set(), now, 'UTC', ui);
    const fresh = [{ root: '/a', name: 'a', history: repos[0].history.concat([
      { kind: 'ship', branch: 'feat/new', outcome: 'success', endedAt: '2026-10-08T14:20:00Z', durationMs: 60000, totalMs: 60000 },
    ]) }];
    const panel = render.historyTable(fakeDoc(), view, fresh, new Set(), now, 'UTC', ui);
    const active = chipsOf(panel).filter((c) => c.attrs['aria-pressed'] === 'true');
    assert.deepEqual(active.map((c) => c.attrs['data-hist-outcome']), ['success']);
    assert.deepEqual(byClass(panel, 'sortable').map((th) => th.attrs['aria-sort']), ['ascending', 'none', 'none', 'none']);
    assert.deepEqual(rowsOf(panel).map((r) => oneByClass(r, 'h-branch').textContent), ['feat/a', 'feat/new']);
  });

  test('the scope keeps rows of the repos in scope only', () => {
    const panel = render.historyTable(fakeDoc(), view, repos, new Set(['/b']), now, 'UTC');
    assert.equal(textOf(oneByClass(panel, 'list-title')), 'Finished runs (1)');
    assert.deepEqual(byClass(panel, 'h-repo').map((n) => n.textContent), ['b']);
  });

  test('no rows shows the no-history empty state and no table', () => {
    const panel = render.historyTable(fakeDoc(), view, repos, new Set(['/c']), now, 'UTC');
    assert.equal(textOf(oneByClass(panel, 'list-title')), 'Finished runs (0)');
    assert.equal(byClass(panel, 'hist').length, 0);
    const line = oneByClass(panel, 'generic-line');
    assert.equal(line.attrs['data-empty'], 'no-history');
    assert.equal(line.textContent, 'No finished runs for the selected repos.');
  });

  test('the fixture history: one row of each outcome over two repos', () => {
    const panel = render.historyTable(fakeDoc(), view, FIXTURE.repos, new Set(), FIXTURE_NOW, 'UTC');
    const outcomes = new Set(byClass(panel, 'out').map((n) => n.className.split(' ')[1]));
    assert.deepEqual([...outcomes].sort(), ['failure', 'partial', 'success']);
    assert.ok(new Set(byClass(panel, 'h-repo').map((n) => n.textContent)).size >= 2);
  });
});

describe('render review queue tile', () => {
  // A copy of the fixture ship run: each test changes its own copy.
  const shipCopy = () => structuredClone(fixturePipeline('sdlc-plugin', SHIP));
  const queueTile = (p) => {
    const review = stepOf(p, 'review');
    return render.stepTile(fakeDoc(), view, p, review, p.steps.indexOf(review), true, false);
  };
  const queueOf = (p) => stepOf(p, 'review').detail.reviewQueue;
  const rowsOf = (t) => byClass(t, 'q-row');
  const srcChips = (t) => findAll(t, (n) => 'data-q-src' in n.attrs);
  const lines = (t) => byClass(t, 'generic-line').map((n) => n.textContent);

  test('the tile reads detail.reviewQueue: threshold line, F of Q fixed, and the progress bar', () => {
    const t = queueTile(shipCopy());
    assert.equal(byClass(t, 'review-queue').length, 1);
    assert.equal(byClass(t, 'dim-cols').length, 0);
    assert.equal(textOf(oneByClass(t, 'q-threshold')), 'Fix threshold: low · findings below it go to the deferred list');
    // 8 rows, 1 below the threshold: 7 qualify, 2 fixed.
    const count = byClass(t, 'round-sum').find((n) => /^\d+ of \d+ fixed/.test(textOf(n)));
    assert.match(textOf(count), /^2 of 7 fixed · 1 fixing · 1 queued · 1 failed · 1 deferred · 1 with no fix record · 1 below threshold$/);
    const bar = oneByClass(t, 'fix-progress');
    assert.equal(bar.attrs.max, '7');
    assert.equal(bar.attrs.value, '2');
  });

  test('with a live run, the open rows read waiting for a fix', () => {
    const p = shipCopy();
    stepOf(p, 'review').detail.runLive = true;
    const t = queueTile(p);
    const count = byClass(t, 'round-sum').find((n) => /^\d+ of \d+ fixed/.test(textOf(n)));
    assert.match(textOf(count), / · 1 waiting for a fix · /);
    const open = rowsOf(t).map((r) => oneByClass(r, 'fix-status')).filter((n) => classesOf(n).includes('open'));
    assert.deepEqual(open.map((n) => n.textContent), ['waiting']);
  });

  test('the rows follow the rank table, then severity; open and below rows get their status class', () => {
    const t = queueTile(shipCopy());
    const statuses = rowsOf(t).map((r) => oneByClass(r, 'fix-status').className);
    assert.deepEqual(statuses, [
      'fix-status fixing', 'fix-status queued', 'fix-status failed', 'fix-status open',
      'fix-status deferred', 'fix-status fixed', 'fix-status fixed', 'fix-status below',
    ]);
    assert.deepEqual(rowsOf(t).map((r) => oneByClass(r, 'fix-status').textContent), [
      'fixing', 'queued', 'failed', 'no record', 'deferred', 'fixed', 'fixed', 'below threshold',
    ]);
    // Two fixed rows: high before medium.
    assert.deepEqual(rowsOf(t).slice(5, 7).map((r) => oneByClass(r, 'sev').textContent), ['high', 'medium']);
    assert.equal(oneByClass(rowsOf(t)[0], 'fix-title').textContent, 'The snapshot endpoint has no Origin check');
    const css = fs.readFileSync(path.join(__dirname, '../static/app.css'), 'utf8');
    assert.match(css, /\.fix-status\.open \{[^}]*font-style: italic/);
    assert.match(css, /\.q-row:has\(\.fix-status\.below\) \.fix-title \{/);
  });

  test('the PR comments and local review chips count and filter the rows by origin', () => {
    const t = queueTile(shipCopy());
    assert.deepEqual(srcChips(t).map((c) => [c.attrs['data-q-src'], oneByClass(c, 'chip-n').textContent]),
      [['all', '8'], ['local', '7'], ['pr', '1']]);
    const pick = (src) => {
      const p = shipCopy();
      stepOf(p, 'review').detail.queueFilter = { dim: 'all', src };
      return queueTile(p);
    };
    const pr = pick('pr');
    assert.deepEqual(rowsOf(pr).map((r) => oneByClass(r, 'fix-title').textContent), ['Test the queue when the review finds nothing']);
    assert.equal(srcChips(pr).find((c) => c.attrs['data-q-src'] === 'pr').attrs['aria-pressed'], 'true');
    assert.equal(rowsOf(pick('local')).length, 7);
  });

  test('the dimension chips count the rows of each dimension and filter by it', () => {
    const p = shipCopy();
    stepOf(p, 'review').detail.queueFilter = { dim: 'security', src: 'all' };
    const t = queueTile(p);
    const chips = findAll(t, (n) => 'data-q-dim' in n.attrs);
    assert.deepEqual(chips.map((c) => [c.attrs['data-q-dim'], oneByClass(c, 'chip-n').textContent]),
      [['all', '8'], ['correctness', '1'], ['security', '2'], ['docs', '1']]);
    assert.equal(rowsOf(t).length, 2);
  });

  test('the clean count holds the dimensions with no findings, not the dimensions with no row', () => {
    const p = shipCopy();
    const detail = stepOf(p, 'review').detail;
    const clean = detail.dimensions.filter((d) => !d.findings).length;
    const label = (t) => byClass(t, 'q-clean').map((n) => n.textContent);
    assert.deepEqual(label(queueTile(p)), ['+' + clean + ' clean']);
    // A dimension with findings whose rows carry no dimension name is not clean.
    detail.reviewQueue.rows.forEach((r) => { if (r.dimension === 'docs') r.dimension = ''; });
    assert.deepEqual(label(queueTile(p)), ['+' + clean + ' clean']);
  });

  test('reason no-findings shows "No findings." one time', () => {
    const p = shipCopy();
    Object.assign(queueOf(p), { rows: [], unrouted: 0, reason: 'no-findings' });
    const t = queueTile(p);
    assert.deepEqual(lines(t).filter((s) => /No findings/.test(s)), ['No findings.']);
    assert.equal(rowsOf(t).length, 0);
  });

  test('reason all-below-threshold shows the found count of the review totals', () => {
    const p = shipCopy();
    Object.assign(queueOf(p), { unrouted: 0, reason: 'all-below-threshold' });
    queueOf(p).rows = queueOf(p).rows.map((r) => Object.assign(r, { status: 'below' }));
    assert.ok(lines(queueTile(p)).includes('All 5 findings below threshold'));
    stepOf(p, 'review').detail.reviewTotals.found = 1;
    assert.ok(lines(queueTile(p)).includes('All 1 finding below threshold'));
  });

  test('unrouted above 0 shows the findings not routed yet; 0 shows no line', () => {
    assert.ok(lines(queueTile(shipCopy())).includes('1 finding not routed yet'));
    const many = shipCopy();
    queueOf(many).unrouted = 3;
    assert.ok(lines(queueTile(many)).includes('3 findings not routed yet'));
    const p = shipCopy();
    queueOf(p).unrouted = 0;
    assert.equal(lines(queueTile(p)).filter((s) => /not routed/.test(s)).length, 0);
  });

  test('a queue row opens the queue-row item, and detailItem finds it again in a new snapshot', () => {
    const p = shipCopy();
    const row = rowsOf(queueTile(p))[0];
    const key = row.attrs['data-detail'];
    const index = queueOf(p).rows.findIndex((r) => r.status === 'fixing');
    assert.equal(key, view.detailKey('queue-row', null, { pipeline: p.id, index }));
    assert.equal(key, 'queue-row:' + p.id + ':' + index);
    const item = view.detailItem(structuredClone(FIXTURE), key);
    assert.equal(item.kind, 'queue-row');
    assert.equal(item.title, 'high: internal/dashboard/web/server.go:201-208');
    assert.equal(item.text, queueOf(p).rows[index].text);
    assert.deepEqual(item.meta, [
      ['Pipeline', p.id],
      ['Title', 'The snapshot endpoint has no Origin check'],
      ['Status', 'fixing'],
      ['Origin', 'local-review'],
      ['Dimension', 'security'],
    ]);
    assert.equal(view.detailKey('queue-row', null, { index: 0 }), '');
  });

  test('a received-review step with no detail has no tile, no section button, and no tile count', () => {
    const p = shipCopy();
    const before = view.tileCount(p, null);
    // The page drops this detail when the review step has a queue.
    delete stepOf(p, 'received-review').detail;
    assert.equal(view.tileCount(p, null), before - 1);
    const block = render.pipelineBlock(fakeDoc(), view, fixtureRepo('sdlc-plugin'), p, { collapsed: false, closed: {}, now: FIXTURE_NOW, tz: 'UTC' });
    assert.equal(tileByName(block, 'received-review'), undefined);
    const station = byClass(block, 'station').find((n) => /^received-review/.test(n.attrs.title || ''));
    assert.ok(station);
    assert.equal(station.tagName, 'div');
  });
});

describe('wait display from the shared fixture', () => {
  const payments = () => fixtureRepo('payments-service');

  test('payments-service has one question wait and one permission wait', () => {
    assert.deepEqual(payments().loneWaits.map((w) => w.kind), ['question', 'permission']);
  });

  test('each lone wait draws a card with its kind, header, text, branch and age', () => {
    payments().loneWaits.forEach((wait) => {
      const card = render.loneWaitCard(fakeDoc(), view, payments(), wait, FIXTURE_NOW);
      assert.equal(card.attrs['data-lone-wait'], wait.sessionId + '|' + wait.toolUseId);
      assert.equal(oneByClass(card, 'pipe-kind').textContent, wait.kind);
      assert.equal(oneByClass(card, 'pipe-branch').textContent, wait.branch);
      assert.equal(oneByClass(card, 'attn-text').textContent, wait.header + ': "' + wait.text + '"');
      const age = render.elapsedText(view, wait.askedAt, FIXTURE_NOW);
      assert.notEqual(age, '');
      assert.equal(oneByClass(card, 'attn-elapsed').textContent, age);
      const button = oneByClass(card, 'wait-dismiss');
      assert.equal(button.attrs['data-wait-kind'], wait.kind);
      assert.equal(button.attrs['data-repo'], payments().root);
    });
  });

  test('the Dismiss key of a fixture wait builds the request the server reads', () => {
    payments().loneWaits.forEach((wait) => {
      const card = render.loneWaitCard(fakeDoc(), view, payments(), wait, FIXTURE_NOW);
      const button = oneByClass(card, 'wait-dismiss');
      const key = button.attrs['data-wait-dismiss'];
      const cut = key.indexOf('|');
      const req = view.waitDismissRequest('tok', button.attrs['data-repo'], {
        kind: button.attrs['data-wait-kind'],
        sessionId: key.slice(0, cut),
        toolUseId: key.slice(cut + 1),
      });
      assert.deepEqual(JSON.parse(req.body), {
        repo: payments().root,
        kind: wait.kind,
        sessionId: wait.sessionId,
        toolUseId: wait.toolUseId,
      });
    });
  });

  test('the running plan with attention of identity-service shows the wait banner', () => {
    const block = fixtureBlock('identity-service', (p) => !!p.attention);
    assert.equal(block.children[0].className, 'attn-bar');
    assert.ok(classesOf(block).includes('attn'));
  });

  test('that plan run is first in the feed order of every pipeline', () => {
    const all = [];
    FIXTURE.repos.forEach((r) => (r.pipelines || []).forEach((p) => all.push(p)));
    const first = view.feedOrder(all)[0];
    assert.equal(first, fixturePipeline('identity-service', (p) => !!p.attention));
    assert.equal(first.kind, 'plan');
  });

  test('the header waiting count adds the lone waits to the runs with attention', () => {
    const runs = FIXTURE.repos.reduce((n, r) => n + (r.pipelines || []).filter((p) => p.attention).length, 0);
    const lone = FIXTURE.repos.reduce((n, r) => n + (r.loneWaits || []).length, 0);
    assert.equal(lone, 2);
    assert.equal(view.headerCounts(FIXTURE.repos).waiting, runs + lone);
  });

  test('the tab title counts the lone waits only of the repos in scope', () => {
    const base = 'SDLC dashboard';
    assert.equal(render.scopedTitle(view, base, FIXTURE.repos, new Set([payments().root])), '(2) ' + base);
    assert.equal(render.scopedTitle(view, base, FIXTURE.repos, new Set([fixtureRepo('identity-service').root])), '(1) ' + base);
  });
});

describe('page scripts ship no preview code', () => {
  for (const name of ['render.js', 'app.js', 'view.js']) {
    test(`${name} has no fixture data and no note box`, () => {
      const source = fs.readFileSync(path.join(__dirname, '../static', name), 'utf8');
      for (const word of ['identity-service', 'payments-service', 'scenarios', 'snapshot.fixture', 'note',
                          'designDep', 'draftDep', 'sampleFixes', 'withDraftSteps']) {
        assert.ok(!source.includes(word), `${name} contains ${word}`);
      }
    });
  }
  test('setup.js has no preview calls', () => {
    const source = fs.readFileSync(path.join(__dirname, '../static', 'setup.js'), 'utf8');
    for (const word of ['designDep', 'draftDep']) {
      assert.ok(!source.includes(word), `setup.js contains ${word}`);
    }
  });
});

describe('render.js browser global fallback', () => {
  test('render.js assigns root.sdlcRender when module.exports is unavailable', () => {
    const source = fs.readFileSync(path.join(__dirname, '../static/render.js'), 'utf8');
    const fakeRoot = {};
    // eslint-disable-next-line no-new-func
    const run = new Function('module', source);
    run.call(fakeRoot);
    assert.deepEqual(Object.keys(fakeRoot.sdlcRender).sort(), [
      'INSTRUCTION_TEXT_MAX',
      'TILE_BODIES',
      'activityPanel',
      'attentionRows',
      'blockHead',
      'commandGroupTable',
      'detailBody',
      'dimensionsBody',
      'durationTitle',
      'el',
      'elapsedText',
      'emptyState',
      'endGroup',
      'explorersBody',
      'filterChips',
      'findingRow',
      'findingsBody',
      'guardrailsBody',
      'hardenBody',
      'headerTotals',
      'historyTable',
      'instructionRows',
      'issuesTile',
      'itemEditor',
      'loneWaitCard',
      'packDimensionGrid',
      'pipelineBlock',
      'preplanPanel',
      'repeatList',
      'researchPanel',
      'resultBody',
      'roundsBody',
      'scopedTitle',
      'sessionTile',
      'stationTrack',
      'stepTile',
      'stepTiles',
      'tickElapsed',
      'wavesBody',
    ]);
  });
});

// --- render.js: instruction rows and the end group -------------------------------

describe('instruction rows and end group', () => {
  const doc = () => fakeDoc();
  const MAX = render.INSTRUCTION_TEXT_MAX;
  const rec = (extra) => Object.assign({ key: 'pr', number: 1, source: 'team', text: 'Move the ticket', status: 'pending' }, extra);

  test('INSTRUCTION_TEXT_MAX is 60', () => {
    assert.equal(MAX, 60);
  });

  test('instructionRows gives null for no records', () => {
    assert.equal(render.instructionRows(doc(), undefined), null);
    assert.equal(render.instructionRows(doc(), []), null);
  });

  test('a row shows a lamp, the label, the text and the outcome', () => {
    const list = render.instructionRows(doc(), [rec({ status: 'failed', outcome: 'No ticket id' })]);
    const row = oneByClass(list, 'instr-row');
    assert.ok(classesOf(oneByClass(row, 'lamp')).includes('lamp-failed'));
    assert.equal(oneByClass(row, 'instr-label').textContent, 'pr #1 (team)');
    assert.equal(oneByClass(row, 'instr-text').textContent, 'Move the ticket');
    assert.equal(oneByClass(row, 'instr-outcome').textContent, 'No ticket id');
  });

  test('each status has its lamp class; not run has a dash', () => {
    const cls = { pending: 'lamp-pending', running: 'lamp-running', done: 'lamp-done', failed: 'lamp-failed', 'not run': 'lamp-not-run' };
    for (const [status, want] of Object.entries(cls)) {
      const row = oneByClass(render.instructionRows(doc(), [rec({ status })]), 'instr-row');
      assert.ok(classesOf(oneByClass(row, 'lamp')).includes(want), status);
    }
  });

  test('text at the limit is whole, text over the limit is cut with an ellipsis, the title has the full text', () => {
    const atLimit = 'a'.repeat(MAX);
    const over = 'b'.repeat(MAX + 1);
    const rows = byClass(render.instructionRows(doc(), [rec({ text: atLimit }), rec({ number: 2, text: over })]), 'instr-text');
    assert.equal(rows[0].textContent, atLimit);
    assert.equal(rows[0].attrs.title, atLimit);
    assert.equal(rows[1].textContent, 'b'.repeat(MAX) + '…');
    assert.equal(rows[1].attrs.title, over);
  });

  test('markup in the text and the outcome stays text', () => {
    const evil = '<img src=x onerror=alert(1)>';
    const list = render.instructionRows(doc(), [rec({ text: evil, outcome: evil })]);
    const all = findAll(list, () => true);
    assert.equal(oneByClass(list, 'instr-text').textContent, evil);
    assert.equal(oneByClass(list, 'instr-outcome').textContent, evil);
    assert.equal(all.filter((n) => n.tagName === 'img').length, 0);
    for (const n of all) {
      for (const k of Object.keys(n.attrs)) assert.ok(!/^on/.test(k), `attribute ${k}`);
    }
  });

  test('endGroup gives null with no end instructions, else its label and rows', () => {
    assert.equal(render.endGroup(doc(), { endInstructions: [] }), null);
    const g = render.endGroup(doc(), { endInstructions: [rec({ key: 'ship' })], endLabel: 'end of run (ship)' });
    assert.equal(oneByClass(g, 'end-label').textContent, 'end of run (ship)');
    assert.equal(byClass(g, 'instr-row').length, 1);
  });

  test('the fixture: the rows are under their step tiles and the end group follows the last tile', () => {
    const block = fixtureBlock('sdlc-plugin', SHIP);
    const p = fixturePipeline('sdlc-plugin', SHIP);
    for (const name of ['commit', 'harden', 'pr']) {
      const rows = byClass(tileByName(block, name), 'instr-row');
      assert.equal(rows.length, stepOf(p, name).instructions.length, name);
    }
    const kids = oneByClass(block, 'step-detail').children;
    const idx = kids.findIndex((c) => classesOf(c).includes('end-group'));
    assert.ok(idx > 0);
    assert.equal(kids[idx - 1].attrs['data-section'], 'pr');
    assert.equal(oneByClass(kids[idx], 'end-label').textContent, p.endLabel);
    assert.equal(byClass(kids[idx], 'instr-row').length, p.endInstructions.length);
  });

  test('a step with instructions and no detail gives a tile with the rows and no empty body', () => {
    const t = render.stepTile(doc(), view, {}, { name: 'pr', status: 'pending', instructions: [rec()] }, 0, true, false);
    assert.equal(t.attrs['data-section'], 'pr');
    assert.equal(byClass(t, 'instr-row').length, 1);
  });
});

// --- Finished-run and session detail loads ---------------------------------------

// The JS copy of the Go slim rules (tools.SlimDashboardSnapshot), applied to a
// deep copy of snapshot: every run gets issueCount (left out when 0, as the Go
// omitempty tag does) and the detailKind of each step with detail; a completed
// or failed run also loses its step detail, gets an empty issues list and
// detailDeferred true; each session loses timeline and commandGroups.
function slimFixture(snapshot) {
  const copy = JSON.parse(JSON.stringify(snapshot));
  for (const repo of copy.repos || []) {
    for (const p of repo.pipelines || []) {
      const finished = p.status === 'completed' || p.status === 'failed';
      const n = (p.issues || []).length;
      if (n > 0) p.issueCount = n;
      for (const st of p.steps || []) {
        if (!st.detail) continue;
        if (st.detail.kind) st.detailKind = st.detail.kind;
        if (finished) delete st.detail;
      }
      if (finished) {
        p.issues = [];
        p.detailDeferred = true;
      }
    }
    for (const s of repo.sessions || []) {
      delete s.timeline;
      delete s.commandGroups;
    }
  }
  return copy;
}

const SLIM = slimFixture(FIXTURE);

function slimRepo(name) {
  const repo = SLIM.repos.find((r) => r.name === name);
  assert.ok(repo, `slim fixture has no repo ${name}`);
  return repo;
}

// The finished runs of the fixture: one completed plan, one failed ship.
const DONE_PLAN = (p) => p.id === 'plan-main-20261008T070500Z';
const FAILED_SHIP = (p) => p.id === 'ship-feat-int-4305-http-stat-20261008T093000Z';

// The body of GET /api/run-detail for a fixture run: its full steps and issues.
function runDetailBody(repoName, match) {
  const full = fixturePipeline(repoName, match);
  return { found: true, id: full.id, steps: full.steps, issues: full.issues };
}

// The body of GET /api/session-detail for a fixture session.
function sessionDetailBody(repoName, id) {
  const full = fixtureRepo(repoName).sessions.find((s) => s.id === id);
  assert.ok(full, `fixture has no session ${id}`);
  return { found: true, id: id, timeline: full.timeline, commandGroups: full.commandGroups };
}

describe('slimFixture', () => {
  test('leaves the fixture file data unchanged', () => {
    const before = JSON.stringify(FIXTURE);
    slimFixture(FIXTURE);
    assert.equal(JSON.stringify(FIXTURE), before);
    assert.ok(fixtureRepo('sdlc-plugin').sessions.every((s) => Array.isArray(s.timeline)));
  });

  test('a finished run has no step detail and no issues; a running run keeps both', () => {
    const failed = slimRepo('identity-service').pipelines.find(FAILED_SHIP);
    assert.equal(failed.detailDeferred, true);
    assert.deepEqual(failed.issues, []);
    assert.equal(failed.issueCount, 2);
    assert.ok(failed.steps.every((s) => s.detail === undefined));
    assert.deepEqual(failed.steps.filter((s) => s.detailKind).map((s) => s.detailKind), ['result', 'dimensions', 'harden']);
    const running = slimRepo('sdlc-plugin').pipelines.find(SHIP);
    assert.equal(running.detailDeferred, undefined);
    assert.equal(running.issues.length, 6);
    assert.equal(stepOf(running, 'review').detail.kind, 'dimensions');
    assert.equal(stepOf(running, 'review').detailKind, 'dimensions');
  });
});

describe('detail state rules', () => {
  test('detailAction: no entry fetches, every entry state sends nothing more', () => {
    assert.equal(view.detailAction(undefined), 'fetch');
    assert.equal(view.detailAction({ state: 'loading' }), 'none');
    assert.equal(view.detailAction({ state: 'ok', body: {}, error: '' }), 'none');
    assert.equal(view.detailAction({ state: 'missing', body: null, error: '' }), 'none');
    assert.equal(view.detailAction({ state: 'error', body: null, error: 'x' }), 'none');
  });

  test('detailEntry: 200 with found true is ok and keeps the body', () => {
    const body = { found: true, id: 'r1', steps: [], issues: [] };
    assert.deepEqual(view.detailEntry(200, body), { state: 'ok', body: body, error: '' });
    assert.equal(view.detailEntry(200, body).body, body);
  });

  test('detailEntry: 200 with found false is missing', () => {
    assert.deepEqual(view.detailEntry(200, { found: false, id: 'r1', steps: [], issues: [] }), { state: 'missing', body: null, error: '' });
    assert.deepEqual(view.detailEntry(200, { found: false, id: 's1', timeline: [], commandGroups: [] }), {
      state: 'missing',
      body: null,
      error: '',
    });
  });

  test('detailEntry: an error body gives the message of the server', () => {
    const err = (code, message) => ({ error: { code: code, message: message, suggestion: 'Reload the page.' } });
    assert.deepEqual(view.detailEntry(500, err('DETAIL_READ_FAILED', 'read /r: boom')), { state: 'error', body: null, error: 'read /r: boom' });
    assert.deepEqual(view.detailEntry(404, err('REPO_NOT_FOUND', 'Repo "/x" is not a repo that the dashboard shows')), {
      state: 'error',
      body: null,
      error: 'Repo "/x" is not a repo that the dashboard shows',
    });
    assert.deepEqual(view.detailEntry(400, err('BAD_REQUEST', 'The id field is required')), {
      state: 'error',
      body: null,
      error: 'The id field is required',
    });
  });

  test('detailEntry: no message gives the HTTP status text; status 0 is a network failure', () => {
    assert.deepEqual(view.detailEntry(0, null), { state: 'error', body: null, error: 'The detail cannot be loaded (HTTP 0).' });
    assert.deepEqual(view.detailEntry(502, null), { state: 'error', body: null, error: 'The detail cannot be loaded (HTTP 502).' });
    assert.deepEqual(view.detailEntry(500, { error: {} }), { state: 'error', body: null, error: 'The detail cannot be loaded (HTTP 500).' });
    // A 200 with no JSON object, or with no found field, is not a detail.
    assert.deepEqual(view.detailEntry(200, null), { state: 'error', body: null, error: 'The detail cannot be loaded (HTTP 200).' });
    assert.deepEqual(view.detailEntry(200, {}), { state: 'error', body: null, error: 'The detail cannot be loaded (HTTP 200).' });
    // A 404 with found true is still an error: only a 200 is a detail.
    assert.equal(view.detailEntry(404, { found: true }).state, 'error');
  });

  test('dropOnClose: only an error entry is removed on close', () => {
    assert.equal(view.dropOnClose({ state: 'error', body: null, error: 'x' }), true);
    assert.equal(view.dropOnClose({ state: 'loading' }), false);
    assert.equal(view.dropOnClose({ state: 'ok', body: {}, error: '' }), false);
    assert.equal(view.dropOnClose({ state: 'missing', body: null, error: '' }), false);
    assert.equal(view.dropOnClose(undefined), false);
  });

  test('detailText: the tile text of each state', () => {
    assert.equal(view.detailText(undefined, 'run'), 'Loading…');
    assert.equal(view.detailText(undefined, 'session'), 'Loading…');
    assert.equal(view.detailText({ state: 'loading' }, 'run'), 'Loading…');
    assert.equal(view.detailText({ state: 'loading' }, 'session'), 'Loading…');
    assert.equal(view.detailText({ state: 'ok', body: {}, error: '' }, 'run'), '');
    assert.equal(view.detailText(view.detailEntry(200, { found: false }), 'run'), 'This run is no longer on disk.');
    assert.equal(view.detailText(view.detailEntry(200, { found: false }), 'session'), 'This session is no longer on disk.');
    assert.equal(view.detailText(view.detailEntry(500, { error: { message: 'boom' } }), 'run'), 'boom');
    assert.equal(view.detailText(view.detailEntry(0, null), 'session'), 'The detail cannot be loaded (HTTP 0).');
  });

  // The page keeps one entry for each key root|id|updatedAt. These walks run
  // the rows of the state table in order with the pure functions.
  test('open, repeated open while loading, a frame before the answer, then the answer', () => {
    const cache = new Map();
    const key = '/r|ship-1|2026-10-08T11:02:15Z';
    let gets = 0;
    const open = () => {
      if (view.detailAction(cache.get(key)) === 'fetch') {
        gets++;
        cache.set(key, { state: 'loading' });
      }
    };
    open();
    assert.equal(gets, 1);
    open();
    open();
    assert.equal(gets, 1, 'a repeated open while loading sends no second GET');
    // A frame with the same updatedAt arrives before the answer: the tile shows Loading… and sends nothing.
    const run = JSON.parse(JSON.stringify(slimRepo('identity-service').pipelines.find(FAILED_SHIP)));
    run.detailEntry = cache.get(key);
    const tile = render.stepTile(fakeDoc(), view, run, stepOf(run, 'review'), 1, true, false);
    assert.equal(textOf(oneByClass(tile, 'detail-state')), 'Loading…');
    open();
    assert.equal(gets, 1, 'a frame while loading sends no second GET');
    // The answer arrives.
    cache.set(key, view.detailEntry(200, runDetailBody('identity-service', FAILED_SHIP)));
    open();
    assert.equal(gets, 1, 'a loaded entry sends no GET');
    assert.equal(cache.get(key).state, 'ok');
  });

  test('close while loading keeps the entry; close after an error drops it and the next open retries', () => {
    const cache = new Map();
    const key = '/r|s1|2026-10-08T14:29:40Z';
    let gets = 0;
    const open = () => {
      if (view.detailAction(cache.get(key)) === 'fetch') {
        gets++;
        cache.set(key, { state: 'loading' });
      }
    };
    const close = () => {
      if (view.dropOnClose(cache.get(key))) cache.delete(key);
    };
    open();
    close();
    assert.equal(cache.get(key).state, 'loading', 'close while loading keeps the entry');
    open();
    assert.equal(gets, 1);
    cache.set(key, view.detailEntry(500, { error: { message: 'boom' } }));
    open();
    assert.equal(gets, 1, 'an error entry is not fetched again while the part is open');
    close();
    assert.equal(cache.has(key), false);
    open();
    assert.equal(gets, 2, 'the next open after an error sends one GET');
    cache.set(key, view.detailEntry(200, { found: false }));
    close();
    assert.equal(cache.get(key).state, 'missing', 'close keeps a missing entry');
  });

  test('a new updatedAt is a new key: one GET; the same updatedAt sends nothing', () => {
    const cache = new Map([['/r|ship-1|T1', view.detailEntry(200, { found: true, steps: [], issues: [] })]]);
    assert.equal(view.detailAction(cache.get('/r|ship-1|T1')), 'none');
    assert.equal(view.detailAction(cache.get('/r|ship-1|T2')), 'fetch');
  });
});

describe('detail URL builders', () => {
  test('runDetailUrl encodes the repo root and the run id', () => {
    assert.equal(view.runDetailUrl({ root: '/r' }, { id: 'ship-main-1' }), '/api/run-detail?repo=%2Fr&id=ship-main-1');
    assert.equal(view.runDetailUrl({ root: '/a b&c' }, { id: 'x?y' }), '/api/run-detail?repo=%2Fa%20b%26c&id=x%3Fy');
  });

  test('sessionDetailUrl encodes the repo root and the session id', () => {
    assert.equal(view.sessionDetailUrl({ root: '/r' }, { id: 's-1' }), '/api/session-detail?repo=%2Fr&id=s-1');
    assert.equal(view.sessionDetailUrl({ root: '/r#1' }, { id: 'a/b' }), '/api/session-detail?repo=%2Fr%231&id=a%2Fb');
  });

  test('the two paths are the routes of server.go', () => {
    const source = fs.readFileSync(path.join(__dirname, '../server.go'), 'utf8');
    assert.ok(source.includes('"GET /api/run-detail"'));
    assert.ok(source.includes('"GET /api/session-detail"'));
  });
});

describe('withRunDetail and withSessionDetail', () => {
  test('a merged finished run has the full step detail and issues; the inputs do not change', () => {
    for (const [repoName, match] of [['identity-service', FAILED_SHIP], ['sdlc-plugin', DONE_PLAN]]) {
      const slim = slimRepo(repoName).pipelines.find(match);
      const before = JSON.stringify(slim);
      const body = runDetailBody(repoName, match);
      const merged = view.withRunDetail(slim, body);
      const full = fixturePipeline(repoName, match);
      assert.notEqual(merged, slim);
      assert.equal(JSON.stringify(slim), before);
      assert.deepEqual(merged.issues, full.issues);
      assert.deepEqual(merged.steps.map((s) => s.detail), full.steps.map((s) => s.detail));
      // The status, the times and the order of the steps come from the snapshot run.
      assert.deepEqual(
        merged.steps.map((s) => [s.name, s.status, s.startedAt, s.completedAt]),
        slim.steps.map((s) => [s.name, s.status, s.startedAt, s.completedAt])
      );
    }
  });

  test('a step is matched by name when the indexes differ; a step the body does not have is kept', () => {
    const run = { id: 'r', steps: [{ name: 'a', detailKind: 'result' }, { name: 'b', detailKind: 'waves' }, { name: 'c', detailKind: 'result' }] };
    const body = { found: true, steps: [{ name: 'b', detail: { kind: 'waves' } }, { name: 'a', detail: { kind: 'result', result: 'ok' } }], issues: null };
    const merged = view.withRunDetail(run, body);
    assert.deepEqual(merged.steps[0].detail, { kind: 'result', result: 'ok' });
    assert.deepEqual(merged.steps[1].detail, { kind: 'waves' });
    assert.equal(merged.steps[2], run.steps[2]);
    assert.deepEqual(merged.issues, []);
  });

  test('a step that the body has with no detail loses its section', () => {
    const run = { id: 'r', steps: [{ name: 'a', detailKind: 'result' }] };
    const merged = view.withRunDetail(run, { found: true, steps: [{ name: 'a' }], issues: [] });
    assert.equal(view.hasSection(merged.steps[0]), false);
    assert.equal(run.steps[0].detailKind, 'result');
  });

  test('a merged session has the timeline and the command groups; the input does not change', () => {
    const id = '5b0e8c1a-2f4d-4c7e-9a31-6d8f0b7e4a12';
    const slim = slimRepo('sdlc-plugin').sessions.find((s) => s.id === id);
    const merged = view.withSessionDetail(slim, sessionDetailBody('sdlc-plugin', id));
    const full = fixtureRepo('sdlc-plugin').sessions.find((s) => s.id === id);
    assert.deepEqual(merged, full);
    assert.equal(slim.timeline, undefined);
    assert.deepEqual(view.withSessionDetail(slim, { found: true }), Object.assign({}, slim, { timeline: [], commandGroups: [] }));
  });
});

describe('a slim finished run on the page', () => {
  test('issueTotal reads issueCount, else the issues list; no run gives 0', () => {
    assert.equal(view.issueTotal(null), 0);
    assert.equal(view.issueTotal(undefined), 0);
    assert.equal(view.issueTotal({}), 0);
    assert.equal(view.issueTotal({ issues: [{}, {}] }), 2);
    assert.equal(view.issueTotal({ issues: [], issueCount: 3 }), 3);
    assert.equal(view.issueTotal({ issues: [{}], issueCount: 0 }), 0);
  });

  test('sectionKind gives the detailKind and sectionMeta gives an empty text', () => {
    const slim = slimRepo('identity-service').pipelines.find(FAILED_SHIP);
    const full = fixturePipeline('identity-service', FAILED_SHIP);
    slim.steps.forEach((step, i) => {
      assert.equal(view.hasSection(step), view.hasSection(full.steps[i]), step.name);
      assert.equal(view.sectionKind(step), view.sectionKind(full.steps[i]), step.name);
      assert.equal(view.sectionMeta(step), '', step.name);
    });
    assert.equal(view.sectionKind(stepOf(slim, 'harden')), 'harden');
    assert.equal(view.defaultStationIndex(slim.steps), view.defaultStationIndex(full.steps));
  });

  test('the steps, step times and states show with no detail loaded', () => {
    for (const [repoName, match] of [['identity-service', FAILED_SHIP], ['sdlc-plugin', DONE_PLAN]]) {
      // The fixture steps have no times, so the first two steps get times here.
      const full = JSON.parse(JSON.stringify(fixturePipeline(repoName, match)));
      full.steps[0].startedAt = '2026-10-08T09:30:00Z';
      full.steps[0].completedAt = '2026-10-08T09:42:30Z';
      full.steps[1].startedAt = '2026-10-08T09:42:30Z';
      full.steps[1].completedAt = '2026-10-08T09:44:00Z';
      const slim = slimFixture({ repos: [{ root: '/r', pipelines: [full] }] }).repos[0].pipelines[0];
      assert.equal(slim.detailDeferred, true);
      const a = render.stationTrack(fakeDoc(), view, slim, 0, FIXTURE_NOW);
      const b = render.stationTrack(fakeDoc(), view, full, 0, FIXTURE_NOW);
      assert.equal(textOf(a), textOf(b));
      assert.deepEqual(a.children.map((n) => n.className), b.children.map((n) => n.className));
      // Each station names its step and shows its state glyph.
      assert.deepEqual(a.children.map((n) => n.attrs.title.split(', ')[0]), full.steps.map((s) => s.name));
      assert.deepEqual(byClass(a, 'glyph').map((n) => n.className), full.steps.map((s) => 'glyph ' + s.status));
      assert.equal(byClass(a, 'dur').length, 2, `${repoName}: want 2 step times`);
    }
  });

  test('stepTile shows the detailText of the run entry and no body', () => {
    const slim = Object.assign({}, slimRepo('identity-service').pipelines.find(FAILED_SHIP));
    const step = stepOf(slim, 'review');
    const text = (entry) => {
      slim.detailEntry = entry;
      const t = render.stepTile(fakeDoc(), view, slim, step, 1, true, false);
      assert.equal(byClass(t, 'dim-grid').length, 0);
      return textOf(oneByClass(t, 'detail-state'));
    };
    assert.equal(text(undefined), 'Loading…');
    assert.equal(text({ state: 'loading' }), 'Loading…');
    assert.equal(text(view.detailEntry(200, { found: false })), 'This run is no longer on disk.');
    assert.equal(text(view.detailEntry(404, { error: { message: 'Repo "/x" is not a repo that the dashboard shows' } })), 'Repo "/x" is not a repo that the dashboard shows');
    assert.equal(text(view.detailEntry(0, null)), 'The detail cannot be loaded (HTTP 0).');
  });

  test('a slim step tile has the width of its loaded tile', () => {
    const slim = slimRepo('identity-service').pipelines.find(FAILED_SHIP);
    const full = fixturePipeline('identity-service', FAILED_SHIP);
    for (const name of ['commit', 'review', 'harden']) {
      const a = render.stepTile(fakeDoc(), view, slim, stepOf(slim, name), 0, true, false);
      const b = render.stepTile(fakeDoc(), view, full, stepOf(full, name), 0, true, false);
      assert.equal(a.className, b.className, name);
    }
  });

  test('a merged run draws the same step tiles and issues tile as the full run', () => {
    for (const [repoName, match] of [['identity-service', FAILED_SHIP], ['sdlc-plugin', DONE_PLAN]]) {
      const slim = slimRepo(repoName).pipelines.find(match);
      const merged = view.withRunDetail(slim, runDetailBody(repoName, match));
      const full = fixturePipeline(repoName, match);
      const state = { key: 'k', closed: {}, selected: 0 };
      const a = render.stepTiles(fakeDoc(), view, merged, state);
      const b = render.stepTiles(fakeDoc(), view, full, state);
      assert.deepEqual(a.map(textOf), b.map(textOf));
      assert.equal(a.some((t) => byClass(t, 'detail-state').length > 0), false);
      const ia = render.issuesTile(fakeDoc(), view, merged, true, FIXTURE_NOW, 'UTC');
      const ib = render.issuesTile(fakeDoc(), view, full, true, FIXTURE_NOW, 'UTC');
      assert.equal(ia === null ? null : textOf(ia), ib === null ? null : textOf(ib));
    }
  });

  test('a finished run with issueCount 3 shows 3 issues before the load', () => {
    const slim = Object.assign({}, slimRepo('identity-service').pipelines.find(FAILED_SHIP), { issueCount: 3 });
    const repo = slimRepo('identity-service');
    const head = render.blockHead(fakeDoc(), view, repo, slim, false, 0, FIXTURE_NOW);
    assert.equal(textOf(oneByClass(head, 'issue-chip')), '3 issues');
    const tile = render.issuesTile(fakeDoc(), view, slim, true, FIXTURE_NOW, 'UTC');
    assert.equal(textOf(oneByClass(tile, 'sec-meta')), '3 open');
    assert.equal(byClass(tile, 'issue-row').length, 0);
    // 3 step tiles, the issues tile, and no session.
    assert.equal(view.tileCount(slim, null), 4);
    assert.equal(view.tileCount(Object.assign({}, slim, { issueCount: undefined }), null), 3);
  });

  test('the fixture block of a slim failed run shows the issue chip with the slim count', () => {
    const repo = slimRepo('identity-service');
    const p = repo.pipelines.find(FAILED_SHIP);
    const block = render.pipelineBlock(fakeDoc(), view, repo, p, { collapsed: false, closed: {}, now: FIXTURE_NOW, tz: 'UTC' });
    assert.equal(textOf(oneByClass(block, 'issue-chip')), '2 issues');
    // The 3 step tiles with a detailKind and the session tile show a state text.
    assert.equal(byClass(block, 'detail-state').length, 4);
    assert.equal(textOf(tileByName(block, 'review')).endsWith('Loading…'), true);
  });
});

describe('a slim session tile', () => {
  const ID = '5b0e8c1a-2f4d-4c7e-9a31-6d8f0b7e4a12';

  test('shows the detailText of its entry and no timeline row before the load', () => {
    const slim = Object.assign({}, slimRepo('sdlc-plugin').sessions.find((s) => s.id === ID));
    const text = (entry) => {
      slim.detailEntry = entry;
      const t = render.sessionTile(fakeDoc(), view, slim, true, 'UTC');
      assert.equal(byClass(t, 'timeline-row').length, 0);
      assert.equal(byClass(t, 'cmd-groups').length, 0);
      return textOf(oneByClass(t, 'detail-state'));
    };
    assert.equal(text(undefined), 'Loading…');
    assert.equal(text({ state: 'loading' }), 'Loading…');
    assert.equal(text(view.detailEntry(200, { found: false })), 'This session is no longer on disk.');
    assert.equal(text(view.detailEntry(500, { error: { message: 'boom' } })), 'boom');
  });

  test('a merged session shows the timeline and the command groups of the full session', () => {
    const slim = slimRepo('sdlc-plugin').sessions.find((s) => s.id === ID);
    const merged = view.withSessionDetail(slim, sessionDetailBody('sdlc-plugin', ID));
    const full = fixtureRepo('sdlc-plugin').sessions.find((s) => s.id === ID);
    const a = render.sessionTile(fakeDoc(), view, merged, true, 'UTC');
    const b = render.sessionTile(fakeDoc(), view, full, true, 'UTC');
    assert.equal(textOf(a), textOf(b));
    assert.equal(byClass(a, 'detail-state').length, 0);
    assert.equal(byClass(a, 'timeline-row').length, full.timeline.length);
    assert.ok(full.timeline.length > 0);
  });
});

describe('detail kinds', () => {
  // The Detail.Kind values that the Go code emits: the dashboardKind constants
  // of internal/tools/dashboard_snapshot.go, the only values that
  // DashboardStepDetail.Kind takes (grep "Kind: *dashboardKind" and "Kind = " in internal/tools).
  const GO_DETAIL_KINDS = ['dimensions', 'explorers', 'findings', 'fixes', 'guardrails', 'harden', 'result', 'rounds', 'waves'];

  test('the dashboardKind constants of the Go code equal the verified list', () => {
    const source = fs.readFileSync(path.join(__dirname, '../../../tools/dashboard_snapshot.go'), 'utf8');
    const kinds = [...source.matchAll(/\bdashboardKind[A-Z]\w*\s*=\s*"(\w+)"/g)].map((m) => m[1]);
    assert.deepEqual(kinds.slice().sort(), GO_DETAIL_KINDS);
  });

  test('the TILE_BODIES keys equal the Go detail kinds', () => {
    assert.deepEqual(Object.keys(render.TILE_BODIES).sort(), GO_DETAIL_KINDS);
  });

  test('each detailKind of the slim fixture is a Go kind and sectionKind returns it', () => {
    const seen = new Set();
    for (const repo of SLIM.repos) {
      for (const p of repo.pipelines || []) {
        for (const st of p.steps || []) {
          if (!st.detailKind) continue;
          assert.ok(GO_DETAIL_KINDS.includes(st.detailKind), st.detailKind);
          assert.equal(view.sectionKind(st), st.detailKind);
          seen.add(st.detailKind);
        }
      }
    }
    assert.ok(seen.size >= 5);
  });
});

describe('app.js detail load wiring', () => {
  const app = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');
  // The text of the top-level function that starts with sig, up to its closing brace at column 0.
  function body(sig) {
    const start = app.indexOf(sig);
    assert.ok(start >= 0, `app.js has no ${sig}`);
    return app.slice(start, app.indexOf('\n}\n', start));
  }

  test('render merges the details first and starts the loads after the draw', () => {
    const r = body('function render(');
    assert.ok(r.indexOf('mergeDetails(snapshot);') >= 0);
    assert.ok(r.indexOf('mergeDetails(snapshot);') < r.indexOf('attachQueueState(snapshot);'));
    assert.ok(r.indexOf('refreshDetail();') < r.indexOf('loadOpenDetails();'));
  });

  test('loadDetail sends a GET only on fetch and drops an answer whose loading entry was replaced', () => {
    const l = body('function loadDetail(');
    assert.ok(l.includes("if (view.detailAction(cache.get(key)) !== 'fetch') return;"));
    assert.ok(l.includes('if (cache.get(key) !== loading) return;'));
    assert.ok(l.includes('view.detailEntry(result.status, result.body)'));
    assert.ok(l.includes("render(ui.lastSnapshot, 'click')"));
  });

  test('loadRunDetail needs detailDeferred; setCollapsed loads on expand and drops on collapse', () => {
    assert.ok(body('function loadRunDetail(').includes('if (block.pipeline.detailDeferred !== true) return;'));
    const s = body('function setCollapsed(');
    assert.ok(s.includes('loadOpenDetails();'));
    assert.ok(s.includes('dropDetail(ui.runDetail'));
    assert.ok(body('function dropDetail(').includes('view.dropOnClose(cache.get(key))'));
  });

  test('the caches are Maps and the blocks keep their repo', () => {
    assert.ok(app.includes('runDetail: new Map(),'));
    assert.ok(app.includes('sessionDetail: new Map(),'));
    assert.ok(app.includes('blocks.push({ key: key, repo: repo, pipeline: p, node: node });'));
  });
});

describe('app.js item editor wiring', () => {
  const app = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');
  // The text of the top-level function that starts with sig, up to its closing brace at column 0.
  function body(sig) {
    const start = app.indexOf(sig);
    assert.ok(start >= 0, `app.js has no ${sig}`);
    return app.slice(start, app.indexOf('\n}\n', start));
  }

  test('a snapshot leaves a viewer with a text of the user as it is, and never builds the editor again', () => {
    const r = body('function refreshDetail(');
    const hold = r.indexOf('if (!force && view.editHolds(ui.edit)) return;');
    assert.ok(hold >= 0);
    assert.ok(hold < r.indexOf('loadItem(') && hold < r.indexOf('updateDetail(item)'));
    assert.ok(r.includes('if (ui.edit) updateDetail(item);'));
    assert.ok(!body('function updateDetail(').includes('itemEditor'));
  });

  test('only a click on Save sends a save', () => {
    assert.equal(app.split('saveEdit').length - 1, 2);
    assert.ok(body('function wireEditor(').includes("editor.save.addEventListener('click', saveEdit);"));
  });

  test('Close, Esc and a click on a repeat each ask leaveAllowed first', () => {
    assert.ok(app.includes('if (leaveAllowed()) detailDialog.close();'));
    assert.ok(app.includes('if (!leaveAllowed()) event.preventDefault();'));
    assert.ok(body('function openRepeat(').includes('if (leaveAllowed()) openDetail('));
  });
});

// --- Research tab: rows, status menu, bin, Activity box, requests -----------------

describe('research view helpers', () => {
  const repos = [
    { root: '/a', name: 'a', research: [
      { slug: 'a-new', topic: 'A new', status: 'in progress', startedAt: '2026-10-08T10:00:00Z', caller: 'preplan', unread: false },
      { slug: 'a-old', topic: 'A old', status: 'complete', startedAt: '2026-10-01T10:00:00Z', caller: 'user', unread: false },
    ] },
    { root: '/b', name: 'b', research: [
      { slug: 'b-mid', topic: 'B mid', status: 'paused', startedAt: '2026-10-05T10:00:00Z', caller: 'plan', unread: false },
    ] },
    { root: '/c', name: 'c' },
  ];

  test('RESEARCH_UNREAD_LABEL and RESEARCH_STATUS_MENU hold the contract values', () => {
    assert.equal(view.RESEARCH_UNREAD_LABEL, 'summary unreadable');
    assert.deepEqual(view.RESEARCH_STATUS_MENU, ['in progress', 'paused']);
  });

  test('researchItems lists rows in scope', () => {
    const all = view.researchItems(repos, new Set());
    assert.deepEqual(all.map((r) => r.slug), ['a-new', 'a-old', 'b-mid']);
    assert.deepEqual(Object.keys(all[0]).sort(), ['caller', 'repo', 'slug', 'startedAt', 'status', 'topic', 'unread']);
    assert.equal(all[0].repo, repos[0]);
    assert.deepEqual(view.researchItems(repos, new Set(['/b'])).map((r) => r.slug), ['b-mid']);
    assert.deepEqual(view.researchItems(repos, new Set(['/c'])), []);
    assert.deepEqual(view.researchItems(undefined, new Set()), []);
  });

  test('researchItems fills a missing field and keeps unread only for true', () => {
    const [row] = view.researchItems([{ root: '/a', name: 'a', research: [{ slug: 'x', unread: 'yes' }] }], new Set());
    assert.deepEqual({ topic: row.topic, status: row.status, caller: row.caller, startedAt: row.startedAt, unread: row.unread },
      { topic: '', status: '', caller: '', startedAt: '', unread: false });
  });

  test('researchSummaryItems caps at 5', () => {
    const many = [{ root: '/a', name: 'a', research: [1, 2, 3, 4, 5, 6].map((n) => (
      { slug: 'r' + n, topic: 'R' + n, status: 'complete', startedAt: '2026-10-0' + n + 'T10:00:00Z', caller: 'user', unread: false })) }];
    // The collector sends the newest first; reverse it to prove that the box sorts by startedAt itself.
    many[0].research.reverse();
    assert.deepEqual(view.researchSummaryItems(many, new Set()).map((r) => r.slug), ['r6', 'r5', 'r4', 'r3', 'r2']);
  });

  test('researchSummaryItems takes the newest rows across repos; an unread row goes last', () => {
    const withUnread = repos.concat([{ root: '/d', name: 'd', research: [{ slug: 'u', topic: 'u', status: '', startedAt: '', caller: '', unread: true }] }]);
    assert.deepEqual(view.researchSummaryItems(withUnread, new Set()).map((r) => r.slug), ['a-new', 'b-mid', 'a-old', 'u']);
  });

  test('researchSummaryLine joins status, caller, date and repo; an unread row shows the label', () => {
    const [row] = view.researchItems(repos, new Set());
    const line = view.researchSummaryLine(row, 'UTC');
    assert.equal(line.title, 'A new');
    assert.equal(line.meta, 'in progress · preplan · ' + view.dateLabel(row.startedAt, 'UTC') + ' · a');
    const unread = view.researchSummaryLine({ repo: { name: 'r' }, slug: 'file', topic: 'file', status: '', caller: '', startedAt: '', unread: true });
    assert.deepEqual(unread, { title: 'file', meta: 'summary unreadable · r' });
  });

  test('researchStatusRequest builds the POST', () => {
    const req = view.researchStatusRequest('tok', '/r', 'slug-1', 'paused');
    assert.equal(req.method, 'POST');
    assert.equal(req.url, '/api/research-status');
    assert.equal(req.headers['X-Sdlc-Token'], 'tok');
    assert.deepEqual(JSON.parse(req.body), { repo: '/r', slug: 'slug-1', status: 'paused' });
    assert.equal(view.researchStatusRequest('tok', '/r', 'slug-1', ''), null);
    assert.equal(view.researchStatusRequest('tok', '/r', '', 'paused'), null);
    assert.equal(view.researchStatusRequest('tok', '', 'slug-1', 'paused'), null);
    assert.equal(view.researchStatusRequest('', '/r', 'slug-1', 'paused'), null);
  });

  test('deleteRequest builds the research delete', () => {
    const req = view.deleteRequest('tok', 'research', '/r', { slug: 'slug-1' });
    assert.equal(req.method, 'POST');
    assert.equal(req.url, '/api/research-delete');
    assert.deepEqual(JSON.parse(req.body), { repo: '/r', slug: 'slug-1' });
    assert.equal(view.deleteRequest('tok', 'research', '/r', { slug: '' }), null);
  });

  test('a research bin maps back to a delete target with a prompt', () => {
    const target = view.deleteKeyFromDataset({ kind: 'research', repo: '/r', slug: 's1', status: 'paused', label: 'Topic' });
    assert.deepEqual(target, { kind: 'research', repo: '/r', key: { slug: 's1' }, label: 'Topic', status: 'paused' });
    assert.equal(view.deleteKeyFromDataset({ kind: 'research', repo: '/r', slug: '' }), null);
    assert.equal(view.deletePrompt(target),
      'Delete research "Topic"?\nThis deletes the research file s1.md and its working folder.\nYou cannot undo this.');
    assert.ok(view.deletePrompt(Object.assign({}, target, { status: 'in progress' })).endsWith('\nA research run can still use this file.'));
  });
});

describe('render researchPanel', () => {
  const repos = [{ root: '/a', name: 'a', research: [
    { slug: 'r-run', topic: 'Running topic', status: 'in progress', startedAt: '2026-10-08T10:00:00Z', caller: 'preplan', unread: false },
    { slug: 'r-pause', topic: 'Paused topic', status: 'paused', startedAt: '2026-10-07T10:00:00Z', caller: 'user', unread: false },
    { slug: 'r-polish', topic: 'Polish topic', status: 'polishing', startedAt: '2026-10-06T10:00:00Z', caller: 'plan', unread: false },
    { slug: 'r-done', topic: 'Done topic', status: 'complete', startedAt: '2026-10-05T10:00:00Z', caller: 'user', unread: false },
    { slug: 'r-part', topic: 'Partial topic', status: 'partial', startedAt: '2026-10-04T10:00:00Z', caller: '', unread: false },
    { slug: 'r-bad', topic: 'r-bad', status: '', startedAt: '', caller: '', unread: true },
  ] }];
  const rowsOf = (panel) => findAll(oneByClass(panel, 'pp'), (n) => n.tagName === 'tbody')[0].children;

  test('researchPanel draws rows, menu and bin', () => {
    const panel = render.researchPanel(fakeDoc(), view, repos, new Set());
    assert.equal(panel.className, 'list-panel hist-panel rs-panel');
    assert.equal(textOf(oneByClass(panel, 'list-title')), 'Research (6)');
    assert.deepEqual(findAll(oneByClass(panel, 'pp'), (n) => n.tagName === 'th').map(textOf), ['status', 'topic', 'caller', 'started', '']);
    const rows = rowsOf(panel);
    assert.equal(rows.length, 6);
    const first = rows[0];
    assert.equal(oneByClass(first, 'pp-name').textContent, 'Running topic');
    assert.equal(oneByClass(first, 'rs-caller').textContent, 'preplan');
    assert.equal(oneByClass(first, 'h-when').textContent, view.dateLabel('2026-10-08T10:00:00Z'));
    assert.equal(oneByClass(first, 'h-when').attrs.title, '2026-10-08T10:00:00Z');
    const menu = oneByClass(first, 'pp-menu');
    assert.equal(menu.tagName, 'select');
    assert.deepEqual(menu.children.map((o) => o.value), view.RESEARCH_STATUS_MENU);
    assert.deepEqual(menu.children.filter((o) => o.selected).map((o) => o.value), ['in progress']);
    assert.equal(menu.attrs['data-rs-set'], 'r-run');
    assert.equal(menu.attrs['data-repo'], '/a');
    const bin = oneByClass(first, 'pp-remove');
    assert.equal(bin.tagName, 'button');
    assert.deepEqual(datasetOf(bin), { kind: 'research', repo: '/a', slug: 'r-run', status: 'in progress', label: 'Running topic' });
    assert.ok(view.deleteKeyFromDataset(datasetOf(bin)));
  });

  test('only an in progress or paused row has the menu; other rows show the status as text', () => {
    const rows = rowsOf(render.researchPanel(fakeDoc(), view, repos, new Set()));
    assert.deepEqual(rows.map((r) => byClass(r, 'pp-menu').length), [1, 1, 0, 0, 0, 0]);
    assert.deepEqual(byClass(rows[1], 'pp-menu')[0].children.filter((o) => o.selected).map((o) => o.value), ['paused']);
    assert.deepEqual(rows.slice(2, 5).map((r) => textOf(oneByClass(r, 'pp-status'))), ['polishing', 'complete', 'partial']);
  });

  test('an unread row shows the unread label and no menu; every row has a bin', () => {
    const rows = rowsOf(render.researchPanel(fakeDoc(), view, repos, new Set()));
    assert.equal(textOf(oneByClass(rows[5], 'rs-unread')), 'summary unreadable');
    assert.equal(byClass(rows[5], 'pp-menu').length, 0);
    assert.equal(byClass(rows[0], 'rs-unread').length, 0);
    assert.equal(rows.filter((r) => byClass(r, 'pp-remove').length === 1).length, 6);
  });

  test('the text of a research file goes in as text', () => {
    const hostile = '<img src=x onerror=alert(1)>';
    const panel = render.researchPanel(fakeDoc(), view, [{ root: '/r', name: 'r', research: [
      { slug: 'x', topic: hostile, status: 'complete', startedAt: '', caller: hostile, unread: false },
    ] }], new Set());
    assert.equal(oneByClass(panel, 'pp-name').textContent, hostile);
    assert.equal(oneByClass(panel, 'rs-caller').textContent, hostile);
    assert.equal(findAll(panel, (n) => 'innerHTML' in n || 'outerHTML' in n).length, 0);
  });

  test('researchPanel draws No research', () => {
    const panel = render.researchPanel(fakeDoc(), view, [{ root: '/c', name: 'c' }], new Set());
    assert.equal(panel.children.length, 2);
    const line = oneByClass(panel, 'generic-line');
    assert.equal(line.textContent, 'No research');
    assert.equal(line.attrs['data-empty'], 'no-research');
    assert.equal(byClass(panel, 'pp').length, 0);
  });
});

describe('render activityPanel Research box', () => {
  const research = (n) => ({ slug: 'r' + n, topic: 'R' + n, status: 'complete', startedAt: '2026-10-0' + n + 'T10:00:00Z', caller: 'user', unread: false });
  const boxOf = (repos, scope) => {
    const grid = render.activityPanel(fakeDoc(), view, repos, scope || new Set());
    assert.equal(grid.children.length, 4);
    return grid.children[3];
  };

  test('activityPanel draws the Research box', () => {
    const box = boxOf([{ root: '/a', name: 'a', research: [1, 2, 3, 4, 5, 6, 7].map(research) }]);
    assert.equal(box.tagName, 'section');
    assert.deepEqual(classesOf(box), ['list-panel', 'act-research-box']);
    assert.equal(textOf(oneByClass(box, 'list-title')), 'Research (5)');
    const rows = byClass(box, 'act-research');
    assert.equal(rows.length, 5);
    assert.deepEqual(rows.map((r) => r.className), Array(5).fill('act-row act-research'));
    assert.deepEqual(rows.map((r) => oneByClass(r, 'pp-name').textContent), ['R7', 'R6', 'R5', 'R4', 'R3']);
    assert.equal(findAll(box, (n) => n.tagName === 'button').length, 0);
    const link = byClass(box, 'act-link')[0];
    assert.equal(link.tagName, 'a');
    assert.equal(link.attrs.href, '#research');
  });

  test('the Research box does not use act-wide and the Preplans box keeps it', () => {
    const grid = render.activityPanel(fakeDoc(), view, FIXTURE.repos, new Set());
    assert.equal(byClass(grid, 'act-wide').length, 1);
    assert.equal(classesOf(grid.children[3]).includes('act-wide'), false);
  });

  test('the Research box rows of the fixture follow the scope', () => {
    const box = boxOf(FIXTURE.repos);
    assert.equal(textOf(oneByClass(box, 'list-title')), 'Research (3)');
    assert.equal(textOf(oneByClass(boxOf(FIXTURE.repos, new Set([fixtureRepo('identity-service').root])), 'list-title')), 'Research (0)');
  });

  test('an empty Research box shows No research', () => {
    const box = boxOf([{ root: '/c', name: 'c' }]);
    assert.equal(textOf(oneByClass(box, 'list-title')), 'Research (0)');
    assert.equal(oneByClass(box, 'generic-line').textContent, 'No research');
    assert.equal(byClass(box, 'act-research').length, 0);
  });

  test('a changed research list changes the Activity panel signature', () => {
    const a = [{ root: '/a', name: 'a', research: [research(1)] }];
    const b = [{ root: '/a', name: 'a', research: [research(1), research(2)] }];
    assert.notEqual(view.panelSignatures(a, new Set(), '').activity, view.panelSignatures(b, new Set(), '').activity);
  });
});

describe('app.js research wiring', () => {
  const app = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');

  test('app.js wires the research panel', () => {
    assert.ok(app.includes("if (name === 'research') replaceChildren(tabs.research.panel, [draw.researchPanel(document, view, repos, scope, ui)]);"));
    const at = app.indexOf('tabs.research.panel.addEventListener(\'click\'');
    assert.ok(at >= 0, 'app.js has no click handler of the Research panel');
    const click = app.slice(at, app.indexOf('});', at));
    assert.ok(click.includes("closest('[data-kind]')") && click.includes('deleteItem(del)'));
    const change = app.slice(app.indexOf('tabs.research.panel.addEventListener(\'change\''));
    assert.ok(change.includes("closest('[data-rs-set]')"));
    assert.ok(change.includes('view.researchStatusRequest(pageToken()'));
    assert.ok(change.includes('showWriteError(outcome.text)'));
  });

  test('a research menu keeps its focus key through a redraw', () => {
    const focusKey = app.slice(app.indexOf('function focusKeyOf('), app.indexOf('\n}\n', app.indexOf('function focusKeyOf(')));
    assert.ok(focusKey.includes("hasAttribute('data-rs-set')"));
    assert.ok(app.slice(app.indexOf('function restoreFocus(')).includes('[data-rs-set]'));
  });
});
