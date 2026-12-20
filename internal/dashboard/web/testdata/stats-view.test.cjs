'use strict';

/**
 * Tests for the Stats tab drawing (internal/dashboard/web/static/stats-view.js).
 * Uses Node's built-in test runner (node --test), like view.test.cjs. The
 * builders run on a fake document.
 */

const { test, describe } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const stats = require('../static/stats-view.js');

function fakeDoc() {
  function node(tag) {
    return {
      tagName: tag, className: '', attrs: {}, children: [], textContent: '', style: {},
      setAttribute(k, v) { this.attrs[k] = String(v); },
      appendChild(c) { this.children.push(c); return c; },
      replaceChildren(...nodes) { this.children = nodes; },
    };
  }
  return { createElement: node };
}

function textOf(n) {
  return n.textContent + n.children.map(textOf).join('|');
}

function findAll(n, match) {
  const out = match(n) ? [n] : [];
  for (const c of n.children) out.push(...findAll(c, match));
  return out;
}

const byClass = (n, cls) => findAll(n, (x) => x.className.split(' ').includes(cls));

const ITEMS = {
  historyAvailable: true, recorded: 10, closed: 4, closedPercent: 40, open: 6, openOver30Days: 2, medianAgeDays: 12,
  weeks: [
    { weekStart: '2026-12-07', opened: 10, closed: 1 },
    { weekStart: '2026-12-14', opened: 5, closed: 0 },
  ],
  oldestHigh: [{ id: 'abc', repo: 'one', title: 'Fix it', ageDays: 40 }],
};

function blocks(over) {
  return Object.assign({
    items: ITEMS,
    pipelines: { ship: 3, plan: 2 },
    skills: {
      recordedSince: '2026-12-01', error: null,
      rows: [
        { name: 'ship', about: 'Run the ship pipeline', byUser: 4, bySkill: 1 },
        { name: 'harden', about: 'Harden guardrails', byUser: 0, bySkill: 0 },
      ],
    },
    phases: [{
      name: 'execute', runs: 3, averageMs: 90000, medianMs: 60000,
      split: { runs: 2, averageWorkMs: 30000, medianWorkMs: 20000, averageWaitMs: 60000, medianWaitMs: 40000 },
    }],
    issues: { runs: 2, found: { average: 3, median: 2 }, fixed: { average: 2, median: 2 }, leftOpen: { average: 1, median: 0 } },
  }, over);
}

function payload() {
  return {
    generatedAt: '2026-12-20T10:00:00Z',
    totals: blocks(),
    repos: [
      { root: '/a', name: 'one', error: null, warnings: [], stats: blocks() },
      { root: '/b', name: 'two', error: 'cannot read repo folder', warnings: [], stats: null },
    ],
  };
}

describe('exports', () => {
  test('stats-view.js exports the 4 names', () => {
    assert.deepEqual(Object.keys(stats).sort(), ['loadStats', 'renderStats', 'statsBlock', 'weekChart']);
  });

  test('without module, the file sets root.sdlcStats', () => {
    const src = fs.readFileSync(path.join(__dirname, '../static/stats-view.js'), 'utf8');
    const fakeRoot = {};
    new Function('module', src).call(fakeRoot, undefined);
    assert.equal(typeof fakeRoot.sdlcStats.renderStats, 'function');
  });
});

describe('renderStats', () => {
  test('draws the five blocks in order', () => {
    const container = fakeDoc().createElement('div');
    stats.renderStats(fakeDoc(), container, payload());
    const titles = container.children.map((s) => s.children[0].textContent);
    assert.deepEqual(titles, ['Items', 'Pipelines', 'Skills', 'Phases', 'Issues']);
  });

  test('each block shows the total and one row for each repo, or its error', () => {
    const container = fakeDoc().createElement('div');
    stats.renderStats(fakeDoc(), container, payload());
    const pipelines = container.children[1];
    const rows = findAll(pipelines, (n) => n.tagName === 'tr').slice(1);
    assert.equal(rows.length, 3);
    assert.ok(textOf(rows[0]).includes('Total'));
    assert.ok(textOf(rows[1]).includes('one'));
    assert.ok(textOf(rows[2]).includes('cannot read repo folder'));
  });

  test('replaces the old children', () => {
    const container = fakeDoc().createElement('div');
    container.children = [{ stale: true }];
    stats.renderStats(fakeDoc(), container, payload());
    assert.equal(container.children.length, 5);
  });
});

describe('statsBlock', () => {
  test('statsBlock shows No data for an empty list', () => {
    const section = stats.statsBlock(fakeDoc(), 'phases', { phases: [] }, []);
    assert.equal(section.children[0].textContent, 'Phases');
    assert.equal(section.children.length, 2);
    assert.equal(section.children[1].textContent, 'No data');
  });

  test('skills with no rows show No data', () => {
    const section = stats.statsBlock(fakeDoc(), 'skills', { skills: { recordedSince: null, error: null, rows: [] } }, []);
    assert.equal(section.children[1].textContent, 'No data');
  });

  test('a null scalar shows No data, not 0', () => {
    const totals = { items: Object.assign({}, ITEMS, { closedPercent: null, closed: null, recorded: null, medianAgeDays: null }) };
    const section = stats.statsBlock(fakeDoc(), 'items', totals, []);
    const cells = byClass(section, 'x').concat(findAll(section, (n) => n.tagName === 'td'));
    const closed = cells.find((c) => c.attrs['data-label'] === 'Closed');
    const age = cells.find((c) => c.attrs['data-label'] === 'Median age');
    assert.equal(closed.textContent, 'No data');
    assert.equal(age.textContent, 'No data');
  });

  test('a null block shows No data in its cells', () => {
    const section = stats.statsBlock(fakeDoc(), 'pipelines', { pipelines: null }, []);
    const cells = findAll(section, (n) => n.tagName === 'td' && n.attrs['data-label'] === 'Ship');
    assert.equal(cells.length, 0);
    assert.ok(textOf(section).includes('No data'));
  });

  test('skills with both counts at 0 show as not used, with their about text', () => {
    const section = stats.statsBlock(fakeDoc(), 'skills', blocks(), []);
    const unused = findAll(section, (n) => n.tagName === 'tr' && textOf(n).includes('harden'))[0];
    const text = textOf(unused);
    assert.ok(text.includes('Not used'));
    assert.ok(text.includes('Harden guardrails'));
    const used = findAll(section, (n) => n.tagName === 'tr' && textOf(n).includes('Run the ship pipeline'))[0];
    assert.ok(!textOf(used).includes('Not used'));
  });

  test('phases show the work and wait split', () => {
    const section = stats.statsBlock(fakeDoc(), 'phases', blocks(), []);
    const text = textOf(section);
    assert.ok(text.includes('work 30s / 20s, wait 1m / 40s'));
    assert.ok(text.includes('1m'));
  });

  test('items show the percent, the chart and the oldest high item', () => {
    const section = stats.statsBlock(fakeDoc(), 'items', blocks(), []);
    assert.ok(textOf(section).includes('40% (4 of 10)'));
    assert.equal(byClass(section, 'stats-week').length, 2);
    assert.ok(textOf(section).includes('abc Fix it (40 d, one)'));
  });

  test('items with empty weeks and oldestHigh show No data lines', () => {
    const items = Object.assign({}, ITEMS, { weeks: [], oldestHigh: [] });
    const section = stats.statsBlock(fakeDoc(), 'items', { items }, []);
    assert.equal(byClass(section, 'stats-weeks').length, 0);
    assert.equal(byClass(section, 'generic-line').filter((n) => n.textContent === 'No data').length, 2);
  });

  test('a repo error with data keeps the data and shows the error', () => {
    const repos = [{ root: '/a', name: 'one', error: 'git log failed', stats: blocks() }];
    const section = stats.statsBlock(fakeDoc(), 'pipelines', blocks(), repos);
    const rows = findAll(section, (n) => n.tagName === 'tr').slice(1);
    assert.ok(textOf(rows[1]).includes('git log failed'));
    assert.ok(textOf(rows[1]).includes('3'));
  });

  test('the skills error of a repo shows instead of rows', () => {
    const skills = { recordedSince: null, error: 'usage.jsonl unreadable', rows: [] };
    const section = stats.statsBlock(fakeDoc(), 'skills', { skills }, []);
    assert.ok(textOf(section).includes('usage.jsonl unreadable'));
  });

  test('the text of the stats enters through textContent only', () => {
    const repos = [{ root: '/a', name: '<b>x</b>', error: null, stats: blocks() }];
    const section = stats.statsBlock(fakeDoc(), 'pipelines', blocks(), repos);
    assert.ok(textOf(section).includes('<b>x</b>'));
  });
});

describe('weekChart', () => {
  test('one bar group for each week, scaled to the largest count', () => {
    const chart = stats.weekChart(fakeDoc(), ITEMS.weeks);
    assert.equal(chart.className, 'stats-weeks');
    assert.equal(chart.children.length, 2);
    const first = chart.children[0];
    assert.equal(first.className, 'stats-week');
    assert.equal(first.attrs.title, '2026-12-07: 10 opened, 1 closed');
    assert.equal(first.children[0].className, 'bar-opened');
    assert.equal(first.children[0].style.height, '100%');
    assert.equal(first.children[1].className, 'bar-closed');
    assert.equal(first.children[1].style.height, '10%');
    assert.equal(first.children[2].className, 'week-label');
    assert.equal(first.children[2].textContent, '12-07');
    assert.equal(chart.children[1].children[1].style.height, '0%');
  });

  test('all zero counts give 0% bars', () => {
    const chart = stats.weekChart(fakeDoc(), [{ weekStart: '2026-12-07', opened: 0, closed: 0 }]);
    assert.equal(chart.children[0].children[0].style.height, '0%');
  });

  test('no weeks give an empty chart', () => {
    assert.equal(stats.weekChart(fakeDoc(), []).children.length, 0);
  });
});

describe('loadStats', () => {
  function okFetch(body) {
    return (url) => {
      okFetch.url = url;
      return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(body) });
    };
  }

  test('fetches /api/stats and draws the blocks', async () => {
    const container = fakeDoc().createElement('div');
    await stats.loadStats(fakeDoc(), container, okFetch(payload()));
    assert.equal(okFetch.url, '/api/stats');
    assert.equal(container.children.length, 5);
  });

  test('loadStats replaces the panel on a second call', async () => {
    const container = fakeDoc().createElement('div');
    await stats.loadStats(fakeDoc(), container, okFetch(payload()));
    const first = container.children[0];
    const next = payload();
    next.totals.pipelines = { ship: 99, plan: 1 };
    await stats.loadStats(fakeDoc(), container, okFetch(next));
    assert.equal(container.children.length, 5);
    assert.notEqual(container.children[0], first);
    assert.ok(textOf(container.children[1]).includes('99'));
  });

  test('a fetch error shows its message in the container', async () => {
    const container = fakeDoc().createElement('div');
    await stats.loadStats(fakeDoc(), container, () => Promise.reject(new Error('network down')));
    assert.equal(container.children.length, 1);
    assert.equal(container.children[0].textContent, 'network down');
  });

  test('a bad HTTP status shows an error message', async () => {
    const container = fakeDoc().createElement('div');
    await stats.loadStats(fakeDoc(), container, () => Promise.resolve({ ok: false, status: 500, json: () => Promise.resolve({}) }));
    assert.equal(container.children[0].textContent, 'Stats request failed: HTTP 500');
  });

  test('an older load that ends last draws nothing', async () => {
    const container = fakeDoc().createElement('div');
    let release;
    const slow = () => new Promise((resolve) => { release = () => resolve({ ok: true, status: 200, json: () => Promise.resolve(payload()) }); });
    const older = stats.loadStats(fakeDoc(), container, slow);
    const newer = stats.loadStats(fakeDoc(), container, () => Promise.reject(new Error('newer error')));
    await newer;
    release();
    await older;
    assert.equal(container.children[0].textContent, 'newer error');
  });
});

describe('app.js stats wiring', () => {
  const app = fs.readFileSync(path.join(__dirname, '../static/app.js'), 'utf8');

  test('app.js selectTab loads stats on every stats select', () => {
    const start = app.indexOf('function selectTab(');
    assert.ok(start >= 0, 'app.js has no selectTab');
    const body = app.slice(start, app.indexOf('\n}\n', start));
    const call = "if (name === 'stats') window.sdlcStats.loadStats(document, tabs.stats.panel, window.fetch.bind(window));";
    assert.ok(body.includes(call), 'selectTab does not load the stats');
    // The load does not depend on changed.
    assert.ok(!body.includes('changed && ' + call));
    assert.ok(!/if \(changed[^\n]*\n[^\n]*loadStats/.test(body), 'the load sits under changed');
  });
});
