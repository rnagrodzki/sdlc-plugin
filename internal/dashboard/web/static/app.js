/**
 * DOM glue for the sdlc dashboard page. Every decision (status text,
 * sorting, glyphs, stop request, tab and filter state) is a call into
 * window.sdlcView (view.js). Snapshot text goes into the page through
 * textContent only, never innerHTML.
 */
'use strict';

// Event wiring and page state only. The DOM builders, the tab title, and the
// elapsed-time refresh are in render.js (window.sdlcRender). A DOM builder and
// tickElapsed take the document as their first argument; scopedTitle takes
// view first and reads no document.
var view = window.sdlcView;
var draw = window.sdlcRender;

var TAB_KEYS = ['ArrowLeft', 'ArrowRight', 'Home', 'End'];

// The tab title as served. A waiting count goes in front of it.
var BASE_TITLE = document.title;

// How often the elapsed time of each wait banner refreshes, in ms.
var ELAPSED_TICK_MS = 1000;

// State kept across render(). collapsed and selected hold the user's
// choice only; a pipeline with no entry follows the view.js default.
var ui = {
  tab: view.loadTab(storage()),
  scope: view.loadRepoFilter(storage()),
  collapsed: Object.create(null), // pipelineKey -> bool
  // sectionKey -> true when the user closed that tile, false when the user
  // opened it. A tile with no entry follows its default: step and issues
  // tiles open, the session tile closed.
  closed: Object.create(null),
  selected: Object.create(null), // pipelineKey -> station index
  focusKey: null,
  scrollTop: 0,
  lastSnapshot: null,
  source: null,
  stopped: false, // true after the stop request succeeded; the page opens no new stream
  panelSig: Object.create(null), // panel name -> signature of its last draw
  hash: null, // a pipeline hash that waits for the first snapshot, or for its block to be drawn
  // The T3 thread id of the Pipelines tab filter, or null. It comes from the
  // hash only ('#pipelines?thread=<id>') and is never saved in localStorage.
  thread: null,
  // The detail key of the open detail viewer, or null. The viewer reads its
  // item again from each snapshot, so it never holds a row element.
  detail: null,
  detailSig: '', // JSON of the item the viewer shows, so an equal item rebuilds nothing
  detailSeq: 0, // grows on each open, close, read and save; a late answer of an older request is dropped
  detailRepo: '', // the root of the repo of the open item, '' when the row names none
  detailRow: null, // the detail key of the row that opened the viewer; a repeat keeps it
  detailParts: null, // { meta, repeats }: the parts around the editor of the open item
  edit: null, // the state of the item editor (view.editNext), or null
  editor: null, // the nodes of the item editor (draw.itemEditor), or null
  editWarned: false, // true after the viewer warned about a text that is not saved
  // The detail loads of finished runs and of sessions, by detail key (runKey,
  // sessionKey). Each value is a view.detailEntry result or {state: 'loading'}.
  runDetail: new Map(), // root|id|updatedAt -> entry
  sessionDetail: new Map(), // root|id|lastSeen -> entry
};
// The filter and sort state of the tabs: historyOutcome, historySort, and more.
// render() never resets it, so a data refresh keeps the choice.
Object.assign(ui, view.defaultUi());

// The title of the detail viewer when its item is not in the snapshot any more.
var GONE_TEXT = 'This item is no longer open.';

// The questions of the confirm dialog, by the steps of view.confirmSteps.
var CONFIRM_PROMPT = {
  archive: function (runId) {
    return 'Archive run ' + runId + '?';
  },
  stalled: function () {
    return 'The run stalled. Archive removes its resume point.';
  },
  clear: function () {
    return 'Clear cache files?';
  },
};

// The confirm flow that is on screen, or null:
// { prompts, step, label, run, busy, returnKey }.
var confirmFlow = null;

// The text of the confirm dialog when flow.run() throws.
var CONFIRM_FAILED_TEXT = 'The request could not be sent. Close this dialog and try again.';

// Blocks of the last render: { key, repo, pipeline, node }, in feed order.
var blocks = [];

var stage = document.querySelector('.stage');
var tabs = {
  pipelines: { tab: byId('tab-pipelines'), panel: byId('panel-pipelines'), count: byId('n-pipelines') },
  activity: { tab: byId('tab-activity'), panel: byId('panel-activity'), count: byId('n-activity') },
  history: { tab: byId('tab-history'), panel: byId('panel-history'), count: byId('n-history') },
  preplans: { tab: byId('tab-preplans'), panel: byId('panel-preplans'), count: byId('n-preplans') },
  research: { tab: byId('tab-research'), panel: byId('panel-research'), count: byId('n-research') },
  // The Stats tab has no count. The count loop skips it.
  stats: { tab: byId('tab-stats'), panel: byId('panel-stats'), count: null },
  // The count of the Setup tab is the number of unsaved changes. setup.js writes it.
  setup: { tab: byId('tab-setup'), panel: byId('panel-setup'), count: byId('n-setup') },
};

// The Setup tab: the form state, its DOM, and its requests are in setup.js.
var setup = window.sdlcSetup;

function storage() {
  // window.localStorage can throw (file://, blocked storage). view.js
  // treats a storage that throws as empty.
  try {
    return window.localStorage;
  } catch (e) {
    return null;
  }
}

function byId(id) {
  return document.getElementById(id);
}

function replaceChildren(parent, nodes) {
  parent.replaceChildren.apply(parent, nodes);
}

// One line of text for a panel tab that has no drawing yet (the Stats tab).
function placeholderLine() {
  var line = document.createElement('p');
  line.className = 'generic-line';
  line.textContent = 'No stats yet';
  return line;
}

function reducedMotion() {
  return !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
}

function setConnection(state) {
  byId('conn').setAttribute('data-state', state);
  byId('conn-text').textContent = view.connectionText(state);
}

// Opens the event stream. The light shows connecting until the stream opens
// or sends its first snapshot.
function connect() {
  setConnection('connecting');
  ui.source = new EventSource('/api/events');
  ui.source.addEventListener('open', function () {
    setConnection('open');
  });
  ui.source.addEventListener('error', function () {
    setConnection('error');
  });
  ui.source.addEventListener('snapshot', function (event) {
    setConnection('snapshot');
    render(JSON.parse(event.data), 'frame');
  });
}

// onVisibility closes the stream while the page is hidden and opens it
// when the page is visible again.
function onVisibility() {
  var action = view.visibilityAction(document.hidden, !!ui.source, !!ui.stopped);
  if (action === 'close') {
    ui.source.close();
    ui.source = null;
    setConnection('paused');
  } else if (action === 'open') {
    connect();
  }
}

// --- Scroll and focus kept across a rebuild ----------------------------------

function saveScroll() {
  ui.scrollTop = stage.scrollTop;
}

function restoreScroll() {
  stage.scrollTop = ui.scrollTop;
}

// A key that names the same control in the next rebuild, or null.
function focusKeyOf(node) {
  if (!node || !node.closest) return null;
  var block = node.closest('[data-key]');
  var prefix = block ? block.getAttribute('data-key') + '\n' : '';
  if (node.hasAttribute('data-root')) return 'chip\n' + node.getAttribute('data-root');
  // A row that opens the detail viewer, and an Archive button, are rebuilt on each snapshot too.
  if (node.hasAttribute('data-detail')) return 'detail\n' + node.getAttribute('data-detail');
  if (node.hasAttribute('data-archive')) {
    return 'archive\n' + node.getAttribute('data-repo') + '\n' + node.getAttribute('data-archive');
  }
  // A Dismiss button of a lone-wait card is rebuilt on each snapshot too.
  if (node.hasAttribute('data-wait-dismiss')) {
    return 'wait-dismiss\n' + node.getAttribute('data-repo') + '\n' + node.getAttribute('data-wait-dismiss');
  }
  if (node.hasAttribute('data-hist-outcome')) return 'hist-outcome\n' + node.getAttribute('data-hist-outcome');
  if (node.hasAttribute('data-hist-sort')) return 'hist-sort\n' + node.getAttribute('data-hist-sort');
  if (node.hasAttribute('data-act-priority')) return 'act-priority\n' + node.getAttribute('data-act-priority');
  if (node.hasAttribute('data-act-severity')) return 'act-severity\n' + node.getAttribute('data-act-severity');
  if (node.hasAttribute('data-item-pick')) return 'item-pick\n' + node.getAttribute('data-item-pick');
  if (node.hasAttribute('data-item-pick-all')) return 'item-pick-all\n' + node.getAttribute('data-item-pick-all');
  if (node.hasAttribute('data-item-delete')) return 'item-delete\n' + node.getAttribute('data-item-delete');
  if (node.hasAttribute('data-pp-status')) return 'pp-status\n' + node.getAttribute('data-pp-status');
  if (node.hasAttribute('data-pp-sort')) return 'pp-sort\n' + node.getAttribute('data-pp-sort');
  if (node.hasAttribute('data-q-pipe')) {
    return 'q\n' + node.getAttribute('data-q-pipe') + '\n' + (node.getAttribute('data-q-dim') || '') + '\n' + (node.getAttribute('data-q-src') || '');
  }
  if (node.hasAttribute('data-hist-pick')) return 'hist-pick\n' + node.getAttribute('data-hist-pick');
  if (node.hasAttribute('data-hist-pick-all')) return 'hist-pick-all';
  if (node.hasAttribute('data-hist-delete')) return 'hist-delete';
  if (node.hasAttribute('data-pp-set')) return 'pp-set\n' + node.getAttribute('data-repo') + '\n' + node.getAttribute('data-pp-set');
  if (node.hasAttribute('data-rs-set')) return 'rs-set\n' + node.getAttribute('data-repo') + '\n' + node.getAttribute('data-rs-set');
  if (node.hasAttribute('data-kind')) {
    // Two items can have the same label, so the id of an item goes first.
    return 'delete\n' + node.getAttribute('data-kind') + '\n' + node.getAttribute('data-repo') + '\n' +
      (node.getAttribute('data-id') || node.getAttribute('data-label'));
  }
  if (node.hasAttribute('data-station')) return prefix + 'station\n' + node.getAttribute('data-station');
  if (node.classList.contains('fold-btn')) return prefix + 'fold';
  var tile = node.closest('[data-section]');
  if (tile && block) return prefix + 'tile\n' + tile.getAttribute('data-section');
  return null;
}

function saveFocus() {
  ui.focusKey = focusKeyOf(document.activeElement);
}

function restoreFocus() {
  if (!ui.focusKey) return;
  var active = document.activeElement;
  if (active && active !== document.body && document.contains(active)) return;
  var candidates = document.querySelectorAll(
    '[data-root], [data-station], .fold-btn, [data-section] > summary, [data-detail], [data-archive], ' +
      '[data-wait-dismiss], [data-hist-outcome], [data-hist-sort], [data-act-priority], [data-act-severity], [data-item-pick], [data-item-pick-all], [data-item-delete], [data-pp-status], [data-pp-sort], [data-pp-set], [data-rs-set], [data-q-pipe], [data-hist-pick], [data-hist-pick-all], [data-hist-delete], [data-kind]'
  );
  for (var i = 0; i < candidates.length; i++) {
    if (focusKeyOf(candidates[i]) === ui.focusKey) {
      candidates[i].focus({ preventScroll: true });
      return;
    }
  }
}

// --- Render -------------------------------------------------------------------

// The saved scope without roots the snapshot no longer has, so a stale root
// cannot hide every repo while no chip shows as pressed.
function activeScope(repos) {
  var scope = new Set();
  repos.forEach(function (repo) {
    if (ui.scope.has(repo.root)) scope.add(repo.root);
  });
  return scope;
}

function isCollapsed(key, pipeline) {
  return key in ui.collapsed ? ui.collapsed[key] : view.defaultCollapsed(pipeline);
}

function selectedIndex(key, pipeline) {
  var steps = pipeline.steps || [];
  var index = ui.selected[key];
  return typeof index === 'number' && index < steps.length ? index : view.defaultStationIndex(steps);
}

// The IANA time zone of the browser; undefined lets Intl use the local zone.
function timeZone() {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone;
  } catch (e) {
    return undefined;
  }
}

// Sets the tab title: "(N) " in front of the base title when N pipelines of
// the repos in scope wait for a person.
function syncTitle(repos, scope) {
  document.title = draw.scopedTitle(view, BASE_TITLE, repos, scope);
}

// Rewrites the elapsed time of every wait banner from its data-asked value.
// A banner with an unreadable time keeps its text.
function tickElapsed() {
  draw.tickElapsed(document, view, Date.now());
}

// The review dimension cards sit in columns of near equal height. The
// observer fires when a grid first has a width (its tile opens) and when the
// width changes, and the packing needs the real card heights.
var dimObserver =
  typeof ResizeObserver === 'function'
    ? new ResizeObserver(function (entries) {
        entries.forEach(function (entry) {
          draw.packDimensionGrid(entry.target, view);
        });
      })
    : null;

function watchDimensionGrids() {
  if (!dimObserver) return;
  dimObserver.disconnect();
  Array.prototype.forEach.call(byId('feed').querySelectorAll('.dim-grid'), function (grid) {
    dimObserver.observe(grid);
  });
}

function renderFeed(snapshot, repos, scope, now, tz) {
  var nodes = [];
  var waits = [];
  var pipelines = [];
  var owner = new Map();
  blocks = [];

  repos.forEach(function (repo) {
    if (!view.inScope(scope, repo.root)) return;
    // A lone wait has no pipeline block. Its card goes before every block.
    // A lone wait has no thread id, so a thread filter hides it.
    if (!ui.thread) {
      (repo.loneWaits || []).forEach(function (wait) {
        waits.push(draw.loneWaitCard(document, view, repo, wait, now));
      });
    }
    if (repo.error) nodes.push(draw.emptyState(document, 'repo-error', repo));
    (repo.warnings || []).forEach(function (w) {
      nodes.push(draw.emptyState(document, 'repo-warning', { name: repo.name, warning: w }));
    });
    (repo.pipelines || []).forEach(function (p) {
      if (!view.inThread(p, ui.thread)) return;
      pipelines.push(p);
      owner.set(p, repo);
    });
  });

  view.feedOrder(pipelines).forEach(function (p) {
    var repo = owner.get(p);
    var key = view.pipelineKey(repo, p);
    var node = draw.pipelineBlock(document, view, repo, p, {
      collapsed: isCollapsed(key, p),
      selected: selectedIndex(key, p),
      closed: ui.closed,
      now: now,
      tz: tz,
    });
    blocks.push({ key: key, repo: repo, pipeline: p, node: node });
    nodes.push(node);
  });

  if (blocks.length === 0 && waits.length === 0) {
    var empty = view.emptyText(snapshot);
    if (ui.thread) nodes.push(draw.emptyState(document, 'no-thread-run'));
    else nodes.push(empty ? draw.emptyState(document, 'no-pipelines', empty) : draw.emptyState(document, 'none-in-scope'));
  }
  replaceChildren(byId('feed'), waits.concat(nodes));
  watchDimensionGrids();
}

// Puts the queue filter of the user and the live flag into each review
// queue detail before the draw. When the review step has a queue, the
// received-review step loses its detail: the queue tile holds the fixes,
// and a step with no detail has no section, no tile and no section button.
function attachQueueState(snapshot) {
  ((snapshot && snapshot.repos) || []).forEach(function (repo) {
    (repo.pipelines || []).forEach(function (p) {
      var steps = p.steps || [];
      var review = steps.filter(function (s) { return s.name === 'review'; })[0];
      if (!review || !review.detail || !review.detail.reviewQueue) return;
      review.detail.queueFilter = (ui.queueFilter && ui.queueFilter[p.id]) || { dim: 'all', src: 'all' };
      review.detail.runLive = p.status === 'running' || p.status === 'stalled';
      var rr = steps.filter(function (s) { return s.name === 'received-review'; })[0];
      if (rr) { delete rr.detail; delete rr.detailKind; }
    });
  });
}

// The key of the detail load of a finished run: root|id|updatedAt. A run
// that changes on disk gets a new key, so its detail loads again.
function runKey(repo, run) {
  return repo.root + '|' + run.id + '|' + (run.updatedAt || '');
}

// The key of the detail load of a session: root|id|lastSeen.
function sessionKey(repo, session) {
  return repo.root + '|' + session.id + '|' + (session.lastSeen || '');
}

// Puts the loaded detail into the snapshot before the draw. A finished run
// with an ok entry is replaced by view.withRunDetail; any other finished run
// gets its entry (or undefined) as detailEntry, which the step tiles show as
// text. Sessions follow the same rule with view.withSessionDetail. The queue
// state and the detail viewer then read the merged run.
function mergeDetails(snapshot) {
  ((snapshot && snapshot.repos) || []).forEach(function (repo) {
    var pipelines = repo.pipelines || [];
    pipelines.forEach(function (run, i) {
      if (!run.detailDeferred) return;
      var entry = ui.runDetail.get(runKey(repo, run));
      if (entry && entry.state === 'ok') pipelines[i] = view.withRunDetail(run, entry.body);
      else run.detailEntry = entry;
    });
    var sessions = repo.sessions || [];
    sessions.forEach(function (session, i) {
      var entry = ui.sessionDetail.get(sessionKey(repo, session));
      if (entry && entry.state === 'ok') sessions[i] = view.withSessionDetail(session, entry.body);
      else session.detailEntry = entry;
    });
  });
}

// Stores entry under key and removes the older keys of the same root|id:
// the keys differ only after the last '|'.
function storeDetail(cache, key, entry) {
  var base = key.slice(0, key.lastIndexOf('|'));
  Array.from(cache.keys()).forEach(function (k) {
    if (k !== key && k.slice(0, k.lastIndexOf('|')) === base) cache.delete(k);
  });
  cache.set(key, entry);
}

// Sends one GET for key when view.detailAction says so. The entry is
// 'loading' until the answer comes. An answer whose loading entry was
// replaced (a newer key, or a drop) is not stored. A stored answer draws the
// page with reason click, because a frame draw can skip the panel.
function loadDetail(cache, key, url) {
  if (view.detailAction(cache.get(key)) !== 'fetch') return;
  var loading = { state: 'loading' };
  storeDetail(cache, key, loading);
  fetchJSON(url).then(function (result) {
    if (cache.get(key) !== loading) return;
    cache.set(key, view.detailEntry(result.status, result.body));
    if (ui.lastSnapshot) render(ui.lastSnapshot, 'click');
  });
}

// Starts the detail load of the finished run of block. A run without
// detailDeferred already has its detail, so it sends nothing.
function loadRunDetail(block) {
  if (block.pipeline.detailDeferred !== true) return;
  loadDetail(ui.runDetail, runKey(block.repo, block.pipeline), view.runDetailUrl(block.repo, block.pipeline));
}

// Starts the detail load of the session of block: the session that the
// session tile shows (view.pickSession).
function loadSessionDetail(block) {
  var session = view.pickSession(block.pipeline, block.repo.sessions);
  if (!session) return;
  loadDetail(ui.sessionDetail, sessionKey(block.repo, session), view.sessionDetailUrl(block.repo, session));
}

// Removes the entry of key from cache when view.dropOnClose says so (an
// error), so the next open of the part sends the GET again.
function dropDetail(cache, key) {
  if (view.dropOnClose(cache.get(key))) cache.delete(key);
}

// Runs when the session tile of block closes: drops a failed session load.
function dropSessionDetail(block) {
  var session = view.pickSession(block.pipeline, block.repo.sessions);
  if (session) dropDetail(ui.sessionDetail, sessionKey(block.repo, session));
}

// loadOpenDetails starts the detail load of each part that the user sees:
// each expanded block with detailDeferred, and each open session tile.
// A failed run starts expanded (view.defaultCollapsed), so the call at the
// end of render loads it. detailAction stops a second GET. The blocks of a
// hidden Pipelines tab load nothing.
function loadOpenDetails() {
  if (ui.tab !== 'pipelines') return;
  blocks.forEach(function (b) {
    if (b.node.classList.contains('collapsed')) return;
    if (b.pipeline.detailDeferred) loadRunDetail(b);
    var tile = tileOf(b.node, 'session');
    if (tile && tile.open) loadSessionDetail(b);
  });
}

// Draws one snapshot: the tab title, the header counts, the filter chips, the
// tab counts, and the active panel tab. reason is 'frame' for a snapshot
// event, 'select' for a panel tab select, and absent for a user action, which
// counts as 'click'. A 'frame' skips the active panel tab when its input did
// not change (view.panelsToDraw). The scroll and focus survive the rebuild.
function render(snapshot, reason) {
  mergeDetails(snapshot);
  attachQueueState(snapshot);
  ui.lastSnapshot = snapshot || { repos: [] };
  var repos = ui.lastSnapshot.repos || [];
  var scope = activeScope(repos);

  saveScroll();
  saveFocus();

  // A filter change calls render too, so the title follows the filter.
  syncTitle(repos, scope);
  // An item that is not shown any more leaves the selection, also while another tab is open.
  var shown = view.activityRows(repos, scope, ui);
  ui.itemPicked = view.prunePicked(ui.itemPicked, shown.deferred.concat(shown.learnings).map(function (row) {
    return row.key;
  }));
  replaceChildren(byId('totals'), draw.headerTotals(document, view, repos));
  replaceChildren(byId('filter-chips'), draw.filterChips(document, view, view.repoChips(repos), scope, ui.thread));

  var counts = view.scopedCounts(repos, scope);
  view.TAB_NAMES.forEach(function (name) {
    if (name !== 'setup' && name !== 'stats') tabs[name].count.textContent = String(counts[name]);
  });
  // The pipeline warning of the Setup tab follows each snapshot.
  setup.live(repos);

  var now = Date.now();
  var tz = timeZone();
  var sigs = view.panelSignatures(repos, scope, ui.thread);
  view.panelsToDraw(reason || 'click', ui.tab, sigs, ui.panelSig).forEach(function (name) {
    if (name === 'pipelines') renderFeed(ui.lastSnapshot, repos, scope, now, tz);
    if (name === 'preplans') replaceChildren(tabs.preplans.panel, [draw.preplanPanel(document, view, repos, scope, ui)]);
    if (name === 'activity') replaceChildren(tabs.activity.panel, [draw.activityPanel(document, view, repos, scope, ui)]);
    if (name === 'history') replaceChildren(tabs.history.panel, [draw.historyTable(document, view, repos, scope, now, tz, ui)]);
    if (name === 'setup') setup.draw(tabs.setup.panel, repos, scope);
    if (name === 'research') replaceChildren(tabs.research.panel, [draw.researchPanel(document, view, repos, scope, ui)]);
    // A placeholder until the drawing of the Stats tab replaces it.
    if (name === 'stats') replaceChildren(tabs.stats.panel, [placeholderLine()]);
    ui.panelSig[name] = sigs[name];
  });
  syncToggleAll();

  restoreFocus();
  restoreScroll();
  refreshDetail();
  loadOpenDetails();

  if (ui.hash !== null) {
    var hash = ui.hash;
    ui.hash = null;
    applyHash(hash);
  }
}

// --- Tabs, filter, blocks, stations -------------------------------------------

function selectTab(name, focus) {
  if (!tabs[name]) return;
  var changed = name !== ui.tab;
  view.TAB_NAMES.forEach(function (t) {
    var on = t === name;
    tabs[t].tab.setAttribute('aria-selected', String(on));
    tabs[t].tab.setAttribute('tabindex', on ? '0' : '-1');
    tabs[t].panel.hidden = !on;
  });
  ui.tab = name;
  // The Setup tab edits one repo, so it has its own repo bar. The Stats tab shows every repo.
  document.querySelector('.filter-bar').hidden = name === 'setup' || name === 'stats';
  view.saveTab(storage(), name);
  // A snapshot event draws only the active panel tab, so the newly selected one draws now.
  if (changed && ui.lastSnapshot) render(ui.lastSnapshot, 'select');
  syncToggleAll();
  if (changed) stage.scrollTop = 0;
  if (focus) tabs[name].tab.focus();
}

// root '' is the All chip: it clears the scope. Any other root toggles.
function applyScope(root) {
  if (!root) {
    ui.scope.clear();
  } else if (ui.scope.has(root)) {
    ui.scope.delete(root);
  } else {
    ui.scope.add(root);
  }
  view.saveRepoFilter(storage(), ui.scope);
  ui.itemPicked = {}; // a change of the scope clears the selection of the Activity tab
  render(ui.lastSnapshot);
}

function blockOf(key) {
  for (var i = 0; i < blocks.length; i++) {
    if (blocks[i].key === key) return blocks[i];
  }
  return null;
}

function anyOpen() {
  return blocks.some(function (b) {
    return !b.node.classList.contains('collapsed');
  });
}

function syncToggleAll() {
  var button = byId('toggle-all');
  button.textContent = view.toggleAllLabel(anyOpen());
  button.hidden = ui.tab !== 'pipelines' || blocks.length === 0;
}

// Collapses or expands the block of key. An expand starts the detail loads of
// the parts it shows. A collapse drops a failed load of the run and of its
// session, so the next expand tries again.
function setCollapsed(key, collapsed) {
  var block = blockOf(key);
  if (!block) return;
  ui.collapsed[key] = collapsed;
  block.node.classList.toggle('collapsed', collapsed);
  block.node.querySelector('.fold-btn').setAttribute('aria-expanded', String(!collapsed));
  syncToggleAll();
  if (!collapsed) {
    loadOpenDetails();
  } else {
    dropDetail(ui.runDetail, runKey(block.repo, block.pipeline));
    dropSessionDetail(block);
  }
}

// The tile of a step: a node with data-section set to the step name inside
// the block's .step-detail.
function tileOf(node, name) {
  var tiles = node.querySelectorAll('.step-detail [data-section]');
  for (var i = 0; i < tiles.length; i++) {
    if (tiles[i].getAttribute('data-section') === name) return tiles[i];
  }
  return null;
}

// Marks station index and its tile. With reveal, it also expands the
// block, opens the tile, and scrolls the tile into view.
function selectStation(key, index, reveal) {
  var block = blockOf(key);
  if (!block) return;
  var steps = block.pipeline.steps || [];
  if (index < 0 || index >= steps.length) return;
  ui.selected[key] = index;

  var stations = block.node.querySelectorAll('.station');
  for (var i = 0; i < stations.length; i++) {
    stations[i].classList.toggle('selected', i === index);
  }
  var name = steps[index].name;
  var tiles = block.node.querySelectorAll('.step-detail [data-section]');
  for (var j = 0; j < tiles.length; j++) {
    tiles[j].classList.toggle('selected', tiles[j].getAttribute('data-section') === name);
  }

  if (!reveal) return;
  setCollapsed(key, false);
  var tile = tileOf(block.node, name);
  if (!tile) return;
  if (tile.tagName === 'DETAILS') tile.open = true;
  delete ui.closed[view.sectionKey(key, name)];
  tile.scrollIntoView({ block: 'nearest', behavior: reducedMotion() ? 'auto' : 'smooth' });
}

// '#activity', '#history', '#preplans', '#research', '#stats' and '#setup' pick a tab. '#<pipeline id>[/<n>]'
// scrolls to the first block with that id and selects station n. A '?thread=<id>'
// part sets the thread filter of the Pipelines tab; a hash with no such part clears it.
// A pipeline hash whose block is not drawn yet stays in ui.hash. render() applies it
// again after each draw, until the block exists.
function applyHash(hash) {
  var target = view.parseHash(hash, view.TAB_NAMES);
  if (!target) return;
  // A new hash replaces a pending one.
  ui.hash = null;
  var thread = target.thread || null;
  var threadChanged = thread !== ui.thread;
  ui.thread = thread;
  var tabName = target.tab || 'pipelines';
  var tabChanged = tabName !== ui.tab;
  if (!target.tab && !ui.lastSnapshot) {
    ui.hash = hash;
    return;
  }
  // blocks fills only when the Pipelines tab draws, so the tab is selected first.
  selectTab(tabName);
  // selectTab draws only when the tab changed.
  if (threadChanged && !tabChanged && ui.lastSnapshot) render(ui.lastSnapshot);
  if (target.tab) return;
  var block = null;
  for (var i = 0; i < blocks.length; i++) {
    if (blocks[i].pipeline.id === target.pipelineId) {
      block = blocks[i];
      break;
    }
  }
  if (!block) {
    ui.hash = hash;
    return;
  }
  block.node.scrollIntoView({ block: 'start', behavior: 'auto' });
  if (target.station !== null) selectStation(block.key, target.station, true);
}

// --- Stop flow ------------------------------------------------------------------

// The token the server put in the page. '' when the page has none.
function pageToken() {
  var meta = document.querySelector('meta[name="sdlc-token"]');
  return meta ? meta.getAttribute('content') : '';
}

function stopServer() {
  var request = view.stopRequest(pageToken());
  var status = request
    ? fetch(request.url, request.init).then(function (response) {
        return response.status;
      })
    : Promise.resolve(0);
  return status
    .catch(function () {
      return 0;
    })
    .then(function (code) {
      var result = view.stopResult(code);
      if (result === 'stopped') {
        if (ui.source) ui.source.close();
        ui.source = null;
        ui.stopped = true;
        byId('stop-btn').disabled = true;
      }
      setConnection(result);
    });
}

// --- Requests ---------------------------------------------------------------------

// Reads one response as { status, body }. A response with no JSON has a null
// body. A network error has status 0 and a null body.
function fetchJSON(url, init) {
  return fetch(url, init)
    .then(function (response) {
      return response.json().then(
        function (body) {
          return { status: response.status, body: body };
        },
        function () {
          return { status: response.status, body: null };
        }
      );
    })
    .catch(function () {
      return { status: 0, body: null };
    });
}

// Sends a request of view.archiveRequest, view.clearRequest, view.deleteRequest,
// view.preplanStatusRequest, view.historyDeleteRequest, or view.waitDismissRequest. A null request (the
// page has no token) gives the same result as a network error.
function post(request) {
  return request ? fetchJSON(request.url, request) : Promise.resolve({ status: 0, body: null });
}

// --- Detail viewer ----------------------------------------------------------------

// Fills the viewer. #detail-title is the one visible title, the focus target,
// and the name of the dialog, so the heading that detailBody builds is dropped
// before the body is mounted. The text of an item with an id is in its editor,
// between the metadata and the repeats. A null item shows GONE_TEXT and no body.
function showDetail(item) {
  byId('detail-title').textContent = item ? item.title : GONE_TEXT;
  if (!item) {
    replaceChildren(byId('detail-content'), []);
    return;
  }
  var body = draw.detailBody(document, item);
  var heading = body.querySelector('.detail-heading');
  if (heading) body.removeChild(heading);
  if (!item.id) {
    replaceChildren(byId('detail-content'), [body]);
    return;
  }
  ui.edit = view.editNext(null, { type: 'open', repo: item.repo, id: item.id });
  ui.editor = draw.itemEditor(document, view, ui.edit);
  wireEditor(ui.editor);
  var meta = document.createElement('div');
  var repeats = document.createElement('div');
  ui.detailParts = { meta: meta, repeats: repeats };
  replaceChildren(byId('detail-content'), [meta, ui.editor.node, repeats]);
  updateDetail(item);
}

// Shows the pairs of meta in the metadata part of the open item.
function setDetailMeta(meta) {
  var list = draw.detailBody(document, { meta: meta }).querySelector('.detail-meta');
  replaceChildren(ui.detailParts.meta, list ? [list] : []);
}

// Puts the title, the metadata and the repeats of item into the open viewer.
// The editor stays as it is, and the focus stays on the same repeat.
function updateDetail(item) {
  byId('detail-title').textContent = item.title;
  setDetailMeta(item.meta);
  var parts = ui.detailParts;
  var active = document.activeElement;
  var focusKey = active && parts.repeats.contains(active) ? active.getAttribute('data-repeat') : null;
  var list = draw.repeatList(document, item);
  replaceChildren(parts.repeats, list ? [list] : []);
  if (focusKey === null) return;
  parts.repeats.querySelectorAll('[data-repeat]').forEach(function (button) {
    if (button.getAttribute('data-repeat') === focusKey) button.focus({ preventScroll: true });
  });
}

// Moves the editor to its next state. A new state ends an earlier warning, so
// the next close of a changed text warns again.
function stepEdit(event) {
  var next = view.editNext(ui.edit, event);
  if (next !== ui.edit) ui.editWarned = event.type === 'warn';
  ui.edit = next;
  if (ui.editor) ui.editor.sync(ui.edit);
}

function wireEditor(editor) {
  editor.field.addEventListener('input', function () {
    stepEdit({ type: 'input', body: editor.field.value });
  });
  editor.menu.addEventListener('change', function () {
    stepEdit({ type: 'input', priority: editor.menu.value });
  });
  editor.save.addEventListener('click', saveEdit);
  editor.cancel.addEventListener('click', function () {
    stepEdit({ type: 'cancel' });
    focusEditor();
  });
  editor.reload.addEventListener('click', function () {
    openDetail(ui.detail, ui.detailRepo);
  });
}

// A control that became inactive or hidden loses the focus. Puts the focus on
// the text field, or on the title when the viewer shows no field. A control
// that is still active keeps the focus.
function focusEditor() {
  var active = document.activeElement;
  var lost = !active || active === document.body || active.disabled || active.getClientRects().length === 0;
  if (!lost) return;
  if (ui.editor && !ui.editor.field.hidden) ui.editor.field.focus({ preventScroll: true });
  else byId('detail-title').focus();
}

// The full text of an item is not in the snapshot. GET /api/item returns it.
// An answer is dropped when the viewer opened another item, closed, or started
// another request after this one.
function loadItem(item) {
  var seq = ++ui.detailSeq;
  var url = view.itemUrl(item.repo, item.id);
  fetchJSON(url).then(function (result) {
    if (seq !== ui.detailSeq) return;
    // The snapshot has only the id of a repeat.
    if (item.repeatOf && result.status === 200 && result.body && !view.editHolds(ui.edit)) {
      setDetailMeta(view.repeatMeta(item.repeatOf, result.body.fields || {}));
    }
    stepEdit({ type: 'read', status: result.status, body: result.body });
  });
}

// A click on Save: one POST. After a 409 it reads the item again, so the
// editor shows the new text of the file and keeps the text of the user.
function saveEdit() {
  if (!view.editCanSave(ui.edit)) return;
  var edit = ui.edit;
  var seq = ++ui.detailSeq;
  stepEdit({ type: 'save' });
  post(view.itemSaveRequest(pageToken(), edit))
    .then(function (result) {
      var event = { type: 'saved', status: result.status, body: result.body };
      if (result.status !== 409) return event;
      return fetchJSON(view.itemUrl(edit.repo, edit.id)).then(function (read) {
        event.read = read;
        return event;
      });
    })
    .then(function (event) {
      if (seq !== ui.detailSeq) return;
      stepEdit(event);
      focusEditor();
    });
}

// Reads the item of the open viewer again from the last snapshot. An item
// that did not change rebuilds nothing. A viewer that holds a text of the user
// (view.editHolds) stays as it is. The text field is never built again: the
// read of the item tells the editor when the file changed.
function refreshDetail(force) {
  if (ui.detail === null) return;
  if (!force && view.editHolds(ui.edit)) return;
  var item = view.detailItem(ui.lastSnapshot, ui.detail, ui.detailRepo);
  var sig = JSON.stringify(item);
  if (!force && sig === ui.detailSig) return;
  ui.detailSig = sig;
  if (ui.edit && !item) {
    // The snapshot lost the item. The read decides if its file is gone.
    loadItem(ui.edit);
    return;
  }
  if (ui.edit) updateDetail(item);
  else showDetail(item);
  if (item && (item.kind === 'learning' || item.kind === 'deferred')) loadItem(item);
}

// Opens the item of key in the viewer, or moves the open viewer to it. root is
// the repo of the item, '' for the first repo that holds the key.
function openDetail(key, root) {
  var dialog = byId('detail-dialog');
  ui.detail = key;
  ui.detailRepo = root;
  ui.detailSeq++;
  clearEdit();
  refreshDetail(true);
  if (!dialog.open) dialog.showModal();
  byId('detail-title').focus();
}

// Opens a repeat, or the root item, from the list of the open viewer.
function openRepeat(key) {
  if (leaveAllowed()) openDetail(key, ui.detailRepo);
}

function clearEdit() {
  ui.edit = null;
  ui.editor = null;
  ui.editWarned = false;
}

// False when the viewer holds a text that is not saved and the user had no
// warning yet. The viewer then shows the warning. The next try is allowed.
function leaveAllowed() {
  if (view.editCloseAllowed(ui.edit, ui.editWarned)) return true;
  stepEdit({ type: 'warn' });
  return false;
}

// Runs when the viewer closed, by Close or by Esc. The focus goes to the
// rebuilt row that opened the viewer, else to the Activity tab button.
function closeDetail() {
  var key = ui.detailRow || '';
  ui.detail = null;
  ui.detailRow = null;
  ui.detailSig = '';
  ui.detailSeq++;
  clearEdit();
  var row = key ? document.querySelector(view.closeFocusSelector(key)) : null;
  if (row) row.focus();
  if (!row || document.activeElement !== row) {
    document.querySelector(view.closeFocusSelector('')).focus();
  }
}

// --- Confirm dialog: archive and clear -------------------------------------------

// Sets the text of a node. A '\n' becomes a line break; every line goes in as a text node.
function setLines(node, text) {
  var nodes = [];
  text.split('\n').forEach(function (line, index) {
    if (index > 0) nodes.push(document.createElement('br'));
    nodes.push(document.createTextNode(line));
  });
  replaceChildren(node, nodes);
}

// Opens the confirm dialog with the first question of the flow. Each Confirm
// click moves to the next question. The last Confirm click calls flow.run(),
// which returns a promise of the text to show, or of null when the flow is
// done and the dialog closes.
//   flow = { prompts: [string], label: string, run: function(): Promise<string|null>,
//            returnKey?: string }
// returnKey is the focusKeyOf of the control that opened the dialog. A control
// that the next snapshot rebuilds cannot take the focus back from the browser,
// so the close handler finds the rebuilt control by this key.
function confirmAction(flow) {
  if (flow.prompts.length === 0) return;
  var ok = byId('confirm-ok');
  var cancel = byId('confirm-cancel');
  confirmFlow = {
    prompts: flow.prompts,
    step: 0,
    label: flow.label,
    run: flow.run,
    busy: false,
    returnKey: flow.returnKey || null,
  };
  ok.textContent = flow.label;
  ok.hidden = false;
  ok.disabled = false;
  cancel.textContent = 'Cancel';
  cancel.disabled = false;
  setLines(byId('confirm-text'), flow.prompts[0]);
  byId('confirm-dialog').showModal();
}

// A click on Confirm: the next question, or the request. The second click of a
// double click (event.detail > 1) is not a new answer: it must not confirm the
// stalled question that the first click just showed. Enter and Space give 0.
// The mouse press of that second click put the focus back on Confirm, so the
// focus goes to Cancel again.
function confirmStep(event) {
  if (event && event.detail > 1) {
    if (confirmFlow && !confirmFlow.busy) byId('confirm-cancel').focus();
    return;
  }
  var flow = confirmFlow;
  if (!flow || flow.busy) return;
  var ok = byId('confirm-ok');
  var cancel = byId('confirm-cancel');
  if (flow.step + 1 < flow.prompts.length) {
    flow.step++;
    setLines(byId('confirm-text'), flow.prompts[flow.step]);
    // The focus leaves Confirm, so a repeated Enter or Space cannot answer this question.
    cancel.focus();
    return;
  }
  flow.busy = true;
  ok.disabled = true;
  cancel.disabled = true;
  setLines(byId('confirm-text'), 'Working...');
  // The promise constructor turns a throw of run() into a rejection.
  new Promise(function (resolve) {
    resolve(flow.run());
  })
    .then(function (text) {
      flow.busy = false;
      if (confirmFlow !== flow) return;
      if (text === null) {
        // Done. The row of the run goes away with the next snapshot, so the
        // focus goes to the tab that is on screen.
        byId('confirm-dialog').close();
        tabs[ui.tab].tab.focus();
        return;
      }
      showConfirmResult(text);
    })
    .catch(function () {
      // run() failed. Clear the busy state, so Esc and Close work again.
      flow.busy = false;
      if (confirmFlow !== flow) return;
      showConfirmResult(CONFIRM_FAILED_TEXT);
    });
}

// Shows the end text of a flow. Only Close is left.
function showConfirmResult(text) {
  var ok = byId('confirm-ok');
  var cancel = byId('confirm-cancel');
  setLines(byId('confirm-text'), text);
  ok.hidden = true;
  ok.disabled = false;
  cancel.disabled = false;
  cancel.textContent = 'Close';
  cancel.focus();
}

// A click on an Archive button of a pipeline row. A stalled run asks a second
// question; only that second Confirm sends confirmStalled: true.
function archiveRun(button) {
  var runId = button.getAttribute('data-archive');
  var repo = button.getAttribute('data-repo');
  var steps = view.confirmSteps('archive', button.getAttribute('data-status'));
  var stalled = steps.indexOf('stalled') !== -1;
  confirmAction({
    prompts: steps.map(function (step) {
      return CONFIRM_PROMPT[step](runId);
    }),
    label: 'Archive',
    // The next snapshot rebuilds this button, so the dialog cannot return the focus to it.
    returnKey: focusKeyOf(button),
    run: function () {
      return post(view.archiveRequest(pageToken(), repo, runId, stalled)).then(function (result) {
        var outcome = view.archiveResultText(result.status, result.body);
        return outcome.ok ? null : outcome.text;
      });
    },
  });
}

// A click on the bin button of a preplan, deferred, or learning row. One
// question, then the request. On success the row goes away with the next
// snapshot; on an error the dialog shows the message and the suggestion.
function deleteItem(button) {
  var target = view.deleteKeyFromDataset(button.dataset);
  if (!target) return;
  if (target.kind === 'item') {
    var key = view.itemPickKey(target.repo, target.key.ids[0]);
    return deleteItems(button, shownItems('deferred').concat(shownItems('learnings')).filter(function (row) {
      return row.key === key;
    }));
  }
  confirmAction({
    prompts: [view.deletePrompt(target)],
    label: 'Delete',
    // The next snapshot rebuilds this button, so the dialog cannot return the focus to it.
    returnKey: focusKeyOf(button),
    run: function () {
      return post(view.deleteRequest(pageToken(), target.kind, target.repo, target.key)).then(function (result) {
        var outcome = view.deleteResultText(result.status, result.body);
        return outcome.ok ? null : outcome.text;
      });
    },
  });
}

// The rows that an item box of the Activity tab shows ('deferred' | 'learnings').
function shownItems(box) {
  var repos = (ui.lastSnapshot && ui.lastSnapshot.repos) || [];
  return view.activityRows(repos, activeScope(repos), ui)[box];
}

// Deletes the items of rows (entries of view.activityRows): one confirm
// question, then one POST for each repo, one after another (view.deleteItemsRun).
// On success the rows go away with the next snapshot. On a failure the dialog
// shows what was deleted and each error.
function deleteItems(button, rows) {
  if (rows.length === 0) return;
  var items = rows.map(function (row) {
    return { repo: row.repo.root, id: row.item.id, inGit: row.item.inGit };
  });
  confirmAction({
    prompts: [view.deleteItemsQuestion(items)],
    label: 'Delete',
    returnKey: focusKeyOf(button),
    run: function () {
      var token = pageToken();
      return view
        .deleteItemsRun(view.deleteBatches(items, view.DELETE_BATCH_MAX), function (batch) {
          return post(view.deleteRequest(token, 'item', batch.repo, { ids: batch.ids }));
        })
        .then(function (text) {
          // The select boxes clear at once, also when no file changed.
          ui.itemPicked = view.setPicked(ui.itemPicked, rows.map(function (row) { return row.key; }), false);
          render(ui.lastSnapshot);
          return text;
        });
    },
  });
}

// Shows the error of a write that asks no question, such as a status change.
// The dialog has the text and the Close button.
function showWriteError(text) {
  var dialog = byId('confirm-dialog');
  if (!dialog.open) dialog.showModal();
  showConfirmResult(text);
}

// A click on Dismiss in a lone-wait card. No question, one POST. On success the
// card goes away with the next snapshot. On an error the dialog shows the
// message and the suggestion, and the card stays.
function dismissWait(button) {
  var key = button.getAttribute('data-wait-dismiss') || '';
  var sep = key.indexOf('|');
  var wait = {
    kind: button.getAttribute('data-wait-kind'),
    sessionId: sep === -1 ? key : key.slice(0, sep),
    toolUseId: sep === -1 ? '' : key.slice(sep + 1),
  };
  var request = view.waitDismissRequest(pageToken(), button.getAttribute('data-repo'), wait);
  post(request).then(function (result) {
    var outcome = view.deleteResultText(result.status, result.body);
    if (!outcome.ok) showWriteError(outcome.text);
  });
}

// A click on Delete selected in the History tab: one confirm question, then
// one POST for each repo of the selected rows, one after another. The first
// failed repo stops the chain.
function deleteHistoryRows(button) {
  var keys = [];
  tabs.history.panel.querySelectorAll('[data-hist-pick]').forEach(function (box) {
    if (box.checked) keys.push(box.getAttribute('data-hist-pick'));
  });
  if (keys.length === 0) return;
  confirmAction({
    prompts: [view.historyDeleteQuestion(keys.length, view.pairedShipCount(ui.lastSnapshot, keys))],
    label: 'Delete',
    returnKey: focusKeyOf(button),
    run: function () {
      var token = pageToken();
      var done = [];
      ui.historyPicked = {};
      return view
        .historyPicksByRepo(keys)
        .reduce(function (chain, group) {
          return chain.then(function (failed) {
            if (failed !== null) return failed;
            return post(view.historyDeleteRequest(token, group.repo, group.rows)).then(function (result) {
              var outcome = view.deleteResultText(result.status, result.body);
              if (outcome.ok) {
                done.push(group.repo);
                return null;
              }
              var prefix = done.length ? 'Deleted the selected rows of ' + done.join(', ') + '. ' : '';
              return prefix + group.repo + ': ' + outcome.text;
            });
          });
        }, Promise.resolve(null))
        .then(function (text) {
          // The checkboxes clear at once, also when no file changed.
          render(ui.lastSnapshot);
          return text;
        });
    },
  });
}

// A click on Clear cache. It clears the repos of the last snapshot, one after
// another, and shows the freed size and the error of each repo that failed.
function clearCache() {
  confirmAction({
    prompts: view.confirmSteps('clear').map(function (step) {
      return CONFIRM_PROMPT[step]();
    }),
    label: 'Clear',
    run: function () {
      var token = pageToken();
      var repos = (ui.lastSnapshot && ui.lastSnapshot.repos) || [];
      var results = [];
      return repos
        .reduce(function (chain, repo) {
          if (!repo || !repo.root) return chain;
          return chain.then(function () {
            return post(view.clearRequest(token, repo.root)).then(function (result) {
              results.push({ repo: repo.root, status: result.status, body: result.body });
            });
          });
        }, Promise.resolve())
        .then(function () {
          return view.clearResultText(results);
        });
    },
  });
}

// --- Wiring ---------------------------------------------------------------------

// Wires the event listeners, starts the one timer for the wait banners, and
// opens the event stream. A page that opens hidden shows the paused light and
// opens the stream at its first visibilitychange to visible.
function init() {
  setup.init({ fetchJSON: fetchJSON, post: post, pageToken: pageToken });
  view.TAB_NAMES.forEach(function (name, index) {
    var tab = tabs[name].tab;
    tab.addEventListener('click', function () {
      ui.hash = null; // the user picked a tab: a pending run hash is dropped
      selectTab(name);
    });
    tab.addEventListener('keydown', function (event) {
      if (TAB_KEYS.indexOf(event.key) === -1) return;
      event.preventDefault();
      ui.hash = null;
      selectTab(view.TAB_NAMES[view.nextTabIndex(index, event.key, view.TAB_NAMES.length)], true);
    });
  });

  byId('filter-chips').addEventListener('click', function (event) {
    if (event.target.closest('[data-thread-clear]')) {
      // applyHash runs on the hashchange event and clears ui.thread.
      location.hash = '#pipelines';
      return;
    }
    var chip = event.target.closest('[data-root]');
    if (chip) applyScope(chip.getAttribute('data-root'));
  });

  byId('toggle-all').addEventListener('click', function () {
    var collapse = anyOpen();
    blocks.forEach(function (b) {
      setCollapsed(b.key, collapse);
    });
  });

  var feed = byId('feed');
  feed.addEventListener('click', function (event) {
    var block = event.target.closest('[data-key]');
    if (!block) return;
    var key = block.getAttribute('data-key');
    var station = event.target.closest('[data-station]');
    if (station) {
      selectStation(key, Number(station.getAttribute('data-station')), true);
    } else if (event.target.closest('.fold-btn')) {
      setCollapsed(key, !block.classList.contains('collapsed'));
    }
  });
  // toggle does not bubble, so the feed listens in the capture phase.
  feed.addEventListener(
    'toggle',
    function (event) {
      var tile = event.target;
      if (!tile || tile.tagName !== 'DETAILS' || !tile.hasAttribute('data-section')) return;
      var block = tile.closest('[data-key]');
      if (!block) return;
      // Kept as true or false, so a tile closed by default (session)
      // stays open after the next snapshot once the user opened it.
      var key = view.sectionKey(block.getAttribute('data-key'), tile.getAttribute('data-section'));
      ui.closed[key] = !tile.open;
      // An open tile may need its detail. A closed session tile drops a failed load.
      if (tile.open) {
        loadOpenDetails();
      } else if (tile.getAttribute('data-section') === 'session') {
        var owner = blockOf(block.getAttribute('data-key'));
        if (owner) dropSessionDetail(owner);
      }
    },
    true
  );

  // A row button with data-detail opens the detail viewer; Enter on the
  // button fires the same click. The rows are in the feed and in the
  // Activity panel, so the listener is on the stage.
  stage.addEventListener('click', function (event) {
    var row = event.target.closest('[data-detail]');
    if (!row) return;
    ui.detailRow = row.getAttribute('data-detail');
    openDetail(ui.detailRow, row.getAttribute('data-repo') || '');
  });
  feed.addEventListener('click', function (event) {
    var button = event.target.closest('.archive-btn');
    if (button) archiveRun(button);
  });
  // Dismiss in a lone-wait card removes the wait record.
  feed.addEventListener('click', function (event) {
    var button = event.target.closest('[data-wait-dismiss]');
    if (button) dismissWait(button);
  });
  // A chip of the review queue filters the queue of its pipeline.
  feed.addEventListener('click', function (event) {
    var chip = event.target.closest('[data-q-pipe]');
    if (!chip) return;
    var id = chip.getAttribute('data-q-pipe');
    ui.queueFilter = ui.queueFilter || {};
    var filter = ui.queueFilter[id] || { dim: 'all', src: 'all' };
    if (chip.hasAttribute('data-q-dim')) filter.dim = chip.getAttribute('data-q-dim');
    if (chip.hasAttribute('data-q-src')) filter.src = chip.getAttribute('data-q-src');
    ui.queueFilter[id] = filter;
    render(ui.lastSnapshot);
  });
  // An outcome chip filters the History table. A sort control sorts it
  // (view.nextHistorySort). saveFocus runs before the redraw, so the clicked
  // control keeps the focus.
  tabs.history.panel.addEventListener('click', function (event) {
    var chip = event.target.closest('[data-hist-outcome]');
    var header = event.target.closest('[data-hist-sort]');
    var pick = event.target.closest('[data-hist-pick]');
    var pickAll = event.target.closest('[data-hist-pick-all]');
    var del = event.target.closest('[data-hist-delete]');
    if (del) return deleteHistoryRows(del);
    if (pick || pickAll) {
      ui.historyPicked = ui.historyPicked || {};
      if (pick) {
        ui.historyPicked[pick.getAttribute('data-hist-pick')] = pick.checked;
      } else {
        tabs.history.panel.querySelectorAll('[data-hist-pick]').forEach(function (box) {
          ui.historyPicked[box.getAttribute('data-hist-pick')] = pickAll.checked;
        });
      }
    } else if (chip) {
      ui.historyOutcome = chip.getAttribute('data-hist-outcome');
    } else if (header) {
      ui.historySort = view.nextHistorySort(ui.historySort, header.getAttribute('data-hist-sort'));
    } else {
      return;
    }
    render(ui.lastSnapshot);
  });
  // A priority chip and a severity chip filter the Open deferred list, and a
  // change of a filter clears the selection. A select box changes the selection
  // and `Delete selected` asks to delete it. These controls have no data-detail,
  // so the stage listener opens no viewer for them.
  // A bin button (data-kind) asks to delete its item.
  tabs.activity.panel.addEventListener('click', function (event) {
    var del = event.target.closest('[data-kind]');
    if (del) return deleteItem(del);
    var delPicked = event.target.closest('[data-item-delete]');
    if (delPicked) {
      return deleteItems(delPicked, shownItems(delPicked.getAttribute('data-item-delete')).filter(function (row) {
        return ui.itemPicked[row.key] === true;
      }));
    }
    var pick = event.target.closest('[data-item-pick]');
    var pickAll = event.target.closest('[data-item-pick-all]');
    var priority = event.target.closest('[data-act-priority]');
    var severity = event.target.closest('[data-act-severity]');
    if (pick) {
      ui.itemPicked = view.setPicked(ui.itemPicked, [pick.getAttribute('data-item-pick')], pick.checked);
    } else if (pickAll) {
      var keys = shownItems(pickAll.getAttribute('data-item-pick-all')).map(function (row) {
        return row.key;
      });
      ui.itemPicked = view.setPicked(ui.itemPicked, keys, pickAll.checked);
    } else if (priority) {
      ui.deferredPriority = priority.getAttribute('data-act-priority');
      ui.itemPicked = {};
    } else if (severity) {
      ui.deferredSeverity = severity.getAttribute('data-act-severity');
      ui.itemPicked = {};
    } else {
      return;
    }
    render(ui.lastSnapshot);
  });
  // A status chip filters the Preplans table. A sort header sorts it
  // (view.nextHistorySort with view.PREPLAN_SORT_FIRST).
  tabs.preplans.panel.addEventListener('click', function (event) {
    var del = event.target.closest('[data-kind]');
    if (del) return deleteItem(del);
    var header = event.target.closest('[data-pp-sort]');
    if (header) {
      ui.preplanSort = view.nextHistorySort(ui.preplanSort, header.getAttribute('data-pp-sort'), view.PREPLAN_SORT_FIRST);
      return render(ui.lastSnapshot);
    }
    var chip = event.target.closest('[data-pp-status]');
    if (!chip) return;
    ui.preplanStatus = chip.getAttribute('data-pp-status');
    render(ui.lastSnapshot);
  });
  // A status menu sets the status of its preplan with one POST. The next
  // snapshot shows the new status. On an error, the dialog shows the error
  // and the menu goes back to the status of the last snapshot.
  tabs.preplans.panel.addEventListener('change', function (event) {
    var menu = event.target.closest('[data-pp-set]');
    if (!menu) return;
    var request = view.preplanStatusRequest(pageToken(), menu.getAttribute('data-repo'), menu.getAttribute('data-pp-set'), menu.value);
    post(request).then(function (result) {
      var outcome = view.deleteResultText(result.status, result.body);
      if (outcome.ok) return;
      showWriteError(outcome.text);
      render(ui.lastSnapshot);
    });
  });

  // A bin button deletes one research file through deleteItem (kind 'research').
  tabs.research.panel.addEventListener('click', function (event) {
    var del = event.target.closest('[data-kind]');
    if (del) return deleteItem(del);
  });
  // A status menu sets the status of its research file with one POST. On an error,
  // the dialog shows the error and the menu goes back to the status of the last snapshot.
  tabs.research.panel.addEventListener('change', function (event) {
    var menu = event.target.closest('[data-rs-set]');
    if (!menu) return;
    var request = view.researchStatusRequest(pageToken(), menu.getAttribute('data-repo'), menu.getAttribute('data-rs-set'), menu.value);
    post(request).then(function (result) {
      var outcome = view.deleteResultText(result.status, result.body);
      if (outcome.ok) return;
      showWriteError(outcome.text);
      render(ui.lastSnapshot);
    });
  });

  window.addEventListener('hashchange', function () {
    applyHash(location.hash);
  });

  var detailDialog = byId('detail-dialog');
  byId('detail-close').addEventListener('click', function () {
    if (leaveAllowed()) detailDialog.close();
  });
  // Esc fires cancel before close.
  detailDialog.addEventListener('cancel', function (event) {
    if (!leaveAllowed()) event.preventDefault();
  });
  byId('detail-content').addEventListener('click', function (event) {
    var repeat = event.target.closest('[data-repeat]');
    if (repeat) openRepeat(repeat.getAttribute('data-repeat'));
  });
  // Close and Esc both end in a close event, so one handler returns the focus.
  detailDialog.addEventListener('close', closeDetail);

  var confirmDialog = byId('confirm-dialog');
  byId('clear-btn').addEventListener('click', clearCache);
  byId('confirm-ok').addEventListener('click', confirmStep);
  byId('confirm-cancel').addEventListener('click', function () {
    confirmDialog.close();
  });
  // Esc cannot close the dialog while a request is on its way.
  confirmDialog.addEventListener('cancel', function (event) {
    if (confirmFlow && confirmFlow.busy) event.preventDefault();
  });
  confirmDialog.addEventListener('close', function () {
    var flow = confirmFlow;
    confirmFlow = null;
    // The control that opened the dialog may be rebuilt, and then the browser cannot
    // return the focus to it. The focus stays on the Cancel button of the closed dialog
    // until the browser moves it to the body, so leave that button first. restoreFocus
    // does nothing when the focus is on another control, as after a done flow, which
    // moves the focus to the tab.
    if (flow && flow.returnKey) {
      var active = document.activeElement;
      if (active && confirmDialog.contains(active)) active.blur();
      ui.focusKey = flow.returnKey;
      restoreFocus();
    }
  });

  var dialog = byId('stop-dialog');
  byId('stop-btn').addEventListener('click', function () {
    dialog.showModal();
  });
  byId('stop-cancel').addEventListener('click', function () {
    dialog.close();
  });
  byId('stop-confirm').addEventListener('click', function () {
    dialog.close();
    stopServer();
  });

  window.setInterval(tickElapsed, ELAPSED_TICK_MS);

  selectTab(ui.tab);
  applyHash(location.hash);
  document.addEventListener('visibilitychange', onVisibility);
  if (!document.hidden) connect();
  else setConnection('paused');
}

init();
