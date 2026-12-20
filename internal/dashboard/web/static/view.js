/**
 * Pure page logic for the sdlc dashboard. No DOM access — every function
 * takes plain data in and returns plain data or strings out, so the same
 * file runs unmodified as a browser script (window.sdlcView) and under
 * Node's test runner (module.exports). The page scripts wire these onto the
 * DOM.
 *
 * Step status glyphs mirror the `steps[].status` enum of
 * plugins/sdlc/schemas/ship-state.schema.json — keep both in sync.
 */
(function (root) {
  'use strict';

  var STEP_GLYPHS = {
    completed: { glyph: '●', token: 'signal-green' }, // ●
    skipped: { glyph: '○', token: 'rail' }, // ○
    in_progress: { glyph: '◉', token: 'signal-amber' }, // ◉
    failed: { glyph: '✕', token: 'signal-red' }, // ✕
    pending: { glyph: '○', token: 'rail' }, // ○
  };

  // The 4 pipeline statuses a run can have (design.md "Pipeline status").
  // Second copy of internal/tools/dashboard_snapshot.go's pipeline status
  // constants — keep both in sync.
  var PIPELINE_TONES = {
    failed: 'signal-red',
    stalled: 'rail',
    running: 'signal-amber',
    completed: 'signal-green',
  };

  // Short station labels for the 12 ship step names of the `steps[].name`
  // enum of ship-state.schema.json. Other names show unchanged.
  var STATION_LABELS = {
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

  var KIND_LABELS = { execute: 'exec' };

  var SEVERITY_TONES = {
    critical: 'signal-red',
    high: 'signal-red',
    medium: 'signal-amber',
    low: 'rail',
    info: 'rail',
  };

  // Rank of a severity, highest first. An unknown severity comes after info.
  var SEVERITY_RANK = { critical: 0, high: 1, medium: 2, low: 3, info: 4 };

  var OUTCOME_GLYPHS = { success: '✓', failure: '✕', partial: '◐' };

  var EMPTY_TEXT = 'Nothing is running. Start /sdlc:ship in any repo and it shows here.';

  // The text of each connection light state. The keys are the data-state
  // values that app.css styles on .conn.
  var CONNECTION_TEXT = {
    open: '',
    snapshot: '',
    connecting: 'Connecting…',
    paused: 'Paused while the page is hidden.',
    error: 'Reconnecting…',
    stopped: 'Server stopped. Run /sdlc:dashboard to start it again.',
    'stop-failed': 'The server did not stop. Run /sdlc:dashboard --stop.',
  };

  var TAB_KEY = 'sdlc-dashboard-tab';
  var REPO_FILTER_KEY = 'sdlc-dashboard-repo-filter';
  var TAB_NAMES = ['pipelines', 'activity', 'history', 'preplans', 'research', 'stats', 'setup'];
  // The repo fields that the draw function of each panel tab reads. A
  // snapshot that changes none of them leaves the panel tab as drawn.
  var PANEL_FIELDS = {
    pipelines: ['name', 'root', 'error', 'warnings', 'loneWaits', 'pipelines', 'sessions'],
    activity: ['name', 'root', 'deferred', 'learnings', 'preplans', 'research'],
    history: ['name', 'root', 'history'],
    preplans: ['name', 'root', 'warnings', 'preplans'],
    research: ['name', 'root', 'research'],
    // The Setup tab keeps its own form state. It draws again only when the
    // list of repos changes.
    setup: ['name', 'root'],
    // The Stats tab draws from the stats route, not from a repo field. It draws again
    // only when the list of repos changes.
    stats: ['name', 'root'],
  };
  // The status values of a preplan topic file, in chip order. Must equal
  // tools.PreplanStatuses (TestPreplanStatusParity in server_test.go).
  var PREPLAN_STATUSES = ['in progress', 'ready for plan', 'paused', 'planned'];

  // The text of a research row whose file head the collector could not read.
  var RESEARCH_UNREAD_LABEL = 'summary unreadable';
  // The statuses that the Research status menu sets, in menu order. Must equal
  // tools.ResearchMenuStatuses (TestResearchStatusMenuParity). A row with any
  // other status shows the status as text.
  var RESEARCH_STATUS_MENU = ['in progress', 'paused']; // equals ResearchMenuStatuses of the dashboard routes
  // The most rows that the Activity tab Research box shows.
  var RESEARCH_SUMMARY_MAX = 5;

  // When true, a completed pipeline block starts collapsed.
  var COLLAPSE_FINISHED = true;

  var MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

  /**
   * @param {string} status one of steps[].status in ship-state.schema.json
   * @returns {{glyph: string, token: string}}
   */
  function stepGlyph(status) {
    return STEP_GLYPHS[status] || { glyph: '○', token: 'rail' };
  }

  /**
   * @param {string} status one of the 4 pipeline statuses
   * @returns {string} 'signal-green' | 'signal-amber' | 'signal-red' | 'rail'
   */
  function pipelineTone(status) {
    return PIPELINE_TONES[status];
  }

  /**
   * Cuts text to at most `max` Unicode code points ("runes"), appending
   * '…' when the text was longer.
   * @param {string} text
   * @param {number} [max]
   * @returns {string}
   */
  function cutText(text, max) {
    if (!text) return '';
    var limit = typeof max === 'number' ? max : 120;
    var chars = Array.from(text);
    if (chars.length <= limit) return text;
    return chars.slice(0, limit).join('') + '…';
  }

  /**
   * @param {{repos?: Array<{pipelines?: Array}>}} snapshot
   * @returns {string} the empty-page text, or '' when a pipeline exists
   */
  function emptyText(snapshot) {
    var repos = (snapshot && snapshot.repos) || [];
    for (var i = 0; i < repos.length; i++) {
      var pipelines = (repos[i] && repos[i].pipelines) || [];
      if (pipelines.length > 0) return '';
    }
    return EMPTY_TEXT;
  }

  /**
   * @param {string} event 'open' | 'snapshot' | 'connecting' | 'paused' | 'error' | 'stopped' | 'stop-failed'
   * @returns {string} status banner text, '' when nothing should show
   */
  function connectionText(event) {
    return CONNECTION_TEXT[event] || '';
  }

  /**
   * Returns one JSON string for each panel tab: the PANEL_FIELDS of each repo
   * in scope, in snapshot order. Two equal strings mean the panel tab draws
   * the same repo data.
   * @param {Array<object>} repos snapshot repos
   * @param {Set<string>} scope selected repo roots; empty means every repo
   * @param {string|null} [thread] the thread filter; it changes the Pipelines signature only
   * @returns {{pipelines: string, activity: string, history: string, preplans: string, research: string}}
   */
  function panelSignatures(repos, scope, thread) {
    var sigs = {};
    TAB_NAMES.forEach(function (name) {
      var parts = [];
      (repos || []).forEach(function (repo) {
        if (!repo || !inScope(scope, repo.root)) return;
        var part = {};
        PANEL_FIELDS[name].forEach(function (field) {
          part[field] = repo[field];
        });
        parts.push(part);
      });
      sigs[name] = JSON.stringify(parts);
    });
    // The Pipelines panel draws only the pipelines of the thread, so the thread is part of its input.
    if (thread) sigs.pipelines += '|thread:' + thread;
    return sigs;
  }

  /**
   * Returns the names of the panel tabs to draw: only the active one, or
   * none. A 'frame' (a snapshot event) skips the active panel tab when its
   * signature equals the signature of its last draw. A 'click' or a 'select'
   * always draws it, and so does a panel tab with no last draw.
   * @param {string} reason 'frame' | 'click' | 'select'
   * @param {string} active the name of the selected panel tab
   * @param {object} sigs panelSignatures output
   * @param {object} drawn panel name -> signature of its last draw
   * @returns {Array<string>} [active] or []
   */
  function panelsToDraw(reason, active, sigs, drawn) {
    var last = drawn ? drawn[active] : undefined;
    if (reason === 'frame' && typeof last === 'string' && last === sigs[active]) return [];
    return [active];
  }

  /**
   * Returns what the page does on a visibility change: 'close' the open
   * stream of a hidden page, 'open' a stream for a visible page that has
   * none (unless the server was stopped), else 'none'.
   * @param {boolean} hidden document.hidden
   * @param {boolean} sourceOpen true when the page holds an event stream
   * @param {boolean} stopped true after the stop request succeeded
   * @returns {string} 'close' | 'open' | 'none'
   */
  function visibilityAction(hidden, sourceOpen, stopped) {
    if (hidden) return sourceOpen ? 'close' : 'none';
    if (sourceOpen || stopped) return 'none';
    return 'open';
  }

  /**
   * @param {string} token the server's X-Sdlc-Token for this start
   * @returns {{url: string, init: object}|null} null when token is ''
   */
  function stopRequest(token) {
    if (!token) return null;
    return {
      url: '/api/stop',
      init: {
        method: 'POST',
        headers: { 'X-Sdlc-Token': token },
      },
    };
  }

  /**
   * @param {number} status HTTP status, or 0 for a network error
   * @returns {string} 'stopped' | 'stop-failed'
   */
  function stopResult(status) {
    return status === 202 ? 'stopped' : 'stop-failed';
  }

  /**
   * A POST to a guarded route: the token header and a JSON body. The server
   * refuses a body without the JSON Content-Type (HTTP 415).
   * @param {string} token
   * @param {string} url
   * @param {object} payload
   * @returns {{method: string, url: string, headers: object, body: string}}
   */
  function guardedPost(token, url, payload) {
    return {
      method: 'POST',
      url: url,
      headers: { 'X-Sdlc-Token': token, 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    };
  }

  /**
   * The request that archives one run. Use it as `fetch(req.url, req)`.
   * @param {string} token the server's X-Sdlc-Token for this start
   * @param {string} repo repo root
   * @param {string} runId id of the pipeline row
   * @param {boolean} [confirmStalled] true after the person confirmed a stalled run
   * @returns {{method: string, url: string, headers: object, body: string}|null}
   *   null when token, repo, or runId is ''
   */
  function archiveRequest(token, repo, runId, confirmStalled) {
    if (!token || !repo || !runId) return null;
    return guardedPost(token, '/api/run-archive', {
      repo: repo,
      runId: runId,
      confirmStalled: confirmStalled === true,
    });
  }

  /**
   * The request that clears the cache files of one repo. Use it as
   * `fetch(req.url, req)`.
   * @param {string} token the server's X-Sdlc-Token for this start
   * @param {string} repo repo root
   * @returns {{method: string, url: string, headers: object, body: string}|null}
   *   null when token or repo is ''
   */
  function clearRequest(token, repo) {
    if (!token || !repo) return null;
    return guardedPost(token, '/api/cache-clear', { repo: repo });
  }

  /**
   * The URL that reads the full text of one item. The route only reads, so it
   * needs no token.
   * @param {string} repo repo root
   * @param {string} id the item id
   * @returns {string|null} null when repo or id is ''
   */
  function itemUrl(repo, id) {
    if (!repo || !id) return null;
    return '/api/item?repo=' + encodeURIComponent(repo) + '&id=' + encodeURIComponent(id);
  }

  // --- Finished-run and session detail loads ----------------------------------

  /**
   * The URL that reads the full steps and issues of one run. The route only
   * reads, so it needs no token.
   * @param {{root: string}} repo
   * @param {{id: string}} run
   * @returns {string}
   */
  function runDetailUrl(repo, run) {
    return '/api/run-detail?repo=' + encodeURIComponent(repo.root) + '&id=' + encodeURIComponent(run.id);
  }

  /**
   * The URL that reads the timeline and command groups of one session.
   * @param {{root: string}} repo
   * @param {{id: string}} session
   * @returns {string}
   */
  function sessionDetailUrl(repo, session) {
    return '/api/session-detail?repo=' + encodeURIComponent(repo.root) + '&id=' + encodeURIComponent(session.id);
  }

  /**
   * Returns a copy of run with steps[i].detail and issues from detail (the
   * body of GET /api/run-detail). A step takes the detail of the step of the
   * body at the same index when the names are equal, else of the first step
   * of the body with its name. A step that the body has with no detail loses
   * its detail and detailKind. A step that the body does not have is kept as
   * it is. run and detail are not changed.
   * @param {{steps?: Array, issues?: Array}} run
   * @param {{steps?: Array, issues?: Array}} detail
   * @returns {object}
   */
  function withRunDetail(run, detail) {
    var from = (detail && detail.steps) || [];
    var copy = Object.assign({}, run);
    copy.steps = (run.steps || []).map(function (step, i) {
      var src = from[i] && from[i].name === step.name ? from[i] : null;
      for (var j = 0; !src && j < from.length; j++) {
        if (from[j] && from[j].name === step.name) src = from[j];
      }
      if (!src) return step;
      var out = Object.assign({}, step);
      if (src.detail) {
        out.detail = src.detail;
      } else {
        delete out.detail;
        delete out.detailKind;
      }
      return out;
    });
    copy.issues = (detail && detail.issues) || [];
    return copy;
  }

  /**
   * Returns a copy of session with timeline and commandGroups from detail
   * (the body of GET /api/session-detail). session is not changed.
   * @param {object} session
   * @param {{timeline?: Array, commandGroups?: Array}} detail
   * @returns {object}
   */
  function withSessionDetail(session, detail) {
    return Object.assign({}, session, {
      timeline: (detail && detail.timeline) || [],
      commandGroups: (detail && detail.commandGroups) || [],
    });
  }

  /**
   * Returns 'fetch' when the page has no entry for a detail key, so it sends
   * one GET. Any entry (loading, ok, missing, error) gives 'none'.
   * @param {{state: string}|undefined} entry
   * @returns {string} 'fetch' | 'none'
   */
  function detailAction(entry) {
    return entry === undefined ? 'fetch' : 'none';
  }

  /**
   * Returns the entry of one detail response. 200 with found true is 'ok' and
   * keeps the body. 200 with found false is 'missing'. Any other answer is
   * 'error' with the message of the server, else a text with the status.
   * status 0 is a network failure.
   * @param {number} status HTTP status, 0 for a network failure
   * @param {*} json the parsed body, or null
   * @returns {{state: string, body: (object|null), error: string}}
   */
  function detailEntry(status, json) {
    var body = json && typeof json === 'object' ? json : null;
    if (status === 200 && body && body.found === true) return { state: 'ok', body: body, error: '' };
    if (status === 200 && body && body.found === false) return { state: 'missing', body: null, error: '' };
    return {
      state: 'error',
      body: null,
      error: errorText(body, 'The detail cannot be loaded (HTTP ' + status + ').'),
    };
  }

  /**
   * Returns true when the page removes entry as its part closes: only an
   * 'error' entry, so the next open sends the GET again.
   * @param {{state: string}|undefined} entry
   * @returns {boolean}
   */
  function dropOnClose(entry) {
    return !!entry && entry.state === 'error';
  }

  /**
   * Returns the tile text of entry. An undefined entry gives 'Loading…': an
   * open part always has a GET in flight. An 'ok' entry gives '': the tile
   * shows the detail.
   * @param {{state: string, error?: string}|undefined} entry
   * @param {string} kind 'run' | 'session'
   * @returns {string}
   */
  function detailText(entry, kind) {
    if (!entry || entry.state === 'loading') return 'Loading…';
    if (entry.state === 'missing') {
      return kind === 'session' ? 'This session is no longer on disk.' : 'This run is no longer on disk.';
    }
    if (entry.state === 'error') return entry.error || 'The detail cannot be loaded.';
    return '';
  }

  // --- Detail viewer, archive, and clear: page decisions ---------------------

  var BYTES_PER_KB = 1024;
  var BYTES_PER_MB = BYTES_PER_KB * BYTES_PER_KB;

  // The CSS escape of a value inside a double-quoted attribute selector.
  // split and join, not a regex literal: the Go guard test that scans the
  // page scripts reads a quote inside a regex literal as the start of a string.
  function cssString(value) {
    return String(value)
      .split('\\').join('\\\\')
      .split('"').join('\\"')
      .split('\n').join('\\a ')
      .split('\r').join('\\d ')
      .split('\f').join('\\c ');
  }

  // '12.5 KB' under 1 MiB, else '1.5 MB'. Bytes below 0 or not a number count as 0.
  function formatBytes(bytes) {
    var n = typeof bytes === 'number' && bytes > 0 ? bytes : 0;
    return n >= BYTES_PER_MB
      ? (n / BYTES_PER_MB).toFixed(1) + ' MB'
      : (n / BYTES_PER_KB).toFixed(1) + ' KB';
  }

  /**
   * The text of an error response: the message only. The suggestion of the
   * response is not shown. Every error response of the dashboard server has the
   * shape {"error": {"code", "message", "suggestion"}}.
   * @param {*} body the parsed JSON body, or null when the response had none
   * @param {string} fallback the text when the body has no message
   * @returns {string}
   */
  function errorText(body, fallback) {
    var err = body && typeof body === 'object' ? body.error : null;
    var message = err && typeof err.message === 'string' ? err.message : '';
    return message || fallback;
  }

  /**
   * The selector of the element that takes the focus when the detail viewer
   * closes. The page rebuilds its rows on every snapshot, so the focus goes to
   * the row with the same key, not to the element that opened the viewer.
   * @param {string} key the detail key of the viewer, '' when none is known
   * @returns {string} '[data-detail="<key>"]', or '#tab-activity' when key is ''
   */
  function closeFocusSelector(key) {
    return key ? '[data-detail="' + cssString(key) + '"]' : '#tab-activity';
  }

  /**
   * The questions the confirm dialog asks before a click changes files, in
   * order. The person must answer each one with Confirm.
   * @param {string} action 'archive' | 'clear'
   * @param {string} [status] the status of the run row, for 'archive'
   * @returns {Array<string>} ['archive'] | ['archive', 'stalled'] | ['clear'],
   *   [] for an unknown action
   */
  function confirmSteps(action, status) {
    if (action === 'archive') return status === 'stalled' ? ['archive', 'stalled'] : ['archive'];
    if (action === 'clear') return ['clear'];
    return [];
  }

  /**
   * @param {number} status HTTP status of POST /api/run-archive, 0 for a network error
   * @param {*} body the parsed JSON body, or null when the response had none
   * @returns {{ok: boolean, text: string}} text is '' when ok
   */
  function archiveResultText(status, body) {
    if (status === 200) return { ok: true, text: '' };
    return { ok: false, text: errorText(body, 'Archive failed (HTTP ' + status + ').') };
  }

  // --- Delete of a preplan, a research file or an item ----------------------

  // The route of each delete kind.
  var DELETE_URLS = {
    preplan: '/api/preplan-delete',
    research: '/api/research-delete',
    item: '/api/item-delete',
  };

  var DELETE_NETWORK_TEXT = 'The request did not reach the dashboard. Check that it runs, then retry.';

  function nonEmpty(value) {
    return typeof value === 'string' && value.length > 0;
  }

  // The body fields of a delete request for the key of one kind, or null when
  // a key field is empty or the kind is unknown.
  function deleteKeyFields(kind, key) {
    if (!key || typeof key !== 'object') return null;
    if (kind === 'preplan') return nonEmpty(key.slug) ? { slug: key.slug } : null;
    if (kind === 'research') return nonEmpty(key.slug) ? { slug: key.slug } : null;
    // The key of a request has a list. The dataset of a bin button has one id.
    if (kind === 'item') {
      if (Array.isArray(key.ids)) return key.ids.length > 0 && key.ids.every(nonEmpty) ? { ids: key.ids } : null;
      return nonEmpty(key.id) ? { ids: [key.id] } : null;
    }
    return null;
  }

  /**
   * The request that deletes one preplan topic file, one research file, or the
   * items of a list of ids. An item is a deferred item or a learning. Use it as
   * `fetch(req.url, req)`.
   * @param {string} token the server's X-Sdlc-Token for this start
   * @param {string} kind 'preplan' | 'research' | 'item'
   * @param {string} repo repo root
   * @param {object} key {slug} | {ids}, as deleteKeyFromDataset gives
   * @returns {{method: string, url: string, headers: object, body: string}|null}
   *   null when token or repo is '', the kind is unknown, or a key field is ''
   */
  function deleteRequest(token, kind, repo, key) {
    if (!token || !repo) return null;
    var fields = deleteKeyFields(kind, key);
    if (!fields) return null;
    var payload = { repo: repo };
    Object.keys(fields).forEach(function (name) {
      payload[name] = fields[name];
    });
    return guardedPost(token, DELETE_URLS[kind], payload);
  }

  /**
   * The delete target of a clicked bin button: the only map from a row to a
   * delete key.
   * @param {object} ds the dataset of the button: kind, repo, label, and the
   *   key fields of the kind (slug, path, status | id)
   * @returns {{kind: string, repo: string, key: object, label: string,
   *   path?: string, status?: string}|null} null for an unknown kind, an empty
   *   repo, or an empty key field
   */
  function deleteKeyFromDataset(ds) {
    if (!ds || !nonEmpty(ds.repo)) return null;
    var key = deleteKeyFields(ds.kind, ds);
    if (!key) return null;
    var label = nonEmpty(ds.label) ? ds.label : '';
    if (ds.kind === 'preplan') {
      return {
        kind: 'preplan',
        repo: ds.repo,
        key: key,
        label: label || key.slug,
        path: nonEmpty(ds.path) ? ds.path : '',
        status: nonEmpty(ds.status) ? ds.status : '',
      };
    }
    if (ds.kind === 'research') {
      return {
        kind: 'research',
        repo: ds.repo,
        key: key,
        label: label || key.slug,
        status: nonEmpty(ds.status) ? ds.status : '',
      };
    }
    return { kind: 'item', repo: ds.repo, key: key, label: label || key.ids[0] };
  }

  /**
   * The question of the confirm dialog before the delete of a preplan or of a
   * research file. '\n' is a line break. The question before the delete of
   * items is deleteItemsQuestion.
   * @param {{kind: string, label: string, path?: string, status?: string, key?: object}} target
   *   the result of deleteKeyFromDataset
   * @returns {string} '' for a null target or a kind that is not 'preplan' or 'research'
   */
  function deletePrompt(target) {
    if (target && target.kind === 'research') {
      var question = 'Delete research "' + target.label + '"?\nThis deletes the research file ' + target.key.slug +
        '.md and its working folder.\nYou cannot undo this.';
      return target.status === 'in progress' ? question + '\nA research run can still use this file.' : question;
    }
    if (!target || target.kind !== 'preplan') return '';
    var text = 'Delete preplan "' + target.label + '"?\nThis deletes the topic file: ' + (target.path || '') +
      '\nYou cannot undo this.';
    return target.status === 'in progress' ? text + '\nA preplan session can still use this topic file.' : text;
  }

  /**
   * The result of a delete request. A 200 is a success, also when the item
   * was already gone. An error shows its message and its suggestion.
   * @param {number} status HTTP status of the delete route, 0 for a network error
   * @param {*} body the parsed JSON body, or null when the response had none
   * @returns {{ok: boolean, text: string}} text is '' when ok
   */
  function deleteResultText(status, body) {
    if (status === 200) return { ok: true, text: '' };
    if (!status) return { ok: false, text: DELETE_NETWORK_TEXT };
    var err = body && typeof body === 'object' ? body.error : null;
    var message = err && nonEmpty(err.message) ? err.message : 'Delete failed (HTTP ' + status + ').';
    var suggestion = err && nonEmpty(err.suggestion) ? err.suggestion : '';
    return { ok: false, text: suggestion ? message + ' ' + suggestion : message };
  }

  // --- Selection and delete of items on the Activity tab --------------------

  // The most ids of one POST /api/item-delete. It is the limit of the server
  // (items.MaxIDs), which refuses a longer list.
  var DELETE_BATCH_MAX = 500;

  /**
   * The key of an item in the selection, and the value of data-item-pick.
   * @param {string} repoRoot
   * @param {string} id the item id
   * @returns {string} '' when the repo root or the id is empty: the row has no select box
   */
  function itemPickKey(repoRoot, id) {
    return nonEmpty(repoRoot) && nonEmpty(id) ? repoRoot + '\n' + id : '';
  }

  /**
   * The selection without each key that is not shown. An item that left the
   * snapshot, or that a filter hides, is not shown.
   * @param {Object<string, boolean>} picked key -> selected
   * @param {Array<string>} shownKeys
   * @returns {Object<string, boolean>} a new object that holds only true values
   */
  function prunePicked(picked, shownKeys) {
    var kept = {};
    (shownKeys || []).forEach(function (key) {
      if (key && picked && picked[key] === true) kept[key] = true;
    });
    return kept;
  }

  /**
   * The selection after a click on a select box. The other keys keep their value.
   * @param {Object<string, boolean>} picked key -> selected
   * @param {Array<string>} keys one key for a row, the keys of the shown rows for `select all shown`
   * @param {boolean} on
   * @returns {Object<string, boolean>} a new object
   */
  function setPicked(picked, keys, on) {
    var next = Object.assign({}, picked);
    keys.forEach(function (key) {
      if (on) next[key] = true;
      else delete next[key];
    });
    return next;
  }

  /**
   * The question of the confirm dialog before a delete of items. It names the
   * items that are not in git, because git cannot restore them.
   * @param {Array<{inGit?: boolean}>} items an item with no inGit counts as not in git
   * @returns {string}
   */
  function deleteItemsQuestion(items) {
    var count = items.length;
    var lost = items.filter(function (item) {
      return item.inGit !== true;
    }).length;
    var question = 'Delete ' + count + (count === 1 ? ' item?' : ' items?');
    if (lost === 0) return question;
    if (lost > 1) return question + ' ' + lost + ' are not in git yet, so you cannot restore them.';
    return question + ' ' + (count === 1 ? 'It' : '1') + ' is not in git yet, so you cannot restore it.';
  }

  /**
   * The delete requests of a list of items.
   * @param {Array<{repo: string, id: string}>} items
   * @param {number} size the most ids of one batch
   * @returns {Array<{repo: string, ids: Array<string>}>} one repo for each
   *   batch, the repos in the order of their first item
   */
  function deleteBatches(items, size) {
    var byRepo = new Map();
    items.forEach(function (item) {
      if (!byRepo.has(item.repo)) byRepo.set(item.repo, []);
      byRepo.get(item.repo).push(item.id);
    });
    var batches = [];
    byRepo.forEach(function (ids, repo) {
      for (var i = 0; i < ids.length; i += size) batches.push({ repo: repo, ids: ids.slice(i, i + size) });
    });
    return batches;
  }

  /**
   * Sends the batches one after another. It stops at the first batch that
   * fails: the request has an error, or its answer names an item in `failed`
   * (the server answers 200 then).
   * @param {Array<{repo: string, ids: Array<string>}>} batches the result of deleteBatches
   * @param {function({repo: string, ids: Array<string>}): Promise<{status: number, body: *}>} post
   *   sends one batch
   * @returns {Promise<string|null>} null when every batch is done, else the
   *   text for the dialog: the deleted items, each error, and the count of the
   *   items of the batches that were not sent. '\n' is a line break.
   */
  function deleteItemsRun(batches, post) {
    var deleted = 0;
    function report(index, errors) {
      var unsent = batches.slice(index + 1).reduce(function (sum, batch) {
        return sum + batch.ids.length;
      }, 0);
      var lines = ['Deleted ' + deleted + (deleted === 1 ? ' item.' : ' items.'), batches[index].repo + ':'].concat(errors);
      if (unsent > 0) lines.push('The delete stopped. It did not try ' + unsent + ' more' + (unsent === 1 ? ' item.' : ' items.'));
      return lines.join('\n');
    }
    function next(index) {
      if (index >= batches.length) return Promise.resolve(null);
      return post(batches[index]).then(function (result) {
        var outcome = deleteResultText(result.status, result.body);
        if (!outcome.ok) return report(index, [outcome.text]);
        var body = result.body || {};
        deleted += body.deleted || 0;
        var failed = body.failed || [];
        if (failed.length === 0) return next(index + 1);
        return report(index, failed.map(function (entry) {
          return entry.id + ': ' + entry.error;
        }));
      });
    }
    return next(0);
  }

  // --- Edit of an item in the detail viewer ---------------------------------

  // The messages of the editor that the server does not send.
  var EDIT_TEXT = {
    loading: 'Loading…',
    gone: 'This item is no longer open.',
    saving: 'Saving…',
    saved: 'Saved.',
    stale: 'The file changed after you opened the item. Load the new text before you edit it.',
    conflict: 'The file changed after you opened the item, so your edit is not saved. ' +
      'The field shows the new text of the file. Your text is below it.',
    badAnswer: 'The answer of the dashboard has no item text.',
    close: 'Your text is not saved. Close again to leave without it.',
  };

  // The text of a file as a text field returns it: a field turns each '\r\n'
  // and '\r' into '\n', so the field and the state stay equal.
  function fieldText(text) {
    return textOf(text).split('\r\n').join('\n').split('\r').join('\n');
  }

  // The message and the suggestion of an error response of an item route.
  function editErrorText(result, fallback) {
    if (!result.status) return DELETE_NETWORK_TEXT;
    var err = (result.body && typeof result.body === 'object' && result.body.error) || {};
    var message = nonEmpty(err.message) ? err.message : fallback + ' (HTTP ' + result.status + ').';
    return nonEmpty(err.suggestion) ? message + ' ' + err.suggestion : message;
  }

  // True when result is a 200 of GET /api/item.
  function hasItem(result) {
    var body = result.body;
    return result.status === 200 && !!body && nonEmpty(body.version) && typeof body.body === 'string';
  }

  // The fields of an edit that a read item gives. The priority of an item that
  // is not a deferred item is null.
  function readFields(item) {
    var fields = item.fields || {};
    var body = fieldText(item.body);
    var priority = fields.kind === 'deferred' ? textOf(fields.priority) : null;
    return { version: item.version, body: body, savedBody: body, priority: priority, savedPriority: priority };
  }

  function editRead(edit, event) {
    var waits = edit.status === 'loading' || edit.status === 'failed';
    // A late answer never touches a text that the user changed.
    if (!waits && edit.status !== 'clean' && edit.status !== 'stale') return edit;
    if (event.status === 404) return Object.assign({}, edit, { status: 'gone', message: EDIT_TEXT.gone });
    if (!hasItem(event)) {
      if (!waits) return edit;
      var text = event.status === 200 ? EDIT_TEXT.badAnswer : editErrorText(event, 'The item cannot be loaded');
      return Object.assign({}, edit, { status: 'failed', message: text });
    }
    if (waits) return Object.assign({}, edit, readFields(event.body), { status: 'clean', message: '' });
    // The field already shows a text, and a new snapshot must not change it.
    if (event.body.version !== edit.version) return Object.assign({}, edit, { status: 'stale', message: EDIT_TEXT.stale });
    return edit.status === 'stale' ? Object.assign({}, edit, { status: 'clean', message: '' }) : edit;
  }

  function editSaved(edit, event) {
    var body = event.body;
    if (event.status === 200 && body && nonEmpty(body.version) && typeof body.body === 'string') {
      var stored = fieldText(body.body);
      return Object.assign({}, edit, {
        status: 'clean',
        version: body.version,
        body: stored,
        savedBody: stored,
        savedPriority: edit.priority,
        theirs: '',
        message: nonEmpty(body.message) ? body.message : EDIT_TEXT.saved,
      });
    }
    var read = event.read || {};
    if (event.status === 404 || (event.status === 409 && read.status === 404)) {
      return Object.assign({}, edit, { status: 'gone', theirs: edit.body, message: EDIT_TEXT.gone });
    }
    if (event.status === 409 && hasItem(read)) {
      var message = EDIT_TEXT.conflict;
      if (edit.priority !== edit.savedPriority) message += ' You set the priority ' + edit.priority + '.';
      return Object.assign({}, edit, readFields(read.body), { status: 'conflict', theirs: edit.body, message: message });
    }
    var text = event.status === 200 ? EDIT_TEXT.badAnswer : editErrorText(event, 'The save failed');
    return Object.assign({}, edit, { status: 'dirty', message: text });
  }

  /**
   * The next state of the item editor. The page never saves on its own: only
   * the event 'save' starts a save.
   *   open    {repo, id}              the user opened the item: loading
   *   read    {status, body}          the answer of GET /api/item
   *   input   {body?, priority?}      the user typed, or changed the priority
   *   save    {}                      the user clicked Save
   *   saved   {status, body, read?}   the answer of POST /api/item-save. After
   *                                   a 409, read is the answer of a new GET /api/item
   *   cancel  {}                      the user clicked Cancel
   *   warn    {}                      a close that editCloseAllowed refused
   * Status: 'loading' | 'failed' (the read failed) | 'clean' | 'stale' (a later
   * read found another version; the field keeps its text) | 'dirty' | 'saving' |
   * 'conflict' | 'gone'. An event that has no meaning in the status returns
   * edit itself.
   * @param {object|null} edit null while the viewer is closed
   * @param {{type: string}} event
   * @returns {{repo: string, id: string, version: string, body: string, priority: (string|null),
   *   savedBody: string, savedPriority: (string|null), status: string, theirs: string, message: string}|null}
   *   priority is null for an item with no priority menu. theirs is the text of
   *   the user that a refused save did not store, '' when there is none.
   */
  function editNext(edit, event) {
    if (event.type === 'open') {
      return {
        repo: event.repo, id: event.id, version: '', body: '', priority: null, savedBody: '', savedPriority: null,
        status: 'loading', theirs: '', message: EDIT_TEXT.loading,
      };
    }
    if (!edit) return edit;
    switch (event.type) {
      case 'read':
        return editRead(edit, event);
      case 'input':
        if (['clean', 'stale', 'dirty', 'conflict'].indexOf(edit.status) === -1) return edit;
        return Object.assign({}, edit, {
          body: event.body === undefined ? edit.body : fieldText(event.body),
          priority: event.priority === undefined || edit.priority === null ? edit.priority : event.priority,
          status: 'dirty',
          message: '',
        });
      case 'save':
        return editCanSave(edit) ? Object.assign({}, edit, { status: 'saving', message: EDIT_TEXT.saving }) : edit;
      case 'saved':
        return edit.status === 'saving' ? editSaved(edit, event) : edit;
      case 'cancel':
        if (edit.status !== 'dirty') return edit;
        return Object.assign({}, edit, { body: edit.savedBody, priority: edit.savedPriority, status: 'clean', message: '' });
      case 'warn':
        return Object.assign({}, edit, { message: EDIT_TEXT.close });
      default:
        return edit;
    }
  }

  /**
   * @param {object|null} edit
   * @returns {boolean} true when Save and Cancel are active
   */
  function editCanSave(edit) {
    return !!edit && edit.status === 'dirty';
  }

  /**
   * True when the viewer holds a text of the user that no file has: an edit
   * that is not saved, a save on its way, or the text of a refused save.
   * A new snapshot leaves such a viewer as it is.
   * @param {object|null} edit
   * @returns {boolean}
   */
  function editHolds(edit) {
    return !!edit && (['dirty', 'saving', 'conflict'].indexOf(edit.status) !== -1 || edit.theirs !== '');
  }

  /**
   * @param {object|null} edit
   * @param {boolean} warned true after the page showed the warning
   * @returns {boolean} false when the page must warn before it leaves the item
   */
  function editCloseAllowed(edit, warned) {
    return warned === true || !editHolds(edit);
  }

  /**
   * The request that saves an edit. Use it as `fetch(req.url, req)`. It holds
   * the priority only when the user changed it: an absent value keeps the
   * stored one, and the server refuses a value for a learning.
   * @param {string} token the server's X-Sdlc-Token for this start
   * @param {object} edit
   * @returns {{method: string, url: string, headers: object, body: string}|null}
   *   null when token is '' or edit has no repo, id, or version
   */
  function itemSaveRequest(token, edit) {
    if (!token || !edit || !edit.repo || !edit.id || !edit.version) return null;
    var payload = { repo: edit.repo, id: edit.id, version: edit.version, body: edit.body };
    if (edit.priority !== null && edit.priority !== edit.savedPriority) payload.priority = edit.priority;
    return guardedPost(token, '/api/item-save', payload);
  }

  // --- Status menu and History delete ---------------------------------------

  // The parts of a History row key (render.js historyKey): repo root, kind,
  // branch and end time, joined by this separator.
  var HISTORY_KEY_SEP = '\n';

  // The key of a History row for the selection. render.js historyKey makes the same key.
  function historyRowKey(root, run) {
    return [root || '', run.kind || '', run.branch || '', run.endedAt || ''].join(HISTORY_KEY_SEP);
  }

  // The parts of a History row key, or null when the key has not four parts.
  function splitHistoryKey(key) {
    if (typeof key !== 'string') return null;
    var parts = key.split(HISTORY_KEY_SEP);
    if (parts.length !== 4) return null;
    return { repo: parts[0], kind: parts[1], branch: parts[2], endedAt: parts[3] };
  }

  /**
   * The request that sets the status of one preplan topic file. Use it as
   * `fetch(req.url, req)`.
   * @param {string} token the server's X-Sdlc-Token for this start
   * @param {string} repo repo root
   * @param {string} slug the topic slug
   * @param {string} status one of PREPLAN_STATUSES
   * @returns {{method: string, url: string, headers: object, body: string}|null}
   *   null when token, repo, slug, or status is ''
   */
  function preplanStatusRequest(token, repo, slug, status) {
    if (!token || !repo || !slug || !status) return null;
    return guardedPost(token, '/api/preplan-status', { repo: repo, slug: slug, status: status });
  }

  /**
   * The request that sets the status of one research file. Use it as
   * `fetch(req.url, req)`.
   * @param {string} token the server's X-Sdlc-Token for this start
   * @param {string} repo repo root
   * @param {string} slug the research file name without ".md"
   * @param {string} status one of RESEARCH_STATUS_MENU
   * @returns {{method: string, url: string, headers: object, body: string}|null}
   *   null when token, repo, slug, or status is ''
   */
  function researchStatusRequest(token, repo, slug, status) {
    if (!token || !repo || !slug || !status) return null;
    return guardedPost(token, '/api/research-status', { repo: repo, slug: slug, status: status });
  }

  /**
   * The request that deletes History rows of one repo. Use it as
   * `fetch(req.url, req)`.
   * @param {string} token the server's X-Sdlc-Token for this start
   * @param {string} repo repo root
   * @param {Array<{kind: string, branch: string, endedAt: string}>} rows the
   *   rows of this repo, one entry for each unique key
   * @returns {{method: string, url: string, headers: object, body: string}|null}
   *   null when token or repo is '' or rows is empty
   */
  function historyDeleteRequest(token, repo, rows) {
    if (!token || !repo || !Array.isArray(rows) || rows.length === 0) return null;
    return guardedPost(token, '/api/history-delete', {
      repo: repo,
      rows: rows.map(function (row) {
        return { kind: row.kind, branch: row.branch || '', endedAt: row.endedAt };
      }),
    });
  }

  /**
   * The request that dismisses one open wait that no pipeline shows (a lone
   * wait). Use it as `fetch(req.url, req)`. The click asks no question.
   * @param {string} token the server's X-Sdlc-Token for this start
   * @param {string} repo repo root
   * @param {{kind: string, sessionId: string, toolUseId?: string}} wait an
   *   entry of repo.loneWaits; toolUseId is '' for a permission wait
   * @returns {{method: string, url: string, headers: object, body: string}|null}
   *   null when token, repo, wait.kind, or wait.sessionId is ''
   */
  function waitDismissRequest(token, repo, wait) {
    if (!token || !repo || !wait || !wait.kind || !wait.sessionId) return null;
    return guardedPost(token, '/api/wait-dismiss', {
      repo: repo,
      kind: wait.kind,
      sessionId: wait.sessionId,
      toolUseId: wait.toolUseId || '',
    });
  }

  /**
   * Groups selected History rows by repo.
   * @param {Array<string>} keys the data-hist-pick values
   * @returns {Array<{repo: string, rows: Array<{kind: string, branch: string, endedAt: string}>}>}
   *   one entry for each repo in key order; a repeated key adds one row; a
   *   key with no four parts adds none
   */
  function historyPicksByRepo(keys) {
    var groups = [];
    var byRepo = new Map();
    var seen = new Set();
    (keys || []).forEach(function (key) {
      var parts = splitHistoryKey(key);
      if (!parts || seen.has(key)) return;
      seen.add(key);
      var group = byRepo.get(parts.repo);
      if (!group) {
        group = { repo: parts.repo, rows: [] };
        byRepo.set(parts.repo, group);
        groups.push(group);
      }
      group.rows.push({ kind: parts.kind, branch: parts.branch, endedAt: parts.endedAt });
    });
    return groups;
  }

  /**
   * The count of ship rows that lose their plan time in a delete: the
   * planPaired ship rows whose repo, branch and planEndedAt match a selected
   * plan row, and that are not selected themselves.
   * @param {{repos?: Array}} snapshot
   * @param {Array<string>} keys the data-hist-pick values of the selection
   * @returns {number}
   */
  function pairedShipCount(snapshot, keys) {
    var selected = new Set(keys || []);
    var plans = new Set();
    selected.forEach(function (key) {
      var parts = splitHistoryKey(key);
      if (parts && parts.kind === 'plan') plans.add(historyRowKey(parts.repo, parts));
    });
    if (plans.size === 0) return 0;
    var count = 0;
    ((snapshot && snapshot.repos) || []).forEach(function (repo) {
      ((repo && repo.history) || []).forEach(function (run) {
        if (!run || run.kind !== 'ship' || !run.planPaired || !run.planEndedAt) return;
        // The plan row has kind 'plan' and the end time that the ship row names.
        var planKey = historyRowKey(repo.root, { kind: 'plan', branch: run.branch, endedAt: run.planEndedAt });
        if (plans.has(planKey) && !selected.has(historyRowKey(repo.root, run))) count++;
      });
    });
    return count;
  }

  /**
   * The question of the confirm dialog before a History delete. '\n' is a
   * line break.
   * @param {number} count the selected rows
   * @param {number} paired the result of pairedShipCount
   * @returns {string} a last line names the ship rows that lose their plan time, when paired > 0
   */
  function historyDeleteQuestion(count, paired) {
    var noun = count === 1 ? '1 run' : count + ' runs';
    var text = 'Delete ' + noun + ' from the history?\n' +
      'This removes the rows from .sdlc-v2/history/runs.jsonl for good. The History tab and the run times lose them.';
    if (paired > 0) {
      text += '\n' + (paired === 1 ? '1 ship row loses its plan time.' : paired + ' ship rows lose their plan time.');
    }
    return text;
  }

  /**
   * The result text of a clear over several repos: the freed size of the
   * requests that returned 200, then one line for each other request.
   * @param {Array<{repo: string, status: number, body: *}>} results
   * @returns {string} 'Freed 2.0 MB.' plus a '<repo>: <message>' line for each failure
   */
  function clearResultText(results) {
    var freed = 0;
    var lines = [];
    (results || []).forEach(function (r) {
      if (!r) return;
      if (r.status === 200) {
        freed += r.body && typeof r.body.freedBytes === 'number' ? r.body.freedBytes : 0;
        return;
      }
      lines.push(r.repo + ': ' + errorText(r.body, 'Clear failed (HTTP ' + r.status + ').'));
    });
    return ['Freed ' + formatBytes(freed) + '.'].concat(lines).join('\n');
  }

  /**
   * @param {string} repoRoot
   * @param {string} worktree
   * @returns {string} '' for the main worktree, else its last path part
   */
  function worktreeLabel(repoRoot, worktree) {
    if (!worktree || worktree === repoRoot) return '';
    var parts = worktree.split('/').filter(function (part) {
      return part.length > 0;
    });
    return parts.length > 0 ? parts[parts.length - 1] : '';
  }

  // --- Step sections -------------------------------------------------------

  /**
   * A step gets a section only when it has sub-progress: a detail object, the
   * detailKind of a finished run whose detail is not loaded yet, or at least
   * one instruction record.
   * @param {{detail?: object, detailKind?: string, instructions?: Array}} step
   * @returns {boolean}
   */
  function hasSection(step) {
    return !!(step && (step.detail || step.detailKind || (step.instructions && step.instructions.length > 0)));
  }

  /**
   * @param {{detail?: {kind: string}, detailKind?: string}} step
   * @returns {string} the detail kind, else the detailKind, '' when the step has neither
   */
  function sectionKind(step) {
    if (!hasSection(step)) return '';
    return (step.detail && step.detail.kind) || step.detailKind || '';
  }

  function plural(n, one, many) {
    return n + ' ' + (n === 1 ? one : many);
  }

  function countCompleted(list) {
    var n = 0;
    for (var i = 0; i < list.length; i++) {
      if (list[i] && list[i].status === 'completed') n++;
    }
    return n;
  }

  /**
   * Counts of the fixes of a received-review step, by status.
   * @param {Array<{status: string}>} [items]
   * @returns {{total: number, fixed: number, fixing: number, queued: number, failed: number, deferred: number}}
   */
  function fixCounts(items) {
    var counts = { total: 0, fixed: 0, fixing: 0, queued: 0, failed: 0, deferred: 0 };
    (items || []).forEach(function (item) {
      if (!item) return;
      counts.total++;
      if (Object.prototype.hasOwnProperty.call(counts, item.status)) counts[item.status]++;
    });
    return counts;
  }

  /**
   * One-line summary of a step section. Queued tasks (planned, wave not
   * started) count in the task total; with no wave at all the summary is
   * the queued count. A dimensions section counts done dimensions against
   * the planned dimensions of the review plan when it has one. A guardrails
   * section reads the guardrail count. A
   * result section reads the text before the first colon of the result.
   * @param {{detail?: object}} step
   * @returns {string} '' when the step has no section or its detail is not loaded
   */
  function sectionMeta(step) {
    if (!hasSection(step) || !step.detail) return '';
    var d = step.detail;
    switch (d.kind) {
      case 'waves': {
        var waves = d.waves || [];
        var queued = d.queued || [];
        if (waves.length === 0) return queued.length + ' queued';
        var tasks = [];
        for (var i = 0; i < waves.length; i++) {
          tasks = tasks.concat(waves[i].tasks || []);
        }
        var counts = taskCounts(tasks);
        var text = counts.done + '/' + (counts.total + queued.length) + ' tasks done';
        return waves.length > 1 ? waves.length + ' waves · ' + text : text;
      }
      case 'dimensions': {
        var dims = d.dimensions || [];
        // The plan size when the review run planned dimensions, else the rows listed.
        var planned = d.reviewPlan && d.reviewPlan.dimensionsPlanned > 0 ? d.reviewPlan.dimensionsPlanned : dims.length;
        var dimText = countCompleted(dims) + '/' + planned + ' dimensions done';
        if (d.reviewTotals) dimText += ' · ' + plural(d.reviewTotals.found, 'finding', 'findings');
        return dimText;
      }
      case 'explorers': {
        var explorers = d.explorers || [];
        var total = 0;
        for (var j = 0; j < explorers.length; j++) total += explorers[j].total || 0;
        return plural(explorers.length, 'area', 'areas') + ' · ' + plural(total, 'finding', 'findings');
      }
      case 'rounds':
        return (d.rounds || []).length + ' of ' + (d.maxRounds || 0) + ' rounds';
      case 'findings': {
        var n = (d.findings || []).length;
        return n === 0 ? 'no findings' : plural(n, 'finding', 'findings');
      }
      case 'fixes': {
        var fixes = fixCounts(d.fixes);
        return fixes.fixed + '/' + fixes.total + ' fixed' + (fixes.fixing > 0 ? ' · ' + fixes.fixing + ' fixing' : '');
      }
      case 'guardrails':
        return plural((d.guardrails && d.guardrails.total) || 0, 'guardrail', 'guardrails');
      case 'result':
        // The text before the first colon: `nothing to commit: execute committed 2 wave commit(s)` gives `nothing to commit`.
        return String(d.result || '').split(':')[0].trim();
      case 'harden': {
        var hardenData = d.harden || {};
        var hardenEdits = hardenData.edits || [];
        var hardenHeld = hardenData.held || [];
        var hardenText = plural(hardenEdits.length, 'edit', 'edits');
        return hardenHeld.length > 0 ? hardenText + ' · ' + hardenHeld.length + ' held back' : hardenText;
      }
      default:
        return '';
    }
  }

  /**
   * A section takes a full row when it holds its own columns: waves (with 0,
   * 1, or more waves, so an execute tile has the same width in every run),
   * explorers, or review rounds.
   * @param {{kind: string}} detail
   * @returns {boolean}
   */
  function isWideSection(detail) {
    if (!detail) return false;
    if (detail.kind === 'waves') return true;
    return detail.kind === 'explorers' || detail.kind === 'rounds' || detail.kind === 'fixes' || detail.kind === 'dimensions' || detail.kind === 'harden';
  }

  /**
   * How many columns of at least `minColumn` px fit in `width` px.
   * @param {number} width
   * @param {number} minColumn
   * @param {number} gap
   * @returns {number} 1 or more
   */
  function columnCount(width, minColumn, gap) {
    if (!(width > 0)) return 1;
    return Math.max(1, Math.floor((width + gap) / (minColumn + gap)));
  }

  /**
   * Splits cards into `count` columns of near equal height: the tallest card
   * goes first, and each card goes to the shortest column. Inside a column the
   * cards keep their source order.
   * @param {Array<number>} heights card heights, gap included
   * @param {number} count
   * @returns {Array<Array<number>>} the card indexes of each column
   */
  function balanceColumns(heights, count) {
    var columns = [];
    var sums = [];
    for (var c = 0; c < count; c++) {
      columns.push([]);
      sums.push(0);
    }
    var order = heights
      .map(function (h, i) {
        return i;
      })
      .sort(function (a, b) {
        return heights[b] - heights[a] || a - b;
      });
    order.forEach(function (i) {
      var shortest = 0;
      for (var k = 1; k < count; k++) {
        if (sums[k] < sums[shortest]) shortest = k;
      }
      columns[shortest].push(i);
      sums[shortest] += heights[i];
    });
    columns.forEach(function (column) {
      column.sort(function (a, b) {
        return a - b;
      });
    });
    return columns;
  }

  function firstIndex(steps, match) {
    for (var i = 0; i < steps.length; i++) {
      if (match(steps[i])) return i;
    }
    return -1;
  }

  /**
   * The station selected on first view: the first running step, else the
   * first failed step, else the first step with a section, else 0.
   * @param {Array<{status: string, detail?: object}>} steps
   * @returns {number}
   */
  function defaultStationIndex(steps) {
    var list = steps || [];
    var checks = [
      function (s) {
        return s && s.status === 'in_progress';
      },
      function (s) {
        return s && s.status === 'failed';
      },
      hasSection,
    ];
    for (var i = 0; i < checks.length; i++) {
      var index = firstIndex(list, checks[i]);
      if (index !== -1) return index;
    }
    return 0;
  }

  /**
   * Tiles of a pipeline block: one for each step with a section, one for
   * the issues when there are any, one for the session when there is one.
   * @param {{steps?: Array, issues?: Array, issueCount?: number}} pipeline
   * @param {object|null} session
   * @returns {number}
   */
  function tileCount(pipeline, session) {
    var steps = (pipeline && pipeline.steps) || [];
    var n = 0;
    for (var i = 0; i < steps.length; i++) {
      if (hasSection(steps[i])) n++;
    }
    if (issueTotal(pipeline) > 0) n++;
    if (session) n++;
    return n;
  }

  /**
   * Returns run.issueCount when it is a number, else the length of run.issues.
   * A finished run of the page snapshot has an empty issues list until its
   * detail loads, so its count comes from issueCount.
   * @param {{issues?: Array, issueCount?: number}|null|undefined} run
   * @returns {number} 0 for a null or undefined run
   */
  function issueTotal(run) {
    if (!run) return 0;
    if (typeof run.issueCount === 'number') return run.issueCount;
    return (run.issues || []).length;
  }

  /**
   * Compares two pipelines by start time, newest first. A pipeline with an
   * empty or unreadable startedAt sorts after every pipeline that has one.
   * @param {{startedAt?: string}} a
   * @param {{startedAt?: string}} b
   * @returns {number} negative when a comes first, positive when b comes
   *   first, 0 when both have the same start time or neither has one
   */
  function compareStartedDesc(a, b) {
    var timeA = parseTime(a && a.startedAt);
    var timeB = parseTime(b && b.startedAt);
    if (!timeA && !timeB) return 0;
    if (!timeA) return 1;
    if (!timeB) return -1;
    return timeB.getTime() - timeA.getTime();
  }

  /**
   * Feed order: 5 groups — waiting for a person (attention), running,
   * failed, stalled, completed. Inside a group the newest startedAt comes
   * first, an empty startedAt comes last, and equal pipelines keep their
   * input order. The pipeline objects are the input objects, not copies.
   * @param {Array<{status: string, attention?: object, startedAt?: string}>} pipelines
   * @returns {Array} a new array
   */
  function feedOrder(pipelines) {
    var RANK = { running: 1, failed: 2, stalled: 3, completed: 4 };
    function rank(p) {
      return p && p.attention ? 0 : RANK[p && p.status] || 1;
    }
    return (pipelines || [])
      .map(function (p, i) {
        return { p: p, i: i };
      })
      .sort(function (a, b) {
        return rank(a.p) - rank(b.p) || compareStartedDesc(a.p, b.p) || a.i - b.i;
      })
      .map(function (x) {
        return x.p;
      });
  }

  /**
   * @param {{status: string}} pipeline
   * @returns {boolean} true when the block starts collapsed
   */
  function defaultCollapsed(pipeline) {
    return COLLAPSE_FINISHED && !!pipeline && pipeline.status === 'completed';
  }

  // --- Execute and review details ------------------------------------------

  /**
   * Commit state of one wave. A wave that has not started (status
   * `pending`) has no commit state, whatever commitWaves says. Otherwise
   * only commitWaves === false means "off"; an absent value behaves as on.
   * "due" needs at least one task, all done.
   * @param {{status?: string, committedSha?: string, tasks?: Array}} wave
   * @param {boolean|undefined} commitWaves
   * @returns {string} '' | 'off' | 'committed' | 'due' | 'not-committed'
   */
  function waveCommitState(wave, commitWaves) {
    if (wave && wave.status === 'pending') return '';
    if (commitWaves === false) return 'off';
    if (wave && wave.committedSha) return 'committed';
    var counts = taskCounts((wave && wave.tasks) || []);
    if (counts.total > 0 && counts.done === counts.total) return 'due';
    return 'not-committed';
  }

  /**
   * @param {Array<{status: string}>} tasks
   * @returns {{done: number, total: number}} done counts completed tasks
   */
  function taskCounts(tasks) {
    var list = tasks || [];
    return { done: countCompleted(list), total: list.length };
  }

  /**
   * @param {{found: number, fixed: number, deferred: number, unaccounted: number}} t
   * @returns {string}
   */
  function reviewTotalsText(t) {
    if (!t) return '';
    return (
      plural(t.found, 'finding', 'findings') +
      ' · ' + t.fixed + ' fixed · ' + t.deferred + ' deferred · ' + t.unaccounted + ' unaccounted'
    );
  }

  /**
   * The run totals line of a review plan: how many waves and dimensions ran
   * out of those planned, and how many never started.
   * @param {{wavesPlanned: number, wavesRun: number, dimensionsPlanned: number, dimensionsRun: number, neverStarted: number}} p
   * @returns {string} '' when there is no plan
   */
  function reviewPlanText(p) {
    if (!p) return '';
    return (
      'waves ' + p.wavesRun + '/' + p.wavesPlanned + ' run · dimensions ' +
      p.dimensionsRun + '/' + p.dimensionsPlanned + ' run · ' + p.neverStarted + ' never started'
    );
  }

  /**
   * @param {{total: number}} explorer
   * @param {number} shown findings already listed
   * @returns {number} findings not listed, never below 0
   */
  function explorerMore(explorer, shown) {
    var total = (explorer && explorer.total) || 0;
    return Math.max(0, total - (shown || 0));
  }

  // --- Labels ---------------------------------------------------------------

  /**
   * @param {string} kind pipeline kind
   * @returns {string} 'exec' for execute, else the kind unchanged
   */
  function kindLabel(kind) {
    return KIND_LABELS[kind] || kind;
  }

  /**
   * @param {string} name ship step name
   * @returns {string} the short station label, else the name unchanged
   */
  function stationLabel(name) {
    return Object.prototype.hasOwnProperty.call(STATION_LABELS, name) ? STATION_LABELS[name] : name;
  }

  /**
   * @param {boolean} anyOpen true when any detail is open
   * @returns {string}
   */
  function toggleAllLabel(anyOpen) {
    return anyOpen ? 'Collapse all details' : 'Expand all details';
  }

  /**
   * @param {string} sev issue severity
   * @returns {string} color token; unknown severities get 'rail'
   */
  function severityTone(sev) {
    return SEVERITY_TONES[sev] || 'rail';
  }

  /**
   * The order to show a list of items with a severity: highest first. Items
   * with the same severity keep the order of the list. The result holds the
   * positions in the list, not the items, because the detail key of a row
   * uses the position in the list.
   * @param {Array<{severity?: string}>} items
   * @returns {Array<number>} positions in items, highest severity first
   */
  function severityOrder(items) {
    var list = items || [];
    var rank = function (i) {
      var sev = list[i] && list[i].severity;
      return Object.prototype.hasOwnProperty.call(SEVERITY_RANK, sev) ? SEVERITY_RANK[sev] : 5;
    };
    var order = list.map(function (_, i) {
      return i;
    });
    order.sort(function (a, b) {
      return rank(a) - rank(b) || a - b;
    });
    return order;
  }

  /**
   * @param {{file?: string, line?: string, ref?: string}} issue
   * @returns {string} 'file:line', 'file', the ref, or ''
   */
  function issueLocation(issue) {
    if (!issue) return '';
    if (issue.file) return issue.line ? issue.file + ':' + issue.line : issue.file;
    return issue.ref || '';
  }

  /**
   * @param {string} outcome history_record outcome
   * @returns {string}
   */
  function outcomeGlyph(outcome) {
    return OUTCOME_GLYPHS[outcome] || '·';
  }

  /**
   * @param {string} id
   * @returns {string} the first 8 characters plus '…' when longer
   */
  function shortId(id) {
    if (!id) return '';
    return id.length > 8 ? id.slice(0, 8) + '…' : id;
  }

  // --- Repo chips and counts -------------------------------------------------

  /**
   * @param {Array<{root: string, name: string, pipelines?: Array}>} repos
   * @returns {Array<{root: string, name: string, count: number, hasFail: boolean}>}
   *   one chip for each repo, in snapshot order
   */
  function repoChips(repos) {
    return (repos || []).map(function (repo) {
      var pipelines = repo.pipelines || [];
      return {
        root: repo.root,
        name: repo.name,
        count: pipelines.length,
        hasFail: pipelines.some(function (p) {
          return p && p.status === 'failed';
        }),
      };
    });
  }

  /**
   * An empty (or missing) scope means every repo is in scope.
   * @param {Set<string>} scope selected repo roots
   * @param {string} root
   * @returns {boolean}
   */
  function inScope(scope, root) {
    if (!scope || scope.size === 0) return true;
    return scope.has(root);
  }

  /**
   * Tab counts over the repos in scope. Activity is learnings plus
   * deferred items.
   * @param {Array} repos
   * @param {Set<string>} scope
   * @returns {{pipelines: number, activity: number, history: number, preplans: number, research: number}}
   */
  function scopedCounts(repos, scope) {
    var counts = { pipelines: 0, activity: 0, history: 0, preplans: 0, research: 0 };
    (repos || []).forEach(function (repo) {
      if (!inScope(scope, repo.root)) return;
      counts.pipelines += (repo.pipelines || []).length;
      counts.activity += (repo.learnings || []).length + (repo.deferred || []).length;
      counts.history += (repo.history || []).length;
      counts.preplans += (repo.preplans || []).length;
      counts.research += (repo.research || []).length;
    });
    return counts;
  }

  /**
   * Header counts over all repos; the repo filter does not apply. The
   * running, stalled, and failed counts follow the pipeline status. The
   * waiting count is the number of pipelines that have an attention plus the
   * number of lone waits.
   * @param {Array} repos
   * @returns {{running: number, stalled: number, failed: number, waiting: number}}
   */
  function headerCounts(repos) {
    var counts = { running: 0, stalled: 0, failed: 0, waiting: 0 };
    (repos || []).forEach(function (repo) {
      (repo.pipelines || []).forEach(function (p) {
        if (!p) return;
        if (p.status === 'running' || p.status === 'stalled' || p.status === 'failed') {
          counts[p.status]++;
        }
        if (p.attention) counts.waiting++;
      });
      counts.waiting += (repo.loneWaits || []).length;
    });
    return counts;
  }

  /**
   * Browser tab title. A leading "(N) " shows the number of pipelines and
   * lone waits that wait for a person in the given repos; with none, the
   * title is base.
   * @param {string} base title without a count
   * @param {Array} repos the repos in scope
   * @returns {string}
   */
  function pageTitle(base, repos) {
    var waiting = 0;
    (repos || []).forEach(function (repo) {
      (repo.pipelines || []).forEach(function (p) {
        if (p && p.attention) waiting++;
      });
      waiting += (repo.loneWaits || []).length;
    });
    return waiting > 0 ? '(' + waiting + ') ' + base : base;
  }

  // --- Time ------------------------------------------------------------------

  /**
   * @param {number} ms
   * @returns {string} '26s', '12m', or '1h 02m'; '' for a bad value
   */
  function formatDuration(ms) {
    if (typeof ms !== 'number' || !isFinite(ms) || ms < 0) return '';
    var seconds = Math.floor(ms / 1000);
    if (seconds < 60) return seconds + 's';
    var minutes = Math.floor(seconds / 60);
    if (minutes < 60) return minutes + 'm';
    var hours = Math.floor(minutes / 60);
    var rest = minutes % 60;
    return hours + 'h ' + (rest < 10 ? '0' : '') + rest + 'm';
  }

  /**
   * Like formatDuration, but shows seconds below 1 hour. From 1 hour and
   * for a bad value it returns what formatDuration returns.
   * @param {number} ms
   * @returns {string} '26s', '4m 12s', '1h 03m'; '' for a bad value
   */
  function formatElapsed(ms) {
    if (typeof ms !== 'number' || !isFinite(ms) || ms < 0 || ms >= 3600000) return formatDuration(ms);
    var s = Math.floor(ms / 1000);
    return s < 60 ? s + 's' : Math.floor(s / 60) + 'm ' + (s % 60) + 's';
  }

  function dateParts(date, tz) {
    var formatter = new Intl.DateTimeFormat('en-US', {
      timeZone: tz,
      month: 'numeric',
      day: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
    });
    var parts = {};
    formatter.formatToParts(date).forEach(function (part) {
      parts[part.type] = part.value;
    });
    return parts;
  }

  function parseTime(iso) {
    if (!iso) return null;
    var date = new Date(iso);
    return isNaN(date.getTime()) ? null : date;
  }

  /**
   * @param {string} iso timestamp
   * @param {string} tz IANA time zone, for example 'UTC'
   * @returns {string} 'HH:MM' in tz; '' for a bad timestamp
   */
  function clockLabel(iso, tz) {
    var date = parseTime(iso);
    if (!date) return '';
    var parts = dateParts(date, tz);
    return parts.hour + ':' + parts.minute;
  }

  /**
   * Under 60 s 'just now', under 60 min 'Nm ago', under 24 h 'Nh ago',
   * else 'Mon D HH:MM' in tz. A time in the future reads 'just now'.
   * @param {string} iso timestamp
   * @param {Date|number} now
   * @param {string} tz IANA time zone, for example 'UTC'
   * @returns {string} '' for a bad timestamp
   */
  function relativeWhen(iso, now, tz) {
    var date = parseTime(iso);
    if (!date) return '';
    var diff = (typeof now === 'number' ? now : now.getTime()) - date.getTime();
    if (diff < 60e3) return 'just now';
    if (diff < 3600e3) return Math.floor(diff / 60e3) + 'm ago';
    if (diff < 86400e3) return Math.floor(diff / 3600e3) + 'h ago';
    return dateLabel(iso, tz);
  }

  /**
   * @param {string} iso timestamp
   * @param {string} [tz] IANA time zone; the local zone when absent
   * @returns {string} 'Mon D HH:MM' in tz; '' for a bad timestamp
   */
  function dateLabel(iso, tz) {
    var date = parseTime(iso);
    if (!date) return '';
    var parts = dateParts(date, tz);
    return MONTHS[Number(parts.month) - 1] + ' ' + parts.day + ' ' + parts.hour + ':' + parts.minute;
  }

  // --- Sessions, keys, navigation ----------------------------------------------

  /**
   * The session of a pipeline: the one whose id is the pipeline sessionId,
   * else the same-branch session with the newest lastSeen (ISO strings sort
   * in time order), else null.
   * @param {{sessionId?: string, branch?: string}} pipeline
   * @param {Array<{id: string, branch: string, lastSeen: string}>} sessions
   * @returns {object|null}
   */
  function pickSession(pipeline, sessions) {
    var list = sessions || [];
    if (!pipeline) return null;
    if (pipeline.sessionId) {
      for (var i = 0; i < list.length; i++) {
        if (list[i].id === pipeline.sessionId) return list[i];
      }
    }
    var best = null;
    for (var j = 0; j < list.length; j++) {
      var s = list[j];
      if (!pipeline.branch || s.branch !== pipeline.branch) continue;
      if (!best || (s.lastSeen || '') > (best.lastSeen || '')) best = s;
    }
    return best;
  }

  /**
   * Arrow keys move one tab and wrap; Home and End go to the ends; any other
   * key keeps the index.
   * @param {number} index
   * @param {string} key KeyboardEvent.key
   * @param {number} count number of tabs
   * @returns {number}
   */
  function nextTabIndex(index, key, count) {
    if (count <= 0) return index;
    switch (key) {
      case 'ArrowLeft':
        return (index - 1 + count) % count;
      case 'ArrowRight':
        return (index + 1) % count;
      case 'Home':
        return 0;
      case 'End':
        return count - 1;
      default:
        return index;
    }
  }

  /**
   * @param {{root: string}} repo
   * @param {{id: string}} pipeline
   * @returns {string} repo root and pipeline id, joined by a newline
   */
  function pipelineKey(repo, pipeline) {
    return repo.root + '\n' + pipeline.id;
  }

  /**
   * @param {string} key a pipelineKey value
   * @param {string} name step name, or 'issues' or 'session'
   * @returns {string}
   */
  function sectionKey(key, name) {
    return key + '/' + name;
  }

  // The form of a T3 thread id. It is the text of ThreadIDPattern in internal/t3/t3.go.
  var THREAD_RE = /^[A-Za-z0-9._-]{1,128}$/;

  // How many characters of a thread id the page shows.
  var THREAD_SHORT_LEN = 8;

  function decodeHashPart(text) {
    try {
      return decodeURIComponent(text);
    } catch (e) {
      // Keep the raw text when it is not valid URI encoding.
      return text;
    }
  }

  // The thread id of the query part of a hash ('thread=<id>&...'), or null
  // when the part has no thread key or the id has a bad form.
  function threadOfQuery(query) {
    var pairs = query.split('&');
    for (var i = 0; i < pairs.length; i++) {
      var eq = pairs[i].indexOf('=');
      if (eq === -1 || decodeHashPart(pairs[i].slice(0, eq)) !== 'thread') continue;
      var id = decodeHashPart(pairs[i].slice(eq + 1));
      return THREAD_RE.test(id) ? id : null;
    }
    return null;
  }

  /**
   * '#<tab>' selects a tab when the name is in tabs. '#<pipeline id>/<n>'
   * selects a pipeline and station n; '#<pipeline id>' a pipeline only. A
   * part after the last '/' that is not a whole number stays in the id.
   * A '?' ends the part above; the part after it may hold 'thread=<id>'.
   * A tab result always has thread (null when the hash has none or the id has
   * a bad form). A pipeline result has thread only when the hash holds a good id.
   * @param {string} hash location.hash
   * @param {Array<string>} tabs
   * @returns {{tab: string, thread: (string|null)}|{pipelineId: string, station: (number|null), thread?: string}|null}
   */
  function parseHash(hash, tabs) {
    var raw = (hash || '').replace(/^#/, '');
    var mark = raw.indexOf('?');
    var thread = mark === -1 ? null : threadOfQuery(raw.slice(mark + 1));
    var base = decodeHashPart(mark === -1 ? raw : raw.slice(0, mark));
    if (!base) return null;
    if ((tabs || []).indexOf(base) !== -1) return { tab: base, thread: thread };
    var target;
    var slash = base.lastIndexOf('/');
    if (slash > 0 && /^\d+$/.test(base.slice(slash + 1))) {
      target = { pipelineId: base.slice(0, slash), station: Number(base.slice(slash + 1)) };
    } else {
      target = { pipelineId: base, station: null };
    }
    if (thread) target.thread = thread;
    return target;
  }

  /**
   * @param {{t3ThreadId?: string}} pipeline
   * @param {string|null} thread the thread filter; empty means no filter
   * @returns {boolean} true when the pipeline belongs to the thread, or no filter is set
   */
  function inThread(pipeline, thread) {
    return !thread || pipeline.t3ThreadId === thread;
  }

  /**
   * @param {string} id a thread id
   * @returns {string} the first THREAD_SHORT_LEN characters
   */
  function threadShort(id) {
    return (id || '').slice(0, THREAD_SHORT_LEN);
  }

  // --- Detail viewer keys and items ------------------------------------------------

  /**
   * The key of one item the detail viewer can open. The key is the same for
   * the same item in every snapshot, so the page can read the item again
   * after a rebuild and put the focus back on its row. A kind uses only the
   * fields its key needs; other fields are ignored.
   *   deferred: 'deferred:<item.id>'
   *   issue:    'issue:<where.pipeline>:<where.index>'
   *   learning: 'learning:<item.id>'. An edit can change the heading, so it is not in the key
   *   repeat:   'repeat:<item.id>', a later item of the group of a deferred item or a learning
   *   finding:  'finding:<where.pipeline>:<where.dimension>:<where.index>'
   *   queue-row: 'queue-row:<where.pipeline>:<where.index>'
   * A key is built, never parsed: an id can hold ':'. Use
   * detailItem to find the item of a key.
   * @param {string} kind 'deferred' | 'issue' | 'learning' | 'repeat' | 'finding' | 'queue-row'
   * @param {object} [item] the snapshot item (deferred and learning), or {id} (repeat)
   * @param {{pipeline?: string, dimension?: string, index?: number}} [where]
   *   pipeline id, review dimension name, and row index in its list
   *   (issue, finding and queue-row). A standalone review step is one dimension, so
   *   its step name is the dimension name.
   * @returns {string} '' for an unknown kind or a missing key field
   */
  function detailKey(kind, item, where) {
    var it = item || {};
    var at = where || {};
    var hasIndex = at.index !== undefined && at.index !== null && at.index !== '';
    switch (kind) {
      case 'deferred':
      case 'learning':
      case 'repeat':
        return it.id ? kind + ':' + it.id : '';
      case 'issue':
        return at.pipeline && hasIndex ? 'issue:' + at.pipeline + ':' + at.index : '';
      case 'finding':
        return at.pipeline && at.dimension && hasIndex
          ? 'finding:' + at.pipeline + ':' + at.dimension + ':' + at.index
          : '';
      case 'queue-row':
        return at.pipeline && hasIndex ? 'queue-row:' + at.pipeline + ':' + at.index : '';
      default:
        return '';
    }
  }

  function textOf(value) {
    return value === undefined || value === null ? '' : String(value);
  }

  // [label, value] pairs without the empty values.
  function metaRows(pairs) {
    var rows = [];
    for (var i = 0; i < pairs.length; i++) {
      var value = textOf(pairs[i][1]);
      if (value !== '') rows.push([pairs[i][0], value]);
    }
    return rows;
  }

  // 'head: tail'; just the part that is not empty; else fallback.
  function joinTitle(head, tail, fallback) {
    if (head && tail) return head + ': ' + tail;
    return head || tail || fallback;
  }

  // The other items of the group of row, as links of the viewer. openId is the
  // id of the open item. The list of a repeat starts with the root item.
  function groupLinks(kind, row, openId) {
    var links = (row.repeatIds || []).map(function (id) {
      return { id: id, key: detailKey('repeat', { id: id }), root: false, current: id === openId };
    });
    if (openId !== row.id) links.unshift({ id: row.id, key: detailKey(kind, row), root: true, current: false });
    return links;
  }

  // A repeat of the group of row. The snapshot holds only its id: the page
  // fills the text and the other fields from /api/item.
  function repeatItem(root, kind, row, id) {
    return {
      kind: kind,
      id: id,
      repo: root,
      title: 'Repeat ' + id,
      text: '',
      meta: repeatMeta(row.id, {}),
      repeatOf: row.id,
      links: groupLinks(kind, row, id),
    };
  }

  /**
   * The metadata of a repeat in the detail viewer.
   * @param {string} rootId the id of the root item
   * @param {object} fields the fields of GET /api/item, {} before the read
   * @returns {Array<Array<string>>} [label, value] pairs without the empty values
   */
  function repeatMeta(rootId, fields) {
    return metaRows([['Repeat of', rootId]].concat(itemMeta(fields)));
  }

  // The [label, value] pairs of the read-only fields of an item.
  function itemMeta(d) {
    return [
      ['Created', d.created],
      ['Source', d.source],
      ['Severity', d.severity],
      ['File', d.file],
      ['Line', d.line > 0 ? d.line : ''],
      ['Reason', d.reason],
    ];
  }

  function deferredItem(root, d) {
    return {
      kind: 'deferred',
      id: d.id,
      repo: root,
      title: d.priority ? d.id + ' (' + d.priority + ')' : d.id,
      text: textOf(d.description),
      meta: metaRows(itemMeta(d)),
      links: groupLinks('deferred', d, d.id),
    };
  }

  function issueItem(root, issue) {
    return {
      kind: 'issue',
      repo: root,
      title: joinTitle(issue.severity, issue.source, 'issue'),
      text: textOf(issue.text),
      meta: metaRows([
        ['Source', issue.source],
        ['Severity', issue.severity],
        ['File', issue.file],
        ['Line', issue.line],
        ['Ref', issue.ref],
      ]),
    };
  }

  // The text of a learning is empty: the page fills it from /api/item.
  function learningItem(root, learning) {
    return {
      kind: 'learning',
      id: learning.id,
      repo: root,
      title: learning.heading,
      text: '',
      meta: metaRows([['Date', learning.date]]),
      links: groupLinks('learning', learning, learning.id),
    };
  }

  function findingItem(root, pipelineId, dimension, finding) {
    return {
      kind: 'finding',
      repo: root,
      title: joinTitle(finding.severity, issueLocation({ file: finding.file, line: finding.line }), 'finding'),
      text: textOf(finding.text),
      meta: metaRows([
        ['Pipeline', pipelineId],
        ['Dimension', dimension],
        ['Severity', finding.severity],
      ]),
    };
  }

  function queueRowItem(root, pipelineId, row) {
    return {
      kind: 'queue-row',
      repo: root,
      title: joinTitle(row.severity, issueLocation({ file: row.file, line: row.line }), 'finding'),
      text: textOf(row.text),
      meta: metaRows([
        ['Pipeline', pipelineId],
        ['Title', row.title],
        ['Status', row.status],
        ['Origin', row.origin],
        ['Dimension', row.dimension],
      ]),
    };
  }

  // The finding of `list` whose key is `key`, as a viewer item, else null.
  function matchFinding(root, pipeline, dimension, list, key) {
    var rows = list || [];
    for (var i = 0; i < rows.length; i++) {
      if (!rows[i]) continue;
      if (detailKey('finding', null, { pipeline: pipeline.id, dimension: dimension, index: i }) === key) {
        return findingItem(root, pipeline.id, dimension, rows[i]);
      }
    }
    return null;
  }

  function findInPipeline(root, pipeline, key) {
    var issues = pipeline.issues || [];
    for (var i = 0; i < issues.length; i++) {
      if (issues[i] && detailKey('issue', null, { pipeline: pipeline.id, index: i }) === key) {
        return issueItem(root, issues[i]);
      }
    }
    var steps = pipeline.steps || [];
    for (var s = 0; s < steps.length; s++) {
      var detail = steps[s] && steps[s].detail;
      if (!detail) continue;
      var hit = null;
      var queueRows = (detail.reviewQueue && detail.reviewQueue.rows) || [];
      for (var q = 0; q < queueRows.length && !hit; q++) {
        if (detailKey('queue-row', null, { pipeline: pipeline.id, index: q }) === key) {
          hit = queueRowItem(root, pipeline.id, queueRows[q]);
        }
      }
      if (detail.kind === 'findings') {
        hit = matchFinding(root, pipeline, steps[s].name, detail.findings, key);
      } else if (detail.kind === 'dimensions') {
        var dims = detail.dimensions || [];
        for (var d = 0; d < dims.length && !hit; d++) {
          if (dims[d]) hit = matchFinding(root, pipeline, dims[d].name, dims[d].findingItems, key);
        }
      }
      if (hit) return hit;
    }
    return null;
  }

  // The item of rows, or the repeat of one of its groups, whose key is key.
  function findInItems(root, kind, rows, build, key) {
    for (var i = 0; i < rows.length; i++) {
      if (!rows[i]) continue;
      if (detailKey(kind, rows[i]) === key) return build(root, rows[i]);
      var repeatIds = rows[i].repeatIds || [];
      for (var r = 0; r < repeatIds.length; r++) {
        if (detailKey('repeat', { id: repeatIds[r] }) === key) return repeatItem(root, kind, rows[i], repeatIds[r]);
      }
    }
    return null;
  }

  function findInRepo(repo, key) {
    var item = findInItems(repo.root, 'deferred', repo.deferred || [], deferredItem, key) ||
      findInItems(repo.root, 'learning', repo.learnings || [], learningItem, key);
    if (item) return item;
    var pipelines = repo.pipelines || [];
    for (var k = 0; k < pipelines.length; k++) {
      var hit = pipelines[k] ? findInPipeline(repo.root, pipelines[k], key) : null;
      if (hit) return hit;
    }
    return null;
  }

  /**
   * Reads the item of a detail key again from a snapshot. The lookup builds
   * the key of each candidate with detailKey and compares it, so the key is
   * never parsed. The first match in snapshot order wins.
   * @param {{repos?: Array}} snapshot
   * @param {string} key a detailKey value
   * @param {string} [root] search only the repo with this root. Two clones of
   *   one repo hold items with the same id.
   * @returns {{kind: string, repo: string, title: string, text: string, meta: Array<Array<string>>,
   *   id?: string, repeatOf?: string, links?: Array<{id: string, key: string, root: boolean, current: boolean}>}|null}
   *   repo is the root of the repo that holds the item. meta is a list of
   *   [label, value] pairs without the empty values. A deferred item, a
   *   learning and a repeat have an id and links, the other items of the
   *   group. null when the key is empty or the item is gone.
   */
  function detailItem(snapshot, key, root) {
    if (!key) return null;
    var repos = (snapshot && snapshot.repos) || [];
    for (var i = 0; i < repos.length; i++) {
      var hit = repos[i] && (!root || repos[i].root === root) ? findInRepo(repos[i], key) : null;
      if (hit) return hit;
    }
    return null;
  }

  // --- Storage -----------------------------------------------------------------

  /**
   * @param {{getItem: function(string): (string|null)}} storage
   * @returns {string} the saved tab; 'pipelines' for an unknown value or an error
   */
  function loadTab(storage) {
    try {
      var value = storage.getItem(TAB_KEY);
      return TAB_NAMES.indexOf(value) !== -1 ? value : TAB_NAMES[0];
    } catch (e) {
      return TAB_NAMES[0];
    }
  }

  /**
   * @param {{setItem: function(string, string): void}} storage
   * @param {string} tab
   * @returns {void}
   */
  function saveTab(storage, tab) {
    try {
      storage.setItem(TAB_KEY, tab);
    } catch (e) {
      // Storage can be unavailable (private mode, quota) — the tab is a
      // convenience, not a requirement.
    }
  }

  /**
   * @param {{getItem: function(string): (string|null)}} storage
   * @returns {Set<string>} selected repo roots; empty on any error
   */
  function loadRepoFilter(storage) {
    try {
      var raw = storage.getItem(REPO_FILTER_KEY);
      if (!raw) return new Set();
      var parsed = JSON.parse(raw);
      if (!Array.isArray(parsed)) return new Set();
      return new Set(parsed);
    } catch (e) {
      return new Set();
    }
  }

  /**
   * @param {{setItem: function(string, string): void}} storage
   * @param {Set<string>} set selected repo roots
   * @returns {void}
   */
  function saveRepoFilter(storage, set) {
    try {
      storage.setItem(REPO_FILTER_KEY, JSON.stringify(Array.from(set)));
    } catch (e) {
      // Storage can be unavailable (private mode, quota) — the filter is a
      // convenience, not a requirement.
    }
  }

  // --- History filter and sort ---------------------------------------------------

  // The outcomes of the History filter that always have a chip, in chip order.
  var HISTORY_OUTCOMES = ['success', 'failure', 'partial'];

  /**
   * The filter and sort state of a new page. A data refresh keeps the state;
   * a page load starts from here again.
   * @returns {{historyOutcome: string, historySort: null, preplanStatus: string, preplanSort: null, deferredPriority: string, deferredSeverity: string,
   *   itemPicked: Object<string, boolean>}} itemPicked is the selection of the
   *   Activity tab: itemPickKey -> true
   */
  function defaultUi() {
    return {
      historyOutcome: 'all',
      historySort: null,
      preplanStatus: 'all',
      preplanSort: null,
      deferredPriority: 'all',
      deferredSeverity: 'all',
      itemPicked: {},
    };
  }

  /**
   * The count of each outcome chip of the History tab.
   * @param {Array<{outcome?: string}>} runs
   * @returns {Object<string, number>} all, success, failure, partial, then each
   *   other outcome of the runs in the order of first use
   */
  function historyOutcomeCounts(runs) {
    var list = runs || [];
    var counts = { all: list.length };
    HISTORY_OUTCOMES.forEach(function (name) {
      counts[name] = 0;
    });
    list.forEach(function (run) {
      var outcome = run && run.outcome;
      if (!outcome || outcome === 'all') return;
      counts[outcome] = Object.prototype.hasOwnProperty.call(counts, outcome) ? counts[outcome] + 1 : 1;
    });
    return counts;
  }

  /**
   * @param {Array<{outcome?: string}>} runs
   * @param {string} outcome an outcome, or 'all'
   * @returns {Array} a new array: the runs with this outcome, or every run for 'all'
   */
  function filterHistory(runs, outcome) {
    var list = runs || [];
    if (!outcome || outcome === 'all') return list.slice();
    return list.filter(function (run) {
      return run && run.outcome === outcome;
    });
  }

  // The first direction of a new Preplans sort control. A key that is not here starts with 'desc'.
  var PREPLAN_SORT_FIRST = { repo: 'asc' };

  /**
   * The sort after a click on a sort control. A new control starts with the
   * direction in firstDirs, else with the largest value first. A click on the
   * active control flips its order.
   * @param {{key: string, dir: string}|null} sort
   * @param {string} key finished | plan | ship | total, or a Preplans key
   * @param {Object<string,string>} [firstDirs] first direction by key; 'desc' for a key that is not in it
   * @returns {{key: string, dir: string}}
   */
  function nextHistorySort(sort, key, firstDirs) {
    if (sort && sort.key === key) return { key: key, dir: sort.dir === 'desc' ? 'asc' : 'desc' };
    return { key: key, dir: (firstDirs && firstDirs[key]) || 'desc' };
  }

  // The sort value of a run by sort key, or null when the run has none.
  var HISTORY_SORT_VALUES = {
    finished: function (run) {
      var t = Date.parse(run && run.endedAt);
      return isNaN(t) ? null : t;
    },
    // Go sends 0 for an unknown duration.
    total: function (run) {
      var ms = run && run.totalMs;
      return typeof ms === 'number' && isFinite(ms) && ms > 0 ? ms : null;
    },
    // The plan and ship values are the values of the cells (historyCells).
    plan: function (run) {
      return positiveMs(historyCells(run).planMs);
    },
    ship: function (run) {
      return positiveMs(historyCells(run).shipMs);
    },
  };

  /**
   * @param {Array} list
   * @param {{key: string, dir: string}|null} sort
   * @param {Object<string, function(*): (number|string|null)>} values the sort value by key; null goes last in both orders
   * @param {string|null} defaultKey the key when sort is null or unknown; null keeps the list order
   * @returns {Array} a new array; equal items keep their order (Array.prototype.sort is stable)
   */
  function sortBy(list, sort, values, defaultKey) {
    var key = sort && values[sort.key] ? sort.key : defaultKey;
    if (!key) return (list || []).slice();
    var sign = sort && sort.dir === 'asc' ? 1 : -1;
    var valueOf = values[key];
    // Array.prototype.sort is stable.
    return (list || []).slice().sort(function (a, b) {
      var x = valueOf(a);
      var y = valueOf(b);
      if (x === null || y === null) return x === y ? 0 : x === null ? 1 : -1;
      return x === y ? 0 : (x < y ? -1 : 1) * sign;
    });
  }

  /**
   * @param {Array} runs
   * @param {{key: string, dir: string}|null} sort null sorts by endedAt, newest first
   * @returns {Array} a new array. finished sorts by endedAt, total by totalMs,
   *   plan and ship by the plan and ship cells of historyCells.
   *   Runs with no value go last in both orders; equal runs keep their order.
   */
  function sortHistory(runs, sort) {
    return sortBy(runs, sort, HISTORY_SORT_VALUES, 'finished');
  }

  function positiveMs(ms) {
    return typeof ms === 'number' && isFinite(ms) && ms > 0 ? ms : null;
  }

  /**
   * The plan, ship and total times of one History row. A ship row shows its
   * own time and the time of its linked plan. A plan row shows its time in
   * the plan column. Every row shows its total time.
   * @param {{kind?: string, durationMs?: number, planDurationMs?: number, totalMs?: number}} run
   * @returns {{planMs: number|null, shipMs: number|null, totalMs: number|null}} null shows as '—'
   */
  function historyCells(run) {
    var r = run || {};
    var own = typeof r.durationMs === 'number' && isFinite(r.durationMs) && r.durationMs >= 0 ? r.durationMs : null;
    var total = positiveMs(r.totalMs);
    if (r.kind === 'ship') return { planMs: positiveMs(r.planDurationMs), shipMs: own, totalMs: total };
    if (r.kind === 'plan') return { planMs: own, shipMs: null, totalMs: total };
    return { planMs: null, shipMs: null, totalMs: total };
  }

  // The time of an item for the newest-first order, or null when it has none.
  function timeValue(iso) {
    var t = Date.parse(iso);
    return isNaN(t) ? null : t;
  }

  /**
   * The preplan topic files of the repos in scope, newest change first. Equal
   * times sort by slug; an item with no valid updatedAt goes last.
   * @param {Array} repos
   * @param {Set<string>} scope
   * @returns {Array<{repo: object, slug: string, topic: string, status: string, path: string, updatedAt: string, durationMs: number}>}
   *   repo is the snapshot repo of the topic file
   */
  function preplanItems(repos, scope) {
    var items = [];
    (repos || []).forEach(function (repo) {
      if (!inScope(scope, repo.root)) return;
      (repo.preplans || []).forEach(function (p) {
        if (!p) return;
        items.push({
          repo: repo,
          slug: p.slug || '',
          topic: p.topic || '',
          status: p.status || '',
          path: p.path || '',
          updatedAt: p.updatedAt || '',
          // Go sends 0 for an unknown duration.
          durationMs: typeof p.durationMs === 'number' && isFinite(p.durationMs) ? p.durationMs : 0,
        });
      });
    });
    return items.sort(function (a, b) {
      var x = timeValue(a.updatedAt);
      var y = timeValue(b.updatedAt);
      if (x !== y) {
        if (x === null) return 1;
        if (y === null) return -1;
        return y - x;
      }
      return a.slug < b.slug ? -1 : a.slug > b.slug ? 1 : 0;
    });
  }

  // The sort value of a preplan item by sort key, or null when the item has none.
  var PREPLAN_SORT_VALUES = {
    updated: function (item) {
      return timeValue(item.updatedAt);
    },
    duration: function (item) {
      return positiveMs(item.durationMs);
    },
    repo: function (item) {
      return String((item.repo && item.repo.name) || '').toLowerCase();
    },
  };

  /**
   * @param {Array} items preplan items, newest change first (preplanItems)
   * @param {{key: string, dir: string}|null} sort null keeps the item order
   * @returns {Array} a new array. updated sorts by updatedAt, duration by
   *   durationMs, repo by the repo name. Items with no value go last in both
   *   orders; equal items keep their order.
   */
  function sortPreplans(items, sort) {
    return sortBy(items, sort, PREPLAN_SORT_VALUES, null);
  }

  /**
   * @param {string} status the raw status of a topic file
   * @returns {string} the status when it is in PREPLAN_STATUSES, else 'unknown'
   */
  function preplanStatus(status) {
    return PREPLAN_STATUSES.indexOf(status) !== -1 ? status : 'unknown';
  }

  /**
   * The count of each status chip of the Preplans tab. A status outside
   * PREPLAN_STATUSES counts as unknown.
   * @param {Array<{status?: string}>} items preplanItems
   * @returns {{all: number, 'in progress': number, 'ready for plan': number, paused: number, unknown: number}}
   */
  function preplanStatusCounts(items) {
    var list = items || [];
    var counts = { all: list.length };
    PREPLAN_STATUSES.forEach(function (name) {
      counts[name] = 0;
    });
    counts.unknown = 0;
    list.forEach(function (item) {
      counts[preplanStatus(item && item.status)] += 1;
    });
    return counts;
  }

  // The names that a preplan row holds in unread. Each one equals a constant
  // dashboardPreplanUnread* in internal/tools/dashboard_preplans.go. The
  // "preplan unread names" tests of internal/dashboard/web/testdata/view.test.cjs
  // read those Go constants and compare them with the keys of
  // PREPLAN_UNREAD_LABELS, which are the values of this table.
  var PREPLAN_UNREAD = {
    goal: 'goal',
    proposals: 'proposals',
    smallestCut: 'smallestCut',
    lastCheck: 'lastCheck',
    openQuestions: 'openQuestions',
    gaps: 'gaps',
  };

  // The text that replaces the part of a Preplans box row that an unread name
  // stands for. It is never a number or an empty cell.
  var PREPLAN_UNREAD_LABELS = {};
  PREPLAN_UNREAD_LABELS[PREPLAN_UNREAD.goal] = 'goal unreadable';
  PREPLAN_UNREAD_LABELS[PREPLAN_UNREAD.proposals] = 'proposals unreadable';
  PREPLAN_UNREAD_LABELS[PREPLAN_UNREAD.smallestCut] = 'cut unreadable';
  PREPLAN_UNREAD_LABELS[PREPLAN_UNREAD.lastCheck] = 'check unreadable';
  PREPLAN_UNREAD_LABELS[PREPLAN_UNREAD.openQuestions] = 'open questions unreadable';
  PREPLAN_UNREAD_LABELS[PREPLAN_UNREAD.gaps] = 'gaps unreadable';

  // The values of the smallestCut field of a preplan row, as the collector
  // sends them (dashboardPreplanCutSet and dashboardPreplanCutNotSet).
  var PREPLAN_CUT_SET = 'set';
  var PREPLAN_CUT_NOT_SET = 'not set';

  // The goal line of a row with an empty goal.
  var PREPLAN_NO_GOAL = 'No goal yet';

  // The check part of a row whose topic file was never checked: lastCheckAt
  // is '' and unread does not hold lastCheck.
  var PREPLAN_NOT_CHECKED = 'not checked';

  /**
   * @param {*} value a field of a snapshot row
   * @returns {number} value when it is a finite number, else 0
   */
  function numberOrZero(value) {
    return typeof value === 'number' && isFinite(value) ? value : 0;
  }

  /**
   * @param {*} value a field of a snapshot row
   * @returns {string} value when it is a string, else ''
   */
  function stringOrEmpty(value) {
    return typeof value === 'string' ? value : '';
  }

  /**
   * @param {*} value a field of a snapshot row
   * @returns {string[]} the string entries of value when it is an array, else []
   */
  function stringList(value) {
    return Array.isArray(value)
      ? value.filter(function (entry) {
          return typeof entry === 'string';
        })
      : [];
  }

  /**
   * The Activity tab Preplans box rows. preplanItems (the Preplans tab) stays
   * unchanged. The rows keep the order of repos, then the order of each
   * repo.preplans (newest first from the collector); nothing is sorted. The
   * collector keeps at most 100 topic files for each repo in a snapshot, the
   * newest ones, and adds a repo warning for the older ones, so this list
   * holds at most 100 rows for each repo; this function applies no cap of its
   * own.
   * @param {Array<object>} repos snapshot repos
   * @param {Set<string>} scope selected repo roots; empty means all
   * @returns {Array<{repo: object, slug: string, topic: string, status: string, updatedAt: string,
   *   goal: string, live: number, kept: number, dropped: number, lastCheckAt: string,
   *   openQuestions: number, gaps: string[], smallestCut: string, unread: string[]}>}
   *   a missing number is 0, a missing string is '', a missing list is []
   */
  function preplanSummaryItems(repos, scope) {
    var items = [];
    (repos || []).forEach(function (repo) {
      if (!inScope(scope, repo.root)) return;
      (repo.preplans || []).forEach(function (p) {
        if (!p) return;
        items.push({
          repo: repo,
          slug: stringOrEmpty(p.slug),
          topic: stringOrEmpty(p.topic),
          status: stringOrEmpty(p.status),
          updatedAt: stringOrEmpty(p.updatedAt),
          goal: stringOrEmpty(p.goal),
          live: numberOrZero(p.live),
          kept: numberOrZero(p.kept),
          dropped: numberOrZero(p.dropped),
          lastCheckAt: stringOrEmpty(p.lastCheckAt),
          openQuestions: numberOrZero(p.openQuestions),
          gaps: stringList(p.gaps),
          smallestCut: stringOrEmpty(p.smallestCut),
          unread: stringList(p.unread),
        });
      });
    });
    return items;
  }

  /**
   * The three text lines of one Preplans box row. The title is the topic
   * (the slug when it has no topic), the status, the date of updatedAt and
   * the repo name, joined by ' · '; an empty part is left out, as in the
   * rows of the other Activity boxes. A part whose name is in item.unread
   * shows its PREPLAN_UNREAD_LABELS text in place of its value, so an unread
   * field never shows as 0 or as an empty cell.
   * @param {object} item one preplanSummaryItems entry
   * @param {string} [tz] IANA time zone for view.dateLabel; undefined is the browser zone
   * @returns {{title: string, goal: string, meta: string}}
   */
  function preplanSummaryLine(item, tz) {
    var unread = item.unread;
    /**
     * @param {string} name the PREPLAN_UNREAD name of the part
     * @param {string} text the text of the part when it is read
     * @returns {string} text, or the PREPLAN_UNREAD_LABELS text of name when item.unread holds name
     */
    function part(name, text) {
      return unread.indexOf(name) !== -1 ? PREPLAN_UNREAD_LABELS[name] : text;
    }
    var goal = part(PREPLAN_UNREAD.goal, item.goal === '' ? PREPLAN_NO_GOAL : item.goal);
    var title = [item.topic || item.slug, item.status, dateLabel(item.updatedAt, tz), stringOrEmpty(item.repo && item.repo.name)]
      .filter(function (text) {
        return text !== '';
      })
      .join(' · ');
    var meta = [
      part(PREPLAN_UNREAD.proposals, 'live ' + item.live + ' · kept ' + item.kept + ' · dropped ' + item.dropped),
      part(PREPLAN_UNREAD.lastCheck, item.lastCheckAt === '' ? PREPLAN_NOT_CHECKED : 'checked ' + dateLabel(item.lastCheckAt, tz)),
      part(PREPLAN_UNREAD.openQuestions, item.openQuestions + ' open questions'),
      part(PREPLAN_UNREAD.gaps, 'gaps: ' + (item.gaps.length > 0 ? item.gaps.join(', ') : 'none')),
      part(PREPLAN_UNREAD.smallestCut, 'cut ' + (item.smallestCut === PREPLAN_CUT_SET ? PREPLAN_CUT_SET : PREPLAN_CUT_NOT_SET)),
    ].join(' · ');
    return { title: title, goal: goal, meta: meta };
  }

  /**
   * The research files of the repos in scope for the Research tab, in snapshot
   * order: the repos in the order of the snapshot, each repo in the order of
   * repo.research (newest first from the collector). Nothing is sorted. A repo
   * with no research list gives no row.
   * @param {Array<object>} repos snapshot repos
   * @param {Set<string>} scope selected repo roots; empty means all
   * @returns {Array<{repo: object, slug: string, topic: string, status: string,
   *   caller: string, startedAt: string, unread: boolean}>}
   *   a missing string is '', unread is true only when the collector sent true
   */
  function researchItems(repos, scope) {
    var items = [];
    (repos || []).forEach(function (repo) {
      if (!inScope(scope, repo.root)) return;
      (repo.research || []).forEach(function (r) {
        if (!r) return;
        items.push({
          repo: repo,
          slug: stringOrEmpty(r.slug),
          topic: stringOrEmpty(r.topic),
          status: stringOrEmpty(r.status),
          caller: stringOrEmpty(r.caller),
          startedAt: stringOrEmpty(r.startedAt),
          unread: r.unread === true,
        });
      });
    });
    return items;
  }

  /**
   * The Activity tab Research box rows: the newest RESEARCH_SUMMARY_MAX rows
   * of researchItems over every repo in scope. Rows sort by startedAt, newest
   * first; a row with no valid startedAt (an unread row) goes after the rest,
   * and equal times keep the snapshot order.
   * @param {Array<object>} repos snapshot repos
   * @param {Set<string>} scope selected repo roots; empty means all
   * @returns {Array<object>} at most 5 researchItems entries
   */
  function researchSummaryItems(repos, scope) {
    return researchItems(repos, scope)
      .map(function (item, index) {
        return { item: item, index: index, time: timeValue(item.startedAt) };
      })
      .sort(function (a, b) {
        if (a.time !== b.time) {
          if (a.time === null) return 1;
          if (b.time === null) return -1;
          return b.time - a.time;
        }
        return a.index - b.index;
      })
      .slice(0, RESEARCH_SUMMARY_MAX)
      .map(function (entry) {
        return entry.item;
      });
  }

  /**
   * The two text lines of one Research box row. The title is the topic (the
   * slug when it has no topic). The meta line joins the status, the caller,
   * the date of startedAt and the repo name with ' · '; an empty part is left
   * out. An unread row shows RESEARCH_UNREAD_LABEL in place of the status, the
   * caller and the date.
   * @param {object} item one researchSummaryItems entry
   * @param {string} [tz] IANA time zone for dateLabel; undefined is the browser zone
   * @returns {{title: string, meta: string}}
   */
  function researchSummaryLine(item, tz) {
    var parts = item.unread
      ? [RESEARCH_UNREAD_LABEL]
      : [item.status, item.caller, dateLabel(item.startedAt, tz)];
    parts.push(stringOrEmpty(item.repo && item.repo.name));
    return {
      title: item.topic || item.slug,
      meta: parts
        .filter(function (text) {
          return text !== '';
        })
        .join(' · '),
    };
  }

  // The priorities of the deferred filter, in chip order.
  var DEFERRED_PRIORITIES = ['high', 'medium', 'low'];

  /**
   * The count of each priority chip of the Open deferred list. An item with
   * another priority counts in all only.
   * @param {Array<{priority?: string}>} deferred
   * @returns {{all: number, high: number, medium: number, low: number}}
   */
  function priorityCounts(deferred) {
    var list = deferred || [];
    var counts = { all: list.length };
    DEFERRED_PRIORITIES.forEach(function (name) {
      counts[name] = 0;
    });
    list.forEach(function (item) {
      var p = item && item.priority;
      if (DEFERRED_PRIORITIES.indexOf(p) !== -1) counts[p] += 1;
    });
    return counts;
  }

  // The chips of the severity filter of the deferred list, in order.
  var SEVERITY_CHIPS = ['all', 'high', 'medium', 'low', 'info', 'none'];

  /**
   * The severity chip that an item counts under. `critical` has no chip of its
   * own and counts under `high`.
   * @param {string} [severity]
   * @returns {string} an entry of SEVERITY_CHIPS that is not 'all'; 'none' for '' or an unknown severity
   */
  function severityChipOf(severity) {
    if (severity === 'critical') return 'high';
    return severity !== 'all' && SEVERITY_CHIPS.indexOf(severity) !== -1 ? severity : 'none';
  }

  /**
   * The deferred items that match both filters.
   * @param {Array<{priority?: string, severity?: string}>} rows
   * @param {string} priority a priority, or 'all'
   * @param {string} severity an entry of SEVERITY_CHIPS
   * @returns {Array}
   */
  function filterDeferred(rows, priority, severity) {
    return (rows || []).filter(function (item) {
      return (priority === 'all' || item.priority === priority) &&
        (severity === 'all' || severityChipOf(item.severity) === severity);
    });
  }

  /**
   * The count of each severity chip of the Open deferred list.
   * @param {Array<{severity?: string}>} deferred
   * @returns {{all: number, high: number, medium: number, low: number, info: number, none: number}}
   */
  function severityCounts(deferred) {
    var counts = {};
    SEVERITY_CHIPS.forEach(function (name) {
      counts[name] = filterDeferred(deferred, 'all', name).length;
    });
    return counts;
  }

  /**
   * The rows that the two item boxes of the Activity tab show: the items of
   * the repos in scope, and for `deferred` only those that match both filters.
   * The page draws these rows, and a selection can hold only these rows.
   * @param {Array} repos
   * @param {Set<string>} scope
   * @param {{deferredPriority: string, deferredSeverity: string}} ui
   * @returns {{deferred: Array<{repo: object, item: object, key: string}>,
   *   learnings: Array<{repo: object, item: object, key: string}>}} key is the itemPickKey
   */
  function activityRows(repos, scope, ui) {
    var rows = { deferred: [], learnings: [] };
    (repos || []).forEach(function (repo) {
      if (!inScope(scope, repo.root)) return;
      function add(box, items) {
        items.forEach(function (item) {
          rows[box].push({ repo: repo, item: item, key: itemPickKey(repo.root, item.id) });
        });
      }
      add('deferred', filterDeferred(repo.deferred, ui.deferredPriority || 'all', ui.deferredSeverity || 'all'));
      add('learnings', repo.learnings || []);
    });
    return rows;
  }

  var view = {
    TAB_KEY: TAB_KEY,
    REPO_FILTER_KEY: REPO_FILTER_KEY,
    TAB_NAMES: TAB_NAMES,
    PREPLAN_STATUSES: PREPLAN_STATUSES,
    RESEARCH_UNREAD_LABEL: RESEARCH_UNREAD_LABEL,
    RESEARCH_STATUS_MENU: RESEARCH_STATUS_MENU,
    COLLAPSE_FINISHED: COLLAPSE_FINISHED,
    stepGlyph: stepGlyph,
    pipelineTone: pipelineTone,
    cutText: cutText,
    emptyText: emptyText,
    connectionText: connectionText,
    CONNECTION_STATES: Object.keys(CONNECTION_TEXT),
    PANEL_FIELDS: PANEL_FIELDS,
    panelSignatures: panelSignatures,
    panelsToDraw: panelsToDraw,
    visibilityAction: visibilityAction,
    stopRequest: stopRequest,
    stopResult: stopResult,
    archiveRequest: archiveRequest,
    clearRequest: clearRequest,
    itemUrl: itemUrl,
    runDetailUrl: runDetailUrl,
    sessionDetailUrl: sessionDetailUrl,
    withRunDetail: withRunDetail,
    withSessionDetail: withSessionDetail,
    detailAction: detailAction,
    detailEntry: detailEntry,
    dropOnClose: dropOnClose,
    detailText: detailText,
    issueTotal: issueTotal,
    errorText: errorText,
    closeFocusSelector: closeFocusSelector,
    confirmSteps: confirmSteps,
    archiveResultText: archiveResultText,
    deleteRequest: deleteRequest,
    deleteKeyFromDataset: deleteKeyFromDataset,
    deletePrompt: deletePrompt,
    deleteResultText: deleteResultText,
    DELETE_BATCH_MAX: DELETE_BATCH_MAX,
    itemPickKey: itemPickKey,
    prunePicked: prunePicked,
    setPicked: setPicked,
    deleteItemsQuestion: deleteItemsQuestion,
    deleteBatches: deleteBatches,
    deleteItemsRun: deleteItemsRun,
    editNext: editNext,
    editCanSave: editCanSave,
    editHolds: editHolds,
    editCloseAllowed: editCloseAllowed,
    itemSaveRequest: itemSaveRequest,
    preplanStatusRequest: preplanStatusRequest,
    researchStatusRequest: researchStatusRequest,
    historyDeleteRequest: historyDeleteRequest,
    waitDismissRequest: waitDismissRequest,
    historyPicksByRepo: historyPicksByRepo,
    pairedShipCount: pairedShipCount,
    historyDeleteQuestion: historyDeleteQuestion,
    clearResultText: clearResultText,
    detailKey: detailKey,
    detailItem: detailItem,
    repeatMeta: repeatMeta,
    worktreeLabel: worktreeLabel,
    hasSection: hasSection,
    sectionKind: sectionKind,
    sectionMeta: sectionMeta,
    isWideSection: isWideSection,
    columnCount: columnCount,
    balanceColumns: balanceColumns,
    defaultStationIndex: defaultStationIndex,
    tileCount: tileCount,
    compareStartedDesc: compareStartedDesc,
    feedOrder: feedOrder,
    defaultCollapsed: defaultCollapsed,
    waveCommitState: waveCommitState,
    taskCounts: taskCounts,
    reviewTotalsText: reviewTotalsText,
    reviewPlanText: reviewPlanText,
    explorerMore: explorerMore,
    kindLabel: kindLabel,
    stationLabel: stationLabel,
    repoChips: repoChips,
    inScope: inScope,
    scopedCounts: scopedCounts,
    headerCounts: headerCounts,
    pageTitle: pageTitle,
    toggleAllLabel: toggleAllLabel,
    severityTone: severityTone,
    issueLocation: issueLocation,
    outcomeGlyph: outcomeGlyph,
    formatDuration: formatDuration,
    fixCounts: fixCounts,
    severityOrder: severityOrder,
    formatElapsed: formatElapsed,
    relativeWhen: relativeWhen,
    clockLabel: clockLabel,
    shortId: shortId,
    pickSession: pickSession,
    nextTabIndex: nextTabIndex,
    pipelineKey: pipelineKey,
    sectionKey: sectionKey,
    parseHash: parseHash,
    THREAD_RE: THREAD_RE,
    inThread: inThread,
    threadShort: threadShort,
    loadTab: loadTab,
    saveTab: saveTab,
    loadRepoFilter: loadRepoFilter,
    saveRepoFilter: saveRepoFilter,
    defaultUi: defaultUi,
    historyOutcomeCounts: historyOutcomeCounts,
    filterHistory: filterHistory,
    nextHistorySort: nextHistorySort,
    sortHistory: sortHistory,
    historyCells: historyCells,
    positiveMs: positiveMs,
    dateLabel: dateLabel,
    preplanItems: preplanItems,
    sortPreplans: sortPreplans,
    PREPLAN_SORT_FIRST: PREPLAN_SORT_FIRST,
    preplanStatus: preplanStatus,
    preplanStatusCounts: preplanStatusCounts,
    preplanSummaryItems: preplanSummaryItems,
    preplanSummaryLine: preplanSummaryLine,
    researchItems: researchItems,
    researchSummaryItems: researchSummaryItems,
    researchSummaryLine: researchSummaryLine,
    PREPLAN_UNREAD_LABELS: PREPLAN_UNREAD_LABELS,
    DEFERRED_PRIORITIES: DEFERRED_PRIORITIES,
    priorityCounts: priorityCounts,
    SEVERITY_CHIPS: SEVERITY_CHIPS,
    severityChipOf: severityChipOf,
    severityCounts: severityCounts,
    filterDeferred: filterDeferred,
    activityRows: activityRows,
    guardedPost: guardedPost,
  };

  if (typeof module === 'object' && module.exports) {
    module.exports = view;
  } else {
    root.sdlcView = view;
  }
})(this);
