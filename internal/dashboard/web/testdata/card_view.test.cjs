'use strict';

/**
 * Tests for the dashboard_card MCP App view (internal/tools/dashboard_card.html).
 * Uses Node's built-in test runner (node --test), like view.test.cjs. The test
 * runs the inline script of the view in a Node vm context with a fake host:
 * a fake window.parent that records each posted message, a fake card element,
 * and fake timers.
 */

const { test, describe } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const HTML = path.join(__dirname, '..', '..', '..', 'tools', 'dashboard_card.html');
const RUN_ID = 'ship-feat-x-20261116T175538Z';
const PLAN_ID = 'plan-feat-x-20261212T091500Z';
const STOPPED = 'Stopped — resume with --resume';

// load runs the view script with a fake host and returns the host handles.
// documentElement, when given, is the fake page element that the view
// measures for ui/notifications/size-changed.
function load(documentElement) {
  const html = fs.readFileSync(HTML, 'utf8');
  const m = html.match(/<script>([\s\S]*?)<\/script>/);
  assert.ok(m, 'the view has one inline script');

  const posted = [];
  const timers = new Map();
  let nextTimer = 1;
  const winListeners = {};
  const root = {
    innerHTML: '',
    listeners: {},
    addEventListener(type, fn) { this.listeners[type] = fn; },
  };
  const parent = {
    // JSON round trip: the messages become objects of this realm.
    postMessage(msg) { posted.push(JSON.parse(JSON.stringify(msg))); },
  };
  const ctx = {
    window: { parent, addEventListener(type, fn) { winListeners[type] = fn; } },
    document: { documentElement, getElementById: (id) => (id === 'card' ? root : null) },
    setTimeout(fn, ms) { const id = nextTimer++; timers.set(id, { fn, ms }); return id; },
    clearTimeout(id) { timers.delete(id); },
  };
  vm.createContext(ctx);
  vm.runInContext(m[1], ctx);

  return {
    posted,
    timers,
    root,
    deliver(msg, source) { winListeners.message({ data: msg, source: source === undefined ? parent : source }); },
    fireTimer() {
      const [id, t] = [...timers][0];
      timers.delete(id);
      t.fn();
    },
    click(action) {
      root.listeners.click({ target: { getAttribute: (n) => (n === 'data-action' ? action : null) } });
    },
    methods() { return posted.map((p) => p.method); },
    calls() { return posted.filter((p) => p.method === 'tools/call'); },
  };
}

// flush lets the promise callbacks of the view run.
const flush = () => new Promise((resolve) => setImmediate(resolve));

// card returns a card of the dashboard_card tool with the given changes.
function card(changes) {
  return Object.assign({
    summary: 's',
    runId: RUN_ID,
    kind: 'ship',
    branch: 'feat/x',
    status: 'running',
    final: false,
    startedAt: '2026-11-16T17:55:38Z',
    completedAt: null,
    steps: [{ name: 'execute', status: 'completed' }],
    issues: {},
    next: 'n',
  }, changes);
}

// result wraps a card as a successful tool result.
function result(out) {
  return { content: [{ type: 'text', text: '# dashboard_card — ok' }], structuredContent: out };
}

// start answers ui/initialize and returns the host after the handshake.
async function start() {
  const h = load();
  const init = h.posted[0];
  h.deliver({ jsonrpc: '2.0', id: init.id, result: { protocolVersion: '2026-01-26', hostInfo: { name: 'fake', version: '0' }, hostCapabilities: {}, hostContext: {} } });
  await flush();
  return h;
}

// toolResult sends the first tool result of the card.
function toolResult(h, out) {
  h.deliver({ jsonrpc: '2.0', method: 'ui/notifications/tool-result', params: result(out) });
}

// reply answers the last tools/call request.
async function reply(h, msg) {
  const call = h.calls().at(-1);
  h.deliver(Object.assign({ jsonrpc: '2.0', id: call.id }, msg));
  await flush();
}

// polling returns a host whose view polls a running card.
async function polling() {
  const h = await start();
  toolResult(h, card());
  assert.equal(h.timers.size, 1);
  return h;
}

describe('call order', () => {
  test('follows the sequence diagram', async () => {
    const h = load();
    assert.deepEqual(h.posted[0], {
      jsonrpc: '2.0',
      id: h.posted[0].id,
      method: 'ui/initialize',
      params: { protocolVersion: '2026-01-26', appInfo: { name: 'sdlc-dashboard-card', version: '1.0.0' }, appCapabilities: {} },
    });
    h.deliver({ jsonrpc: '2.0', id: h.posted[0].id, result: {} });
    await flush();
    assert.deepEqual(h.posted[1], { jsonrpc: '2.0', method: 'ui/notifications/initialized' });

    toolResult(h, card());
    assert.match(h.root.innerHTML, new RegExp(RUN_ID));
    assert.deepEqual([...h.timers.values()].map((t) => t.ms), [15000]);

    h.fireTimer();
    assert.deepEqual(h.calls().at(-1).params, { name: 'dashboard_card', arguments: { runId: RUN_ID } });
    await reply(h, { result: result(card({ steps: [{ name: 'commit', status: 'in_progress' }] })) });
    assert.match(h.root.innerHTML, /commit/);
    assert.deepEqual(h.methods(), ['ui/initialize', 'ui/notifications/initialized', 'tools/call']);
  });

  test('each draw is followed by ui/notifications/size-changed when the page can be measured', async () => {
    const page = { scrollWidth: 320, scrollHeight: 180 };
    const h = load(page);
    h.deliver({ jsonrpc: '2.0', id: h.posted[0].id, result: {} });
    await flush();
    toolResult(h, card());
    assert.deepEqual(h.methods(), ['ui/initialize', 'ui/notifications/initialized', 'ui/notifications/size-changed']);
    assert.deepEqual(h.posted[2], { jsonrpc: '2.0', method: 'ui/notifications/size-changed', params: { width: 320, height: 180 } });

    page.scrollHeight = 240;
    h.fireTimer();
    await reply(h, { result: result(card({ status: 'completed' })) });
    assert.deepEqual(h.methods().slice(3), ['tools/call', 'ui/notifications/size-changed']);
    assert.deepEqual(h.posted.at(-1).params, { width: 320, height: 240 });
  });

  test('ignores a message that does not come from the host', async () => {
    const h = await start();
    h.deliver({ jsonrpc: '2.0', method: 'ui/notifications/tool-result', params: result(card()) }, {});
    assert.equal(h.root.innerHTML, '');
    assert.equal(h.timers.size, 0);
  });

  test('a failed ui/initialize shows the host error and sends no initialized notification', async () => {
    const h = load();
    h.deliver({ jsonrpc: '2.0', id: h.posted[0].id, error: { code: -32601, message: 'not supported' } });
    await flush();
    assert.equal(h.root.innerHTML, '<p class="note">Card host error: not supported</p>');
    assert.deepEqual(h.methods(), ['ui/initialize']);
  });

  test('an isError tool-result shows the error and starts no timer', async () => {
    const h = await start();
    const text = '# dashboard_card — error (domain)\n\n## What happened\nrun ' + RUN_ID + ' belongs to another T3 thread\n';
    h.deliver({ jsonrpc: '2.0', method: 'ui/notifications/tool-result', params: { isError: true, content: [{ type: 'text', text }] } });
    assert.equal(h.root.innerHTML, '<p class="note">Card error: run ' + RUN_ID + ' belongs to another T3 thread</p>');
    assert.equal(h.timers.size, 0);
    h.click('refresh');
    assert.equal(h.calls().length, 0, 'no runId, so Refresh sends nothing');
  });
});

describe('refresh states', () => {
  test('waiting, tool-result with final true: a running status shows as stopped', async () => {
    const h = await start();
    toolResult(h, card({ final: true }));
    assert.match(h.root.innerHTML, new RegExp('class="status stopped">' + STOPPED + '<'));
    assert.match(h.root.innerHTML, new RegExp('Completed: ' + STOPPED));
    assert.equal(h.timers.size, 0);
  });

  test('waiting, tool-result with status running: draw and start a 15 s timer', async () => {
    const h = await start();
    toolResult(h, card());
    assert.match(h.root.innerHTML, /class="status running">Running</);
    assert.deepEqual([...h.timers.values()].map((t) => t.ms), [15000]);
  });

  test('waiting, tool-result with another status: draw and stop', async () => {
    const h = await start();
    toolResult(h, card({ status: 'completed', completedAt: '2026-11-16T18:10:00Z' }));
    assert.match(h.root.innerHTML, /class="status completed">Completed</);
    assert.match(h.root.innerHTML, /Completed: 2026-11-16T18:10:00Z/);
    assert.equal(h.timers.size, 0);
  });

  test('polling, timer: tools/call with the same runId', async () => {
    const h = await polling();
    h.fireTimer();
    assert.equal(h.calls().length, 1);
    assert.deepEqual(h.calls()[0].params, { name: 'dashboard_card', arguments: { runId: RUN_ID } });
  });

  test('polling, result with status running: draw and keep polling', async () => {
    const h = await polling();
    h.fireTimer();
    await reply(h, { result: result(card({ branch: 'feat/next' })) });
    assert.match(h.root.innerHTML, /Branch: feat\/next/);
    assert.deepEqual([...h.timers.values()].map((t) => t.ms), [15000]);
  });

  test('polling, result with another status: draw and stop the timer', async () => {
    const h = await polling();
    h.fireTimer();
    await reply(h, { result: result(card({ status: 'failed' })) });
    assert.match(h.root.innerHTML, /class="status failed">Failed</);
    assert.equal(h.timers.size, 0);
  });

  test('polling, call error: show the first line and stop the timer', async () => {
    const h = await polling();
    h.fireTimer();
    await reply(h, { error: { code: -32603, message: 'host gone\nmore text' } });
    assert.match(h.root.innerHTML, /<p class="note">Refresh stopped: host gone<\/p>/);
    assert.match(h.root.innerHTML, new RegExp(RUN_ID), 'the last card stays');
    assert.equal(h.timers.size, 0);
  });

  test('polling, isError result: show the first message line and stop the timer', async () => {
    const h = await polling();
    h.fireTimer();
    const text = '# dashboard_card — error (domain)\n\n## What happened\nrun ' + RUN_ID + ' not found\n\n## Do this\nUse the stateFile.\n';
    await reply(h, { result: { isError: true, content: [{ type: 'text', text }] } });
    assert.match(h.root.innerHTML, new RegExp('Refresh stopped: run ' + RUN_ID + ' not found<'));
    assert.equal(h.timers.size, 0);
  });

  test('Refresh button: one tools/call, then the timer rules', async () => {
    const h = await start();
    toolResult(h, card({ status: 'completed' }));
    h.click('refresh');
    h.click('refresh');
    assert.equal(h.calls().length, 1, 'a second click during a call sends nothing');
    await reply(h, { result: result(card()) });
    assert.deepEqual([...h.timers.values()].map((t) => t.ms), [15000]);
  });

  test('Refresh button on an end card keeps final and starts no timer', async () => {
    const h = await start();
    toolResult(h, card({ final: true }));
    h.click('refresh');
    assert.deepEqual(h.calls()[0].params, { name: 'dashboard_card', arguments: { runId: RUN_ID, final: true } });
    await reply(h, { result: result(card({ final: true })) });
    assert.match(h.root.innerHTML, new RegExp(STOPPED));
    assert.equal(h.timers.size, 0);
  });
});

describe('empty and absent values', () => {
  test('steps, issues, completedAt and t3ThreadId', async () => {
    const h = await start();
    toolResult(h, card({ steps: [], issues: {}, completedAt: null }));
    assert.match(h.root.innerHTML, /<p class="empty">No steps yet\.<\/p>/);
    assert.match(h.root.innerHTML, /<p class="empty">No issues\.<\/p>/);
    assert.match(h.root.innerHTML, /Completed: Running</);
    assert.doesNotMatch(h.root.innerHTML, /T3 thread/);
  });

  test('filled values show the thread chip and issue counts in key order', async () => {
    const h = await start();
    toolResult(h, card({ t3ThreadId: 'thread-a', issues: { medium: 2, high: 1 } }));
    assert.match(h.root.innerHTML, /<span class="chip thread">T3 thread thread-a<\/span>/);
    assert.match(h.root.innerHTML, /<span class="chip sev sev-high">high 1<\/span><span class="chip sev sev-medium">medium 2<\/span>/);
  });
});

describe('escaping', () => {
  test('state text and error text are escaped', async () => {
    const h = await start();
    toolResult(h, card({
      branch: '<b>x</b>',
      status: 'odd"status',
      steps: [{ name: '<i>s</i>', status: 'x"y' }],
    }));
    const out = h.root.innerHTML;
    assert.match(out, /Branch: &lt;b&gt;x&lt;\/b&gt;/);
    assert.match(out, /&lt;i&gt;s&lt;\/i&gt;/);
    assert.match(out, /class="status unknown">Odd&quot;status</);
    assert.match(out, /<li class="">/);
    assert.doesNotMatch(out, /<b>|<i>/);

    h.click('refresh');
    await reply(h, { error: { message: '<script>bad' } });
    assert.match(h.root.innerHTML, /Refresh stopped: &lt;script&gt;bad/);
  });
});

describe('snapshot card', () => {
  test('snapshot true draws once, sets no timer and says it does not update', async () => {
    const h = await start();
    toolResult(h, card({ snapshot: true }));
    assert.match(h.root.innerHTML, /class="status running">Running</);
    assert.match(h.root.innerHTML, /Snapshot — does not update/);
    assert.doesNotMatch(h.root.innerHTML, /Updates every 15 s/);
    assert.equal(h.timers.size, 0);
  });

  test('Refresh on a snapshot card sends snapshot true and starts no timer', async () => {
    const h = await start();
    toolResult(h, card({ snapshot: true }));
    h.click('refresh');
    assert.deepEqual(h.calls()[0].params, { name: 'dashboard_card', arguments: { runId: RUN_ID, snapshot: true } });
    await reply(h, { result: result(card({ snapshot: true, branch: 'feat/next' })) });
    assert.match(h.root.innerHTML, /Branch: feat\/next/);
    assert.match(h.root.innerHTML, /Snapshot — does not update/);
    assert.equal(h.timers.size, 0);
  });

  test('final wins over snapshot: end card, no timer, Refresh sends final only', async () => {
    const h = await start();
    toolResult(h, card({ final: true, snapshot: true }));
    assert.match(h.root.innerHTML, /End of run/);
    assert.doesNotMatch(h.root.innerHTML, /Snapshot — does not update/);
    assert.equal(h.timers.size, 0);
    h.click('refresh');
    assert.deepEqual(h.calls()[0].params, { name: 'dashboard_card', arguments: { runId: RUN_ID, final: true } });
  });

  test('a live card after a snapshot card polls again and refreshes without snapshot', async () => {
    const h = await start();
    toolResult(h, card({ snapshot: true }));
    toolResult(h, card());
    assert.deepEqual([...h.timers.values()].map((t) => t.ms), [15000]);
    assert.match(h.root.innerHTML, /Updates every 15 s/);
    h.fireTimer();
    assert.deepEqual(h.calls()[0].params, { name: 'dashboard_card', arguments: { runId: RUN_ID } });
  });

  test('the run time of a snapshot card does not count up', async () => {
    const h = await start();
    toolResult(h, card({ snapshot: true }));
    const first = h.root.innerHTML.match(/<span class="dur"[^>]*>.*?<\/span>/);
    assert.ok(first, 'the head has a run time');
    assert.equal(h.timers.size, 0, 'no timer redraws the card');
    assert.equal(h.root.innerHTML.match(/<span class="dur"[^>]*>.*?<\/span>/)[0], first[0]);
  });
});

describe('wave rows and task counters', () => {
  const waveStep = {
    name: 'execute',
    status: 'in_progress',
    tasksDone: 3,
    tasksTotal: 5,
    waves: [
      { name: 'wave 1', status: 'completed', tasksDone: 2, tasksTotal: 2 },
      { name: 'wave 2', status: 'in_progress', tasksDone: 1, tasksTotal: 3 },
    ],
  };

  test('a step with waves shows one nested row for each wave and its own counter', async () => {
    const h = await start();
    toolResult(h, card({ steps: [waveStep] }));
    const out = h.root.innerHTML;
    assert.match(out, /<span class="nm">execute<\/span> <span class="tc">3\/5 tasks<\/span> <span class="st">in progress<\/span><ol class="waves">/);
    assert.match(out, /<li class="card-wave completed"><span class="nm">wave 1<\/span> <span class="tc">2\/2 tasks<\/span> <span class="st">completed<\/span><\/li>/);
    assert.match(out, /<li class="card-wave in_progress"><span class="nm">wave 2<\/span> <span class="tc">1\/3 tasks<\/span> <span class="st">in progress<\/span><\/li>/);
    assert.equal(out.match(/class="card-wave /g).length, 2);
  });

  test('a step with a counter and no waves shows the counter only', async () => {
    const h = await start();
    toolResult(h, card({ steps: [{ name: 'execute', status: 'completed', tasksDone: 4, tasksTotal: 4 }] }));
    assert.match(h.root.innerHTML, /<span class="tc">4\/4 tasks<\/span>/);
    assert.doesNotMatch(h.root.innerHTML, /class="waves"|card-wave/);
  });

  test('a step with no counter and no waves keeps the old row', async () => {
    const h = await start();
    toolResult(h, card({ steps: [{ name: 'commit', status: 'pending' }] }));
    assert.doesNotMatch(h.root.innerHTML, /class="tc"|class="waves"/);
  });

  test('N of M done counts the top-level steps only', async () => {
    const h = await start();
    toolResult(h, card({ steps: [{ name: 'plan', status: 'completed' }, waveStep] }));
    assert.match(h.root.innerHTML, /<span class="n">1<\/span> of 2 done/);
    assert.match(h.root.innerHTML, /aria-valuemax="2" aria-valuenow="1"/);
    assert.equal(h.root.innerHTML.match(/<i class="seg /g).length, 2);
  });

  test('wave text is escaped', async () => {
    const h = await start();
    toolResult(h, card({ steps: [Object.assign({}, waveStep, { waves: [{ name: '<b>w</b>', status: 'x"y', tasksDone: 0, tasksTotal: 1 }] })] }));
    assert.match(h.root.innerHTML, /&lt;b&gt;w&lt;\/b&gt;/);
    assert.doesNotMatch(h.root.innerHTML, /<b>w/);
  });
});

// planCard returns a card of a plan run that is in its second review round.
function planCard(changes) {
  return Object.assign({
    kind: 'plan',
    runId: PLAN_ID,
    branch: 'feat/x',
    status: 'running',
    final: false,
    startedAt: '2026-12-12T09:15:00Z',
    completedAt: null,
    planFile: '2026-12-12-feat-x.md',
    steps: [
      { name: 'setup', status: 'completed', durationMs: 70000 },
      { name: 'explore', status: 'completed' },
      { name: 'draft', status: 'completed', durationMs: 185000 },
      {
        name: 'review',
        status: 'in_progress',
        rounds: [{ round: 1, status: 'Issues Found', found: 5, fixed: 5 }, { round: 2, status: 'in_progress' }],
      },
      { name: 'finalize', status: 'pending' },
    ],
    guardrails: { total: 66, error: 45, warning: 21 },
    findings: { found: 5, fixed: 5 },
    issues: {},
  }, changes);
}

// topicCard returns a card of a preplan topic with one section of each status.
function topicCard(changes) {
  return Object.assign({
    kind: 'preplan',
    topic: 'login code',
    topicFile: '2026-12-12-login-code.md',
    status: 'in progress',
    final: false,
    startedAt: '2026-12-12T09:02:00Z',
    sections: [
      { name: 'Goal', status: 'filled' },
      { name: 'Flows', status: 'next' },
      { name: 'Contracts', status: 'empty' },
      { name: 'Decisions', status: 'not read' },
    ],
    proposals: { pass: 2, kept: 1, dropped: 0 },
    openQuestions: 1,
  }, changes);
}

// researchCard returns a card of a research file.
function researchCard(changes) {
  return Object.assign({
    kind: 'research',
    topic: 'vector databases',
    researchFile: '2026-12-20-vector-databases.md',
    status: 'in progress',
    final: false,
    startedAt: '2026-12-20T13:57:00Z',
    subQuestions: { answered: 4, gap: 1, open: 0 },
    sources: 23,
    validation: 'not checked',
  }, changes);
}

// drawn returns a host that shows the card out.
async function drawn(out) {
  const h = await start();
  toolResult(h, out);
  return h;
}

// section returns the text of the card section with the given title.
function section(h, title) {
  const part = h.root.innerHTML.split('<div class="sec').find((s) => s.includes('<h2>' + title + '</h2>'));
  assert.ok(part, 'the card has the section ' + title);
  return part;
}

describe('labels of plan and topic cards', () => {
  const live = {};
  const snapshot = { snapshot: true };
  const final = { final: true };
  const rows = [
    // [card, status, state, label, class, footer, timers]
    [planCard, 'running', live, 'Running', 'running', 'Updates every 15 s', 1],
    [planCard, 'running', snapshot, 'Running', 'running', 'Snapshot — does not update', 0],
    [planCard, 'running', final, 'Not finished', 'stopped', 'End of run', 0],
    [planCard, 'completed', final, 'Plan ready', 'completed', 'End of run', 0],
    [planCard, 'stopped', final, 'Stopped by you', 'stopped', 'End of run', 0],
    [planCard, 'completed', live, 'Plan ready', 'completed', 'Updates stopped', 0],
    [planCard, 'stopped', snapshot, 'Stopped by you', 'stopped', 'Snapshot — does not update', 0],
    [topicCard, 'in progress', live, 'In progress', 'running', 'Updates every 15 s', 1],
    [topicCard, 'in progress', snapshot, 'In progress', 'running', 'Snapshot — does not update', 0],
    [topicCard, 'in progress', final, 'In progress', 'stopped', 'End of topic', 0],
    [topicCard, 'ready for plan', final, 'Ready for plan', 'completed', 'End of topic', 0],
    [topicCard, 'paused', final, 'Paused', 'stopped', 'Run preplan again to continue', 0],
    [topicCard, 'planned', final, 'Planned', 'planned', 'A plan uses this topic', 0],
    [topicCard, 'planned', live, 'Planned', 'planned', 'Updates stopped', 0],
    [topicCard, 'planned', snapshot, 'Planned', 'planned', 'Snapshot — does not update', 0],
    [topicCard, 'unknown', final, 'Unknown', 'unknown', 'End of topic', 0],
    [topicCard, 'unknown', snapshot, 'Unknown', 'unknown', 'Snapshot — does not update', 0],
    [topicCard, 'unknown', live, 'Unknown', 'unknown', 'Updates stopped', 0],
    [topicCard, 'ready for plan', live, 'Ready for plan', 'completed', 'Updates stopped', 0],
    [topicCard, 'paused', live, 'Paused', 'stopped', 'Updates stopped', 0],
    [topicCard, 'paused', snapshot, 'Paused', 'stopped', 'Snapshot — does not update', 0],
  ];
  for (const [make, status, state, label, cls, footer, timers] of rows) {
    const name = `${make().kind}, ${status}, ${Object.keys(state)[0] || 'live'}`;
    test(`${name}: ${label}, ${footer}`, async () => {
      const h = await drawn(make(Object.assign({ status }, state)));
      assert.ok(h.root.innerHTML.includes(`<span class="status ${cls}">${label}</span>`));
      assert.ok(h.root.innerHTML.includes(`<span class="hint">${footer}</span>`));
      assert.equal(h.root.className, 'st-' + cls);
      assert.equal(h.timers.size, timers);
      assert.ok(!h.root.innerHTML.includes(STOPPED), 'the ship text is not for this kind');
    });
  }

  test('ship and execute keep the label and the footer of a run', async () => {
    for (const kind of ['ship', 'execute']) {
      const h = await drawn(card({ kind, status: 'completed', final: true }));
      assert.match(h.root.innerHTML, /class="status completed">Completed</);
      assert.match(h.root.innerHTML, /<span class="hint">End of run</);
    }
  });
});

describe('labels of research cards', () => {
  const live = {};
  const snapshot = { snapshot: true };
  const final = { final: true };
  const end = 'End of research';
  const rows = [
    // [status, state, footer, timers, label, class]
    ...[['in progress', 'In progress', 'running'], ['polishing', 'Polishing', 'running']].flatMap(([status, label, cls]) => [
      [status, live, 'Updates every 15 s', 1, label, cls],
      [status, snapshot, 'Snapshot — does not update', 0, label, cls],
      [status, final, end, 0, label, cls],
    ]),
    ...[['complete', 'Complete', 'completed', end], ['partial', 'Partial', 'stopped', end], ['paused', 'Paused', 'stopped', 'Run research again to continue'], ['unknown', 'Unknown', 'unknown', end]]
      .flatMap(([status, label, cls, finalFooter]) => [
        [status, live, 'Updates stopped', 0, label, cls],
        [status, snapshot, 'Snapshot — does not update', 0, label, cls],
        [status, final, finalFooter, 0, label, cls],
      ]),
  ];
  for (const [status, state, footer, timers, label, cls] of rows) {
    test(`research, ${status}, ${Object.keys(state)[0] || 'live'}: ${label}, ${footer}`, async () => {
      const h = await drawn(researchCard(Object.assign({ status }, state)));
      assert.ok(h.root.innerHTML.includes(`<span class="status ${cls}">${label}</span>`));
      assert.ok(h.root.innerHTML.includes(`<span class="hint">${footer}</span>`));
      assert.equal(h.root.className, 'st-' + cls);
      assert.equal(h.timers.size, timers);
      assert.ok(!h.root.innerHTML.includes(STOPPED), 'the ship text is not for this kind');
    });
  }

  test('a live research stops to poll when its status changes', async () => {
    const h = await drawn(researchCard());
    h.fireTimer();
    await reply(h, { result: result(researchCard({ status: 'complete' })) });
    assert.match(h.root.innerHTML, /Complete/);
    assert.equal(h.timers.size, 0);
  });

  test('a research result with no topic is a card error', async () => {
    const h = await drawn(researchCard({ topic: undefined, runId: RUN_ID }));
    assert.match(h.root.innerHTML, /^<p class="note">Card error: /);
  });
});

describe('research card body', () => {
  test('name, meta, counts, sources and validation', async () => {
    const out = (await drawn(researchCard())).root.innerHTML;
    assert.ok(out.includes('<span class="run" title="vector databases">vector databases</span>'));
    assert.ok(out.includes('<span>Started: 2026-12-20 13:57</span>'));
    assert.ok(out.includes('<span>File: 2026-12-20-vector-databases.md</span>'));
    assert.ok(!out.includes('Resume:'));
    const h = await drawn(researchCard());
    assert.match(section(h, 'Sub-questions'), /answered 4.*gap 1.*open 0/);
    assert.match(section(h, 'Sources'), /<span class="chip">23<\/span>/);
    assert.match(section(h, 'Validation'), /not checked/);
  });

  test('a paused file shows the resume command as plain text', async () => {
    const out = (await drawn(researchCard({ status: 'paused', resume: '/sdlc:research --topic "vector databases"' }))).root.innerHTML;
    assert.ok(out.includes('<span>Resume: /sdlc:research --topic &quot;vector databases&quot;</span>'));
    assert.ok(!out.includes('<a '));
  });

  test('a research with no new field renders the markers', async () => {
    const h = await drawn(researchCard({ startedAt: undefined, subQuestions: undefined, sources: undefined, validation: undefined }));
    assert.ok(h.root.innerHTML.includes('<span>Started: Not read.</span>'));
    assert.match(section(h, 'Sub-questions'), /Not read\./);
    assert.match(section(h, 'Sources'), /Not read\./);
    assert.match(section(h, 'Validation'), /Not recorded\./);
  });

  test('the research text is escaped', async () => {
    const out = (await drawn(researchCard({ topic: '<b>x</b>', validation: '<i>y</i>' }))).root.innerHTML;
    assert.ok(!out.includes('<b>x</b>') && !out.includes('<i>y</i>'));
    assert.ok(out.includes('&lt;b&gt;x&lt;/b&gt;') && out.includes('&lt;i&gt;y&lt;/i&gt;'));
  });
});

describe('refresh of plan and topic cards', () => {
  const cases = [
    ['topic', topicCard, { topic: 'login code' }],
    ['research', researchCard, { research: 'vector databases' }],
    ['plan run', planCard, { runId: PLAN_ID }],
  ];
  for (const [name, make, subject] of cases) {
    test(`${name}: the timer sends the subject and polls again`, async () => {
      const h = await drawn(make());
      assert.deepEqual([...h.timers.values()].map((t) => t.ms), [15000]);
      h.fireTimer();
      assert.deepEqual(h.calls()[0].params, { name: 'dashboard_card', arguments: subject });
      await reply(h, { result: result(make()) });
      assert.equal(h.timers.size, 1);
    });

    test(`${name}: Refresh sends the subject with snapshot or final`, async () => {
      for (const state of [{}, { snapshot: true }, { final: true }]) {
        const h = await drawn(make(state));
        h.click('refresh');
        assert.deepEqual(h.calls()[0].params.arguments, Object.assign({}, subject, state));
      }
    });
  }

  test('a live topic stops to poll when its status changes', async () => {
    const h = await drawn(topicCard());
    h.fireTimer();
    await reply(h, { result: result(topicCard({ status: 'ready for plan' })) });
    assert.match(h.root.innerHTML, /Ready for plan/);
    assert.equal(h.timers.size, 0);
  });

  test('a topic result with no topic is a card error', async () => {
    const h = await drawn(topicCard({ topic: undefined, runId: RUN_ID }));
    assert.match(h.root.innerHTML, /^<p class="note">Card error: /);
  });
});

describe('plan card body', () => {
  test('name, meta, step texts and round rows', async () => {
    const out = (await drawn(planCard())).root.innerHTML;
    assert.ok(out.includes(`<span class="run" title="${PLAN_ID}">${PLAN_ID}</span>`));
    assert.ok(out.includes('<div class="meta"><span>Branch: feat/x</span><span>Plan: 2026-12-12-feat-x.md</span></div>'));
    assert.match(out, /<h2>Steps<\/h2><span class="count"><span class="n">3<\/span> of 5 done/);
    assert.match(out, /<span class="nm">setup<\/span> <span class="st val">1m 10s</);
    assert.match(out, /<span class="nm">explore<\/span> <span class="st val">completed</, 'no time is stored');
    assert.match(out, /<span class="nm">draft<\/span> <span class="st val">3m 05s</);
    assert.match(out, /<span class="nm">review<\/span> <span class="st val">in progress<\/span><ol class="waves">/);
    assert.match(out, /<span class="nm">finalize<\/span> <span class="st val">pending</);
    assert.match(out, /<li class="card-round completed"><span class="nm">round 1<\/span> <span class="st val">5 findings, 5 fixed</);
    assert.match(out, /<li class="card-round in_progress"><span class="nm">round 2<\/span> <span class="st val">in progress</);
    assert.equal(out.match(/class="waves"/g).length, 1, 'only the review step has sub rows');
  });

  test('a failed step says stopped here and an approved round says approved', async () => {
    const h = await drawn(planCard({
      status: 'stopped',
      final: true,
      steps: [{ name: 'review', status: 'failed', rounds: [{ round: 1, status: 'Approved', found: 0, fixed: 0 }] }],
    }));
    assert.match(h.root.innerHTML, /<span class="nm">review<\/span> <span class="st val">stopped here</);
    assert.match(h.root.innerHTML, /<span class="nm">round 1<\/span> <span class="st val">approved</);
  });

  test('rule and finding chips, with 0 as a real value', async () => {
    const h = await drawn(planCard({ findings: { found: 5, fixed: 0 } }));
    assert.match(section(h, 'Guardrails'), /<span class="chip">45 error rules<\/span><span class="chip">21 warning rules<\/span>/);
    assert.match(section(h, 'Findings'), /<span class="chip">found 5<\/span><span class="chip">fixed 0<\/span>/);
  });

  test('the head has the run time and the card has no issues block and no thread chip', async () => {
    const h = await drawn(planCard({ status: 'completed', final: true, completedAt: '2026-12-12T09:32:32Z', t3ThreadId: 'thread-a' }));
    assert.match(h.root.innerHTML, /title="Run time">.*?17m 32s<\/span>/);
    assert.doesNotMatch(h.root.innerHTML, /Issues<|T3 thread/);
  });

  test('absent optional fields show the marker text', async () => {
    const h = await drawn(planCard({
      planFile: undefined,
      guardrails: undefined,
      findings: undefined,
      steps: [{ name: 'review', status: 'in_progress' }, { name: 'draft', status: 'completed' }],
    }));
    const out = h.root.innerHTML;
    assert.match(out, /<span>Plan: Not recorded\.<\/span>/);
    assert.match(section(h, 'Guardrails'), /<p class="empty">Not recorded\.<\/p>/);
    assert.match(section(h, 'Findings'), /<p class="empty">No review round yet\.<\/p>/);
    assert.doesNotMatch(out, /undefined|NaN|class="chips"|class="waves"/);
  });

  test('a round with no counts shows its status', async () => {
    const rounds = [{ round: 1, status: 'Issues Found' }, { round: 2, status: 'Issues Found', found: 3 }];
    const h = await drawn(planCard({ steps: [{ name: 'review', status: 'in_progress', rounds }] }));
    assert.match(h.root.innerHTML, /round 1<\/span> <span class="st val">issues found</);
    assert.match(h.root.innerHTML, /round 2<\/span> <span class="st val">3 findings</);
    assert.doesNotMatch(h.root.innerHTML, /undefined/);
  });
});

describe('topic card body', () => {
  test('name, meta and section rows', async () => {
    const out = (await drawn(topicCard())).root.innerHTML;
    assert.ok(out.includes('<span class="run" title="login code">login code</span>'));
    assert.ok(out.includes('<div class="meta"><span>Started: 2026-12-12 09:02</span><span>File: 2026-12-12-login-code.md</span></div>'));
    assert.match(out, /<h2>Sections<\/h2><span class="count"><span class="n">1<\/span> of 4 filled/);
    for (const [name, text, cls] of [
      ['Goal', 'filled', 'completed'],
      ['Flows', 'next', 'in_progress'],
      ['Contracts', 'empty', 'pending'],
      ['Decisions', 'not read', 'pending'],
    ]) {
      assert.match(out, new RegExp(`<li class="${cls}"><svg[^>]*>(?:(?!</li>).)*<span class="nm">${name}</span> <span class="st val">${text}</span></li>`));
    }
    assert.doesNotMatch(out, /class="dur"|Issues<|T3 thread|class="waves"/);
  });

  test('proposal and question chips', async () => {
    const h = await drawn(topicCard());
    assert.match(section(h, 'Proposals'), /<span class="chip">pass 2<\/span><span class="chip">kept with warning 1<\/span><span class="chip">dropped 0<\/span>/);
    assert.match(section(h, 'Open questions'), /<span class="chip">1 open<\/span>/);
    assert.match(section(await drawn(topicCard({ openQuestions: 0 })), 'Open questions'), /<span class="chip">none<\/span>/);
  });

  test('absent optional fields show the marker text', async () => {
    const h = await drawn(topicCard({ startedAt: undefined, proposals: undefined, openQuestions: undefined }));
    assert.match(h.root.innerHTML, /<span>Started: Not read\.<\/span>/);
    assert.match(section(h, 'Proposals'), /<p class="empty">Not read\.<\/p>/);
    assert.match(section(h, 'Open questions'), /<p class="empty">Not read\.<\/p>/);
    assert.doesNotMatch(h.root.innerHTML, /undefined|class="chips"/);
  });

  test('a topic with no new field renders as before', async () => {
    const out = (await drawn(topicCard())).root.innerHTML;
    assert.ok(out.includes('<div class="meta"><span>Started: 2026-12-12 09:02</span><span>File: 2026-12-12-login-code.md</span></div>'));
    assert.match(out, /<h2>Sections<\/h2><span class="count"><span class="n">1<\/span> of 4 filled/);
    assert.match(out, /<span class="nm">Goal<\/span> <span class="st val">filled<\/span>/);
    assert.doesNotMatch(out, /Plan:|Working notes|class="notes"/);
  });

  test('a plan file shows as a plain text meta entry, not a link', async () => {
    const out = (await drawn(topicCard({ planFile: '/Users/me/.claude/plans/2026-12-20-login.md' }))).root.innerHTML;
    assert.ok(out.includes('<span>File: 2026-12-12-login-code.md</span><span>Plan: /Users/me/.claude/plans/2026-12-20-login.md</span></div>'));
    assert.doesNotMatch(out, /<a |href=/);
  });

  test('each working note is one row with its tag', async () => {
    const h = await drawn(topicCard({
      workingNotes: [{ tag: 'idea', text: 'login with a code' }, { tag: 'draft', text: '#1 send the code by mail' }],
    }));
    const part = section(h, 'Working notes');
    assert.ok(part.includes('<li><span class="tag">idea</span><span class="txt">login with a code</span></li>'));
    assert.ok(part.includes('<li><span class="tag">draft</span><span class="txt">#1 send the code by mail</span></li>'));
    assert.equal(part.match(/<li/g).length, 2);
    assert.doesNotMatch(part, /more/);
  });

  test('workingNotesLeft above 0 adds a +N more row', async () => {
    const h = await drawn(topicCard({ workingNotes: [{ tag: 'note', text: 'a' }], workingNotesLeft: 3 }));
    assert.ok(section(h, 'Working notes').includes('<li class="more">+3 more</li>'));
    const none = await drawn(topicCard({ workingNotes: [{ tag: 'note', text: 'a' }], workingNotesLeft: 0 }));
    assert.ok(section(none, 'Working notes').includes('<li><span class="tag">note</span><span class="txt">a</span></li>'));
    assert.doesNotMatch(none.root.innerHTML, /more</);
  });
});

describe('escaping of plan and topic text', () => {
  const BAD = '<img onerror=1>';
  const SAFE = '&lt;img onerror=1&gt;';
  const cases = [
    ['topic name', topicCard({ topic: BAD }), `title="${SAFE}">${SAFE}</span>`],
    ['topic file', topicCard({ topicFile: BAD }), `File: ${SAFE}<`],
    ['section name', topicCard({ sections: [{ name: BAD, status: 'filled' }] }), `<span class="nm">${SAFE}<`],
    ['topic plan file', topicCard({ planFile: BAD }), `Plan: ${SAFE}<`],
    ['note tag', topicCard({ workingNotes: [{ tag: BAD, text: 'x' }] }), `<span class="tag">${SAFE}<`],
    ['note text', topicCard({ workingNotes: [{ tag: 'idea', text: BAD }] }), `<span class="txt">${SAFE}<`],
    ['plan file', planCard({ planFile: BAD }), `Plan: ${SAFE}<`],
    ['round status', planCard({ steps: [{ name: 'review', status: 'in_progress', rounds: [{ round: 1, status: BAD }] }] }), `<span class="st val">${SAFE}<`],
  ];
  for (const [name, out, want] of cases) {
    test(name, async () => {
      const h = await drawn(out);
      assert.ok(h.root.innerHTML.includes(want));
      assert.doesNotMatch(h.root.innerHTML, /<img/);
    });
  }
});

describe('row overflow', () => {
  test('the sub rows keep their width inside the card', () => {
    const html = fs.readFileSync(HTML, 'utf8');
    assert.ok(html.includes('.steps .waves { flex: 0 0 calc(100% - 24px); list-style: none; margin: 0 0 0 24px; padding: 0; }'));
    assert.ok(html.includes('.steps .waves li { min-height: 20px; padding: 2px 0 2px 8px; }'));
  });

  test('a narrow card keeps the step times, round results and section states', () => {
    const html = fs.readFileSync(HTML, 'utf8');
    assert.match(html, /@media \(max-width: 400px\) \{[\s\S]*?\.st:not\(\.val\) \{ position: absolute;/);
  });
});

describe('view limits', () => {
  test('the view is under 65536 bytes and has no src=, fetch( or XMLHttpRequest', () => {
    const html = fs.readFileSync(HTML, 'utf8');
    assert.ok(Buffer.byteLength(html) < 65536);
    assert.doesNotMatch(html, /src=|fetch\(|XMLHttpRequest/);
  });
});
