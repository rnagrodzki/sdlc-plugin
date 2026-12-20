/**
 * DOM builders for the sdlc dashboard page. Each builder takes the document
 * as its first argument, so the same file runs as a browser script
 * (window.sdlcRender) and under Node's test runner (module.exports) with a
 * fake document. Snapshot text goes into the page through textContent only.
 *
 * The builders use only createElement, setAttribute, appendChild and the
 * textContent, className, hidden and open properties. tickElapsed also uses
 * querySelectorAll and getAttribute. packDimensionGrid also uses
 * removeChild, firstChild, ownerDocument, classList, clientWidth and
 * offsetHeight.
 * Colours come from class names in app.css, never from inline styles.
 * Event listeners live in app.js.
 */
(function (root) {
  'use strict';

  var EMPTY_TEXTS = {
    'none-in-scope': 'No pipelines for the selected repos.',
    'no-thread-run': 'No run of this thread yet.',
    'no-deferred': 'No open deferred items.',
    'no-learnings': 'No learnings.',
    'no-history': 'No finished runs for the selected repos.',
    'no-history-outcome': 'No runs match this filter',
    'no-deferred-priority': 'No deferred items match this filter',
    'no-preplans': 'No preplans',
    'no-preplans-status': 'No preplans match this filter',
    'no-research': 'No research',
  };

  // The empty-state kind of the Activity tab Preplans box. Its text sits in
  // EMPTY_TEXTS under this name.
  var NO_PREPLANS_ACTIVITY = 'no-preplans-activity';
  EMPTY_TEXTS[NO_PREPLANS_ACTIVITY] = 'No preplans.';

  /**
   * @param {Document} doc
   * @param {string} tag
   * @param {string} [className]
   * @param {*} [text] set through textContent only; null or undefined sets nothing
   * @returns {Element}
   */
  function el(doc, tag, className, text) {
    var node = doc.createElement(tag);
    if (className) node.className = className;
    if (text != null) node.textContent = String(text);
    return node;
  }

  function append(parent, children) {
    for (var i = 0; i < children.length; i++) {
      if (children[i]) parent.appendChild(children[i]);
    }
    return parent;
  }

  // Sets data-label on a table cell and returns the cell. Below 640 px the table rows
  // are cards, and the CSS shows the label before the cell text.
  function labelled(node, text) {
    if (text) node.setAttribute('data-label', text);
    return node;
  }

  // 'in_progress' reads as 'in progress' in an accessible name.
  function statusWords(status) {
    return String(status || '').split('_').join(' ');
  }

  function plural(n, one, many) {
    return n + ' ' + (n === 1 ? one : many);
  }

  // The mark of a run that waits for a person: the banner glyph and the
  // glyph of the current station.
  var ATTENTION_GLYPH = '◈';

  /**
   * Time from the start of a wait to now, for the banner of a waiting run.
   * @param {object} view
   * @param {string} askedAt RFC 3339 timestamp of the question
   * @param {Date|number} now
   * @returns {string} '26s', '4m 12s', or '1h 03m'; '' for a bad timestamp
   */
  function elapsedText(view, askedAt, now) {
    var asked = Date.parse(askedAt);
    if (isNaN(asked)) return '';
    var nowMs = typeof now === 'number' ? now : now.getTime();
    // A clock that runs behind the host must not give a negative time.
    return view.formatElapsed(Math.max(0, nowMs - asked));
  }

  // A time as milliseconds: a number, a Date, or an RFC 3339 string. NaN when unreadable.
  function toMs(t) {
    if (typeof t === 'number') return t;
    if (t && typeof t.getTime === 'function') return t.getTime();
    return Date.parse(t);
  }

  /**
   * Time from one moment to another, in the elapsed format.
   * @param {object} view
   * @param {string|Date|number} from
   * @param {string|Date|number} to
   * @returns {string} '26s', '4m 12s', or '1h 03m'; '' for a bad moment
   */
  function spanText(view, from, to) {
    var start = toMs(from);
    var end = toMs(to);
    if (isNaN(start) || isNaN(end)) return '';
    // A clock that runs behind the host must not give a negative time.
    return view.formatElapsed(Math.max(0, end - start));
  }

  /**
   * The title of the total time chip of a pipeline head.
   * @param {string} kind the pipeline kind
   * @param {boolean} fromPlan true for a ship run that counts from the start of its linked plan
   * @param {boolean} running true while the chip counts up to now
   * @returns {string}
   */
  function durationTitle(kind, fromPlan, running) {
    if (fromPlan) return running ? 'Time since the plan started' : 'Time from the plan start to the ship end';
    if (kind === 'ship') {
      return running ? 'Time since the ship run started (no linked plan)' : 'Total time of the ship run (no linked plan)';
    }
    return running ? 'Time since the pipeline started' : 'Total time of the pipeline';
  }

  /**
   * The total time of a pipeline, for its head. A running pipeline counts up
   * to now. A completed one stops at completedAt. A stalled or failed one
   * stops at its last update. The timer refreshes a running one. A ship run
   * with planStartedAt counts from the start of its linked plan.
   * @param {Document} doc
   * @param {object} view
   * @param {{kind?: string, status: string, startedAt?: string, planStartedAt?: string, updatedAt?: string, completedAt?: string|null}} pipeline
   * @param {Date|number} now
   * @returns {Element|null} span.pipe-dur, or null when the start time is unreadable
   */
  function pipelineDuration(doc, view, pipeline, now) {
    var running = pipeline.status === 'running' && !pipeline.completedAt;
    var end = pipeline.completedAt || (running ? now : pipeline.updatedAt);
    var fromPlan = pipeline.kind === 'ship' && !!pipeline.planStartedAt;
    var start = fromPlan ? pipeline.planStartedAt : pipeline.startedAt;
    var text = spanText(view, start, end);
    if (!text) return null;
    var value = el(doc, 'span', running ? 'dur-live' : '', text);
    if (running) value.setAttribute('data-since', start);
    // A running chip has a lamp and an amber time, so the reader sees the time is live.
    var chip = append(el(doc, 'span', running ? 'pipe-dur live' : 'pipe-dur'), [
      running ? lamp(doc, 'running') : null,
      el(doc, 'span', 'dur-label', 'total'),
      value,
    ]);
    chip.setAttribute('title', durationTitle(pipeline.kind, fromPlan, running));
    return chip;
  }

  /**
   * The time of one step, for its station: how long a completed or failed
   * step took, or how long the current step runs. A pending or skipped step
   * has none. A step with no valid start time gives null.
   * @param {Document} doc
   * @param {object} view
   * @param {{status: string, startedAt?: string, completedAt?: string|null}} step
   * @param {Date|number} now
   * @returns {Element|null} span.dur, or null for a step with no time
   */
  function stepDuration(doc, view, step, now) {
    if (step.status === 'pending' || step.status === 'skipped') return null;
    var current = step.status === 'in_progress';
    var end = step.completedAt || (current ? now : '');
    var text = step.startedAt && end ? spanText(view, step.startedAt, end) : '';
    if (!text) return null;
    var node = el(doc, 'span', 'dur' + (current ? ' current dur-live' : ''), text);
    if (current) node.setAttribute('data-since', step.startedAt);
    node.setAttribute('title', current ? 'Time since the step started' : 'Time the step took');
    return node;
  }

  /**
   * The wait banner of a pipeline: the bar `◈ WAITING ON YOU · <elapsed>`,
   * then the line `<header>: "<text>"`. The line has only the parts that
   * exist, and it is left out when the header and the text are both empty.
   * The elapsed span keeps the question time in data-asked, so a timer can
   * refresh it without a new snapshot.
   * @param {Document} doc
   * @param {object} view
   * @param {{askedAt?: string, header?: string, text?: string}} attention
   * @param {Date|number} now
   * @returns {Array<Element|null>} div.attn-bar, then div.attn-text, or null
   *   when the header and the text are both empty
   */
  function attentionRows(doc, view, attention, now) {
    var glyph = el(doc, 'span', 'attn-glyph', ATTENTION_GLYPH);
    glyph.setAttribute('aria-hidden', 'true');
    var elapsed = el(doc, 'span', 'attn-elapsed', elapsedText(view, attention.askedAt, now));
    elapsed.setAttribute('data-asked', attention.askedAt || '');
    // The timer rewrites this text each second; a screen reader must not read each change.
    elapsed.setAttribute('aria-live', 'off');
    var bar = append(el(doc, 'div', 'attn-bar'), [glyph, el(doc, 'span', '', ' WAITING ON YOU · '), elapsed]);

    var quoted = attention.text ? '"' + attention.text + '"' : '';
    var line = attention.header && quoted ? attention.header + ': ' + quoted : attention.header || quoted;
    return [bar, line ? el(doc, 'div', 'attn-text', line) : null];
  }

  /**
   * The card of one lone wait: an open wait that no shown pipeline owns. It
   * has the wait banner of a pipeline (the bar with the wait age, then the
   * header and the text), then a head with a lamp, the wait kind, the branch
   * and the repo name. The Dismiss button sits in the bar. The card and the button carry the
   * key `sessionId|toolUseId`, with an empty toolUseId for a permission wait.
   * The click handler in app.js reads data-wait-dismiss, data-wait-kind and
   * data-repo.
   * @param {Document} doc
   * @param {object} view
   * @param {{root: string, name: string}} repo
   * @param {{kind: string, sessionId: string, toolUseId?: string, branch?: string, header?: string, text?: string, askedAt?: string}} wait
   *   an entry of repo.loneWaits
   * @param {Date|number} [now] the time for the wait age; defaults to the current time
   * @returns {Element} article.pipe-block.attn.lone-wait with data-lone-wait
   */
  function loneWaitCard(doc, view, repo, wait, now) {
    var at = now != null ? now : Date.now();
    var id = (wait.sessionId || '') + '|' + (wait.toolUseId || '');
    var card = el(doc, 'article', 'pipe-block attn lone-wait');
    card.setAttribute('data-lone-wait', id);

    var lamp = el(doc, 'span', 'lamp running waiting');
    lamp.setAttribute('aria-hidden', 'true');

    var branch = wait.branch ? el(doc, 'h2', 'pipe-branch', wait.branch) : null;
    if (branch) branch.setAttribute('title', wait.branch);

    var repoName = el(doc, 'span', 'pipe-repo near', repo.name);
    repoName.setAttribute('title', repo.root);

    var dismiss = el(doc, 'button', 'wait-dismiss', 'Dismiss');
    dismiss.setAttribute('type', 'button');
    dismiss.setAttribute('data-wait-dismiss', id);
    dismiss.setAttribute('data-wait-kind', wait.kind || '');
    dismiss.setAttribute('data-repo', repo.root);
    dismiss.setAttribute('title', 'Remove this wait from the dashboard');

    var head = append(el(doc, 'header', 'pipe-head'), [
      lamp,
      el(doc, 'span', 'pipe-kind', wait.kind),
      branch,
      repoName,
    ]);
    // The banner comes first, as it does in the block of a pipeline. The
    // Dismiss button sits in the bar, right after the wait age.
    var rows = attentionRows(doc, view, wait, at);
    rows[0].appendChild(dismiss);
    append(card, rows);
    return append(card, [head]);
  }

  /**
   * The browser tab title for the repos in scope: view.pageTitle over the
   * repos that view.inScope accepts.
   * @param {object} view window.sdlcView
   * @param {string} base title without a count
   * @param {Array<{root: string}>} repos every repo of the snapshot
   * @param {Set<string>} scope selected repo roots; empty means every repo
   * @returns {string} base, or "(N) " and base when N pipelines and lone waits of the repos in scope wait for a person
   */
  function scopedTitle(view, base, repos, scope) {
    return view.pageTitle(
      base,
      repos.filter(function (repo) {
        return view.inScope(scope, repo.root);
      })
    );
  }

  /**
   * Rewrites the text of every `.attn-elapsed` node in doc from its
   * data-asked value and now, and the text of every `.dur-live` node from its
   * data-since value and now. A node whose time is unreadable keeps its text.
   * While doc.hidden is true it returns at once and changes no text.
   * @param {Document} doc
   * @param {object} view window.sdlcView
   * @param {Date|number} now
   */
  function tickElapsed(doc, view, now) {
    if (doc.hidden) return;
    var nodes = doc.querySelectorAll('.attn-elapsed');
    for (var i = 0; i < nodes.length; i++) {
      var text = elapsedText(view, nodes[i].getAttribute('data-asked'), now);
      if (text) nodes[i].textContent = text;
    }
    // The running time of a running pipeline and of the current step.
    var live = doc.querySelectorAll('.dur-live');
    for (var j = 0; j < live.length; j++) {
      var span = spanText(view, live[j].getAttribute('data-since'), now);
      if (span) live[j].textContent = span;
    }
  }

  /**
   * The repo filter: `All`, then one toggle button for each repo chip.
   * @param {Document} doc
   * @param {object} view window.sdlcView
   * @param {Array<{root: string, name: string, count: number, hasFail: boolean}>} chips view.repoChips output
   * @param {Set<string>} scope selected repo roots; empty means every repo
   * @param {string|null} [thread] the thread filter; a set value adds the thread chip at the end
   * @returns {Array<Element>} buttons; data-root is '' for `All`. The thread chip is span.thread-filter
   *   with the label `Thread <first 8 characters>` and button[data-thread-clear]
   */
  function filterChips(doc, view, chips, scope, thread) {
    var list = chips || [];
    var none = !scope || scope.size === 0;
    var total = 0;
    for (var i = 0; i < list.length; i++) total += list[i].count;

    function chip(label, root, count, hasFail, pressed) {
      var button = el(doc, 'button', 'chip', label);
      button.setAttribute('type', 'button');
      button.setAttribute('data-root', root);
      button.setAttribute('aria-pressed', String(pressed));
      if (root) button.setAttribute('title', root);
      button.appendChild(el(doc, 'span', hasFail ? 'chip-n has-fail' : 'chip-n', count));
      return button;
    }

    var out = [chip('All', '', total, false, none)];
    for (var j = 0; j < list.length; j++) {
      var c = list[j];
      var button = chip(c.name, c.root, c.count, c.hasFail, !none && scope.has(c.root));
      button.setAttribute(
        'aria-label',
        c.name + ', ' + plural(c.count, 'pipeline', 'pipelines') + (c.hasFail ? ', has a failed run' : '')
      );
      out.push(button);
    }
    if (thread) out.push(threadChip(doc, view, thread));
    return out;
  }

  /**
   * The thread filter chip: the label and a clear button. app.js sets the
   * hash to '#pipelines' when the button is clicked.
   * @param {Document} doc
   * @param {object} view window.sdlcView
   * @param {string} thread the full thread id
   * @returns {Element} span.thread-filter
   */
  function threadChip(doc, view, thread) {
    var chip = el(doc, 'span', 'thread-filter', null);
    chip.setAttribute('title', 'Thread ' + thread + '. The filter applies to the Pipelines tab only.');
    var clear = el(doc, 'button', 'thread-clear', '×');
    clear.setAttribute('type', 'button');
    clear.setAttribute('data-thread-clear', '');
    clear.setAttribute('aria-label', 'Clear the thread filter');
    return append(chip, [el(doc, 'span', 'thread-label', 'Thread ' + view.threadShort(thread)), clear]);
  }

  // Pipeline statuses whose row can be archived. A running row cannot.
  var ARCHIVABLE = { completed: true, failed: true, stalled: true };

  /**
   * The Archive button of a pipeline row. The click handler in app.js reads
   * the three data attributes and asks for a confirm before it sends the
   * request.
   * @param {Document} doc
   * @param {{root: string}} repo
   * @param {{id: string, status: string}} pipeline
   * @returns {Element|null} button.archive-btn, or null for a running row
   */
  function archiveButton(doc, repo, pipeline) {
    if (!pipeline.id || !Object.prototype.hasOwnProperty.call(ARCHIVABLE, pipeline.status)) return null;
    // An icon button: app.css draws the icon, so the name goes in aria-label and title.
    var button = el(doc, 'button', 'archive-btn');
    button.setAttribute('type', 'button');
    button.setAttribute('data-archive', pipeline.id);
    button.setAttribute('data-repo', repo.root);
    button.setAttribute('data-status', pipeline.status);
    button.setAttribute('aria-label', 'Archive');
    button.setAttribute('title', 'Archive this run');
    return button;
  }

  /**
   * Head of a pipeline block: lamp, kind, branch, total time, then the side
   * group: the Archive icon (only for a completed, failed, or stalled
   * pipeline), repo, issue chip (only with issues), status word, and the
   * `details N` toggle. A pipeline with an
   * attention has the class `waiting` on its lamp.
   * @param {Document} doc
   * @param {object} view
   * @param {{root: string, name: string}} repo
   * @param {{kind: string, branch: string, worktree: string, status: string, issues?: Array, attention?: object}} pipeline
   * @param {boolean} collapsed
   * @param {number} tiles the tile count of the block (view.tileCount)
   * @param {Date|number} now
   * @returns {Element} header.pipe-head
   */
  function blockHead(doc, view, repo, pipeline, collapsed, tiles, now) {
    var head = el(doc, 'header', 'pipe-head');

    var lamp = el(doc, 'span', 'lamp ' + pipeline.status + (pipeline.attention ? ' waiting' : ''));
    lamp.setAttribute('aria-hidden', 'true');

    var branch = el(doc, 'h2', 'pipe-branch', pipeline.branch);
    var worktree = view.worktreeLabel(repo.root, pipeline.worktree);
    branch.setAttribute('title', worktree ? pipeline.branch + ' · worktree ' + worktree : pipeline.branch);

    var side = el(doc, 'span', 'pipe-side');
    // The Archive icon is the first item of the group, far from the details toggle.
    var archive = archiveButton(doc, repo, pipeline);
    if (archive) side.appendChild(archive);

    var repoName = el(doc, 'span', 'pipe-repo', repo.name);
    repoName.setAttribute('title', repo.root);
    side.appendChild(repoName);

    var issues = view.issueTotal(pipeline);
    if (issues > 0) side.appendChild(el(doc, 'span', 'issue-chip', plural(issues, 'issue', 'issues')));

    side.appendChild(el(doc, 'span', 'pipe-status ' + pipeline.status, pipeline.status));

    var fold = el(doc, 'button', 'fold-btn');
    fold.setAttribute('type', 'button');
    fold.setAttribute('aria-expanded', String(!collapsed));
    fold.setAttribute('title', 'Show or hide the step details of this pipeline');
    var chev = el(doc, 'span', 'chev', '▸');
    chev.setAttribute('aria-hidden', 'true');
    append(fold, [chev, el(doc, 'span', 'fold-label', 'details'), el(doc, 'span', 'fold-count', tiles)]);
    side.appendChild(fold);

    var parts = [lamp, el(doc, 'span', 'pipe-kind', view.kindLabel(pipeline.kind)), branch, pipelineDuration(doc, view, pipeline, now)];
    if (pipeline.t3ThreadId) {
      var thread = el(doc, 'span', 'pipe-thread', view.threadShort(pipeline.t3ThreadId));
      thread.setAttribute('title', pipeline.t3ThreadId);
      parts.push(thread);
    }
    parts.push(side);
    return append(head, parts);
  }

  /**
   * The station track. A step with a section is a button with data-station
   * (its index) and data-section (its step name). A step with no section is
   * a plain div with no click action. The current station of a pipeline with
   * an attention shows `◈` in place of its status glyph.
   * @param {Document} doc
   * @param {object} view
   * @param {{steps?: Array<{name: string, status: string, detail?: object}>, attention?: object}} pipeline
   * @param {number} selectedIndex index of the marked station
   * @param {Date|number} now
   * @returns {Element} div.track
   */
  function stationTrack(doc, view, pipeline, selectedIndex, now) {
    var steps = (pipeline && pipeline.steps) || [];
    var waiting = !!(pipeline && pipeline.attention);
    var track = el(doc, 'div', 'track');
    track.setAttribute('role', 'group');
    track.setAttribute('aria-label', 'Steps');

    for (var i = 0; i < steps.length; i++) {
      var step = steps[i];
      var section = view.hasSection(step);
      var name = step.name + ', ' + statusWords(step.status);
      var cls = 'station' + (section ? ' has-section' : '') + (i === selectedIndex ? ' selected' : '');
      var station = el(doc, section ? 'button' : 'div', cls);
      station.setAttribute('title', name);
      if (section) {
        station.setAttribute('type', 'button');
        station.setAttribute('data-station', String(i));
        station.setAttribute('data-section', step.name);
        station.setAttribute('aria-label', name);
      }

      var lit = i > 0 && steps[i - 1].status === 'completed';
      var wire = el(doc, 'span', lit ? 'wire lit' : 'wire');
      wire.setAttribute('aria-hidden', 'true');
      var glyphText = waiting && step.status === 'in_progress' ? ATTENTION_GLYPH : view.stepGlyph(step.status).glyph;
      var glyph = el(doc, 'span', 'glyph ' + step.status, glyphText);
      glyph.setAttribute('aria-hidden', 'true');
      var label = el(doc, 'span', step.status === 'in_progress' ? 'label current' : 'label', view.stationLabel(step.name));
      append(station, [wire, glyph, label, stepDuration(doc, view, step, now)]);
      // A div has no accessible name of its own: the status goes in hidden text.
      if (!section) station.appendChild(el(doc, 'span', 'sr-only', ', ' + statusWords(step.status)));

      track.appendChild(station);
    }
    return track;
  }

  // --- Tiles ------------------------------------------------------------------

  // Lamp classes of app.css by colour token of view.js.
  var LAMP_BY_TONE = {
    'signal-green': 'completed',
    'signal-amber': 'running',
    'signal-red': 'failed',
    rail: 'stalled',
  };

  // Explorer statuses, which are not step statuses.
  var LAMP_BY_STATUS = { done: 'completed', running: 'running', unreadable: 'failed' };

  /**
   * @param {object} view
   * @param {string} status a step, task, dimension, or explorer status
   * @returns {string} completed | running | failed | stalled
   */
  function lampClass(view, status) {
    if (Object.prototype.hasOwnProperty.call(LAMP_BY_STATUS, status)) return LAMP_BY_STATUS[status];
    return LAMP_BY_TONE[view.stepGlyph(status).token] || 'stalled';
  }

  function lamp(doc, cls) {
    var node = el(doc, 'span', 'lamp ' + cls);
    node.setAttribute('aria-hidden', 'true');
    return node;
  }

  /**
   * A tile is open when the user's choice says so, else by its default.
   * @param {Object<string, boolean>} closed sectionKey -> true (user closed) or false (user opened)
   * @param {string} key a sectionKey value
   * @param {boolean} openByDefault
   * @returns {boolean}
   */
  function tileOpen(closed, key, openByDefault) {
    if (closed && Object.prototype.hasOwnProperty.call(closed, key)) return !closed[key];
    return openByDefault;
  }

  /**
   * One tile: details[data-section] with a summary of chevron, lamp, name,
   * and meta text.
   * @param {Document} doc
   * @param {string} cls class names of the details element
   * @param {string} section the data-section value
   * @param {string} lampCls
   * @param {string} meta
   * @param {boolean} open
   * @returns {Element} details
   */
  function tile(doc, cls, section, lampCls, meta, open) {
    var details = el(doc, 'details', cls);
    details.setAttribute('data-section', section);
    details.open = !!open;
    var chev = el(doc, 'span', 'chev', '▸');
    chev.setAttribute('aria-hidden', 'true');
    var summary = append(el(doc, 'summary', 'sec-head'), [
      chev,
      lamp(doc, lampCls),
      el(doc, 'span', 'sec-name', section),
      el(doc, 'span', 'sec-meta', meta),
    ]);
    details.appendChild(summary);
    return details;
  }

  function taskRow(doc, view, task) {
    var row = append(el(doc, 'div', 'task-row'), [lamp(doc, lampClass(view, task.status)), el(doc, 'span', 'task-id', task.id)]);
    if (task.name) {
      var name = el(doc, 'span', 'task-name', task.name);
      name.setAttribute('title', task.name);
      row.appendChild(name);
    }
    return row;
  }

  // The commit badge of a wave head, or null for a wave that has no commit state.
  function commitBadge(doc, view, wave, commitWaves) {
    var state = view.waveCommitState(wave, commitWaves);
    if (!state) return null;
    if (state === 'off') return el(doc, 'span', 'commit-badge', 'commits off');
    if (state === 'committed') {
      var sha = String(wave.committedSha);
      var badge = el(doc, 'span', 'commit-badge committed', 'committed ' + sha.slice(0, 7));
      badge.setAttribute('title', 'Wave commit ' + sha);
      return badge;
    }
    return el(doc, 'span', state === 'due' ? 'commit-badge pending-commit' : 'commit-badge', 'not committed');
  }

  /**
   * Waves: one block for each wave (`wave N`, `done/total`, commit state,
   * task rows), then the queued tasks. A planned wave that has not started
   * (status `pending`) is a block with its tasks and no commit state. The
   * queued block appears only when `queued` is not empty.
   * @param {Document} doc
   * @param {object} view
   * @param {{waves?: Array, queued?: Array}} detail
   * @param {{commitWaves?: boolean}} pipeline
   * @returns {Element} div.waves
   */
  function wavesBody(doc, view, detail, pipeline) {
    var out = el(doc, 'div', 'waves');
    (detail.waves || []).forEach(function (wave) {
      var tasks = wave.tasks || [];
      var counts = view.taskCounts(tasks);
      var head = append(el(doc, 'div', 'wave-head', 'wave ' + wave.number), [
        el(doc, 'span', 'wave-count', counts.done + '/' + counts.total),
        commitBadge(doc, view, wave, pipeline && pipeline.commitWaves),
      ]);
      var block = append(el(doc, 'div', 'wave-block'), [head]);
      tasks.forEach(function (task) {
        block.appendChild(taskRow(doc, view, task));
      });
      out.appendChild(block);
    });
    var queued = detail.queued || [];
    if (queued.length > 0) {
      var queuedBlock = append(el(doc, 'div', 'wave-block'), [
        append(el(doc, 'div', 'wave-head', 'queued'), [el(doc, 'span', 'wave-count', queued.length)]),
      ]);
      queued.forEach(function (task) {
        queuedBlock.appendChild(taskRow(doc, view, task));
      });
      out.appendChild(queuedBlock);
    }
    return out;
  }

  /**
   * The meta text of a dimension row: the run state while the dimension has
   * not finished, `skipped · <reason>` for a skipped one, else the finding
   * count.
   * @param {{status: string, findings?: number, reason?: string}} dim
   * @returns {string}
   */
  function dimensionMeta(dim) {
    if (dim.status === 'in_progress') return 'running';
    if (dim.status === 'pending') return 'queued';
    if (dim.status === 'skipped') return dim.reason ? 'skipped · ' + dim.reason : 'skipped';
    return plural(dim.findings || 0, 'finding', 'findings');
  }

  /**
   * One dimension row: lamp, name, and meta text. A count above 0 is amber.
   * @param {Document} doc
   * @param {object} view
   * @param {{name: string, status: string, findings?: number, reason?: string}} dim
   * @returns {Element} div.dim-row
   */
  function dimensionRow(doc, view, dim) {
    var meta = el(doc, 'span', (dim.findings || 0) > 0 ? 'dim-meta has-findings' : 'dim-meta', dimensionMeta(dim));
    return append(el(doc, 'div', 'dim-row dim-cols'), [lamp(doc, lampClass(view, dim.status)), el(doc, 'span', 'dim-name', dim.name), meta]);
  }

  /**
   * The detail key of one finding row. The index is the position of the
   * finding in its list, the same position view.detailItem reads.
   * @param {object} view
   * @param {{id?: string}} [pipeline]
   * @param {string} [dimension] review dimension name
   * @param {number} index
   * @returns {string} '' when the pipeline id or the dimension is missing
   */
  function findingKey(view, pipeline, dimension, index) {
    return view.detailKey('finding', null, { pipeline: pipeline && pipeline.id, dimension: dimension, index: index });
  }

  /**
   * A button that opens the detail viewer. The key goes in data-detail; a row
   * with no key has no data-detail, so a click on it opens nothing.
   * @param {Document} doc
   * @param {string} className
   * @param {string} key a view.detailKey value
   * @returns {Element} button
   */
  function detailButton(doc, className, key) {
    var button = el(doc, 'button', className);
    button.setAttribute('type', 'button');
    if (key) button.setAttribute('data-detail', key);
    return button;
  }

  /**
   * One finding of a review dimension: lamp by severity, text, and severity.
   * Findings of a ship review and of a standalone review use this row.
   * @param {Document} doc
   * @param {object} view
   * @param {{text: string, severity: string, file?: string, line?: string}} finding
   * @param {string} key view.detailKey('finding', ...); '' leaves out data-detail
   * @returns {Element} button.dim-row.dim-find
   */
  function findingRow(doc, view, finding, key) {
    var text = el(doc, 'span', 'dim-name', finding.text);
    var location = view.issueLocation(finding);
    if (location) text.setAttribute('title', location);
    return append(detailButton(doc, 'dim-row dim-find', key), [
      lamp(doc, LAMP_BY_TONE[view.severityTone(finding.severity)] || 'stalled'),
      text,
      el(doc, 'span', 'dim-meta', finding.severity),
    ]);
  }

  /**
   * One dimension card: the dimension row, then its finding rows in one
   * div.dim-findings. A dimension with no finding row gives the dimension row
   * alone.
   * @returns {Element} div.dim-card
   */
  function dimensionBlock(doc, view, dim, pipeline) {
    var card = el(doc, 'div', 'dim-card');
    card.appendChild(dimensionRow(doc, view, dim));
    var items = dim.findingItems || [];
    if (items.length > 0) {
      var list = el(doc, 'div', 'dim-findings');
      items.forEach(function (finding, i) {
        if (finding) list.appendChild(findingRow(doc, view, finding, findingKey(view, pipeline, dim.name, i)));
      });
      card.appendChild(list);
    }
    return card;
  }

  /**
   * Dimensions: the review totals line, the review plan totals line, then
   * the dimension rows, each followed by its finding rows. Rows without a
   * wave come first as a flat list. Rows with a wave sit under one `Wave N`
   * heading for each wave, lowest first, in the order the rows arrive. The
   * lamp keeps the run state.
   * @param {Document} doc
   * @param {object} view
   * @param {{dimensions?: Array, reviewTotals?: object, reviewPlan?: object}} detail
   * @param {{id?: string}} [pipeline] the pipeline of the step, for the finding keys
   * @returns {Element} div
   */
  function dimensionsBody(doc, view, detail, pipeline) {
    var out = el(doc, 'div', '');
    if (detail.reviewTotals) out.appendChild(el(doc, 'div', 'round-sum', view.reviewTotalsText(detail.reviewTotals)));
    if (detail.reviewPlan) out.appendChild(el(doc, 'div', 'round-sum', view.reviewPlanText(detail.reviewPlan)));
    var flat = [];
    var groups = {};
    var numbers = [];
    (detail.dimensions || []).forEach(function (dim) {
      if (!(dim.wave > 0)) {
        flat.push(dim);
        return;
      }
      if (!groups[dim.wave]) {
        groups[dim.wave] = [];
        numbers.push(dim.wave);
      }
      groups[dim.wave].push(dim);
    });
    numbers.sort(function (a, b) {
      return a - b;
    });
    // data-pos is the source position of a card or heading. packDimensionGrid
    // reads it to rebuild the source order from the columns.
    var grid = el(doc, 'div', 'dim-grid');
    var pos = 0;
    function place(node) {
      node.setAttribute('data-pos', String(pos++));
      grid.appendChild(node);
    }
    flat.forEach(function (dim) {
      place(dimensionBlock(doc, view, dim, pipeline));
    });
    numbers.forEach(function (number) {
      place(el(doc, 'div', 'wave-head dim-wave', 'Wave ' + number));
      groups[number].forEach(function (dim) {
        place(dimensionBlock(doc, view, dim, pipeline));
      });
    });
    out.appendChild(grid);
    return out;
  }

  var DIM_COLUMN_MIN = 360;
  var DIM_COLUMN_GAP = 12;

  /**
   * Lays the dimension cards of one div.dim-grid in columns of near equal
   * height. A wave heading splits the cards into runs, and each run has its
   * own columns. The page calls this after the grid has a width, and again when
   * the width changes. A grid with no width (a closed tile) stays as it is.
   * The card heights come from the browser, so this is the one render function
   * that reads the layout.
   * @param {Element} grid div.dim-grid built by dimensionsBody
   * @param {object} view
   * @returns {void}
   */
  function packDimensionGrid(grid, view) {
    var width = grid.clientWidth;
    if (!width) return;
    var doc = grid.ownerDocument;
    var count = view.columnCount(width, DIM_COLUMN_MIN, DIM_COLUMN_GAP);
    if (grid.getAttribute('data-packed') === count + ':' + width) return;

    var items = Array.prototype.slice.call(grid.querySelectorAll('.dim-card, .dim-wave'));
    items.sort(function (a, b) {
      return Number(a.getAttribute('data-pos')) - Number(b.getAttribute('data-pos'));
    });
    var runs = [];
    var run = null;
    var rows = [];
    items.forEach(function (item) {
      if (item.classList.contains('dim-wave')) {
        rows.push(item);
        run = null;
        return;
      }
      if (!run) {
        run = [];
        runs.push(run);
        rows.push(run);
      }
      run.push(item);
    });

    while (grid.firstChild) grid.removeChild(grid.firstChild);
    rows.forEach(function (row) {
      if (!Array.isArray(row)) {
        grid.appendChild(row);
        return;
      }
      var columns = [];
      var holder = el(doc, 'div', 'dim-lanes');
      for (var c = 0; c < count; c++) {
        var column = el(doc, 'div', 'dim-lane');
        columns.push(column);
        holder.appendChild(column);
      }
      grid.appendChild(holder);
      // All cards go in the first column to measure them. The columns are equal, so the width is right.
      row.forEach(function (card) {
        columns[0].appendChild(card);
      });
      var heights = row.map(function (card) {
        return card.offsetHeight + DIM_COLUMN_GAP;
      });
      view.balanceColumns(heights, count).forEach(function (indexes, c) {
        indexes.forEach(function (i) {
          columns[c].appendChild(row[i]);
        });
      });
    });
    grid.setAttribute('data-packed', count + ':' + width);
  }

  // Findings listed under each explorer; the rest is the `N more` line.
  var EXPLORER_SAMPLES = 2;

  /**
   * Explorers: name, `N findings`, the first findings, and `N more`. A ref
   * is text, never a link, even when it is a URL. A ship plan step also
   * lists its review rounds: when `detail.rounds` is not empty, the rounds
   * table (roundsBody) follows under a `review rounds` heading, outside the
   * explorer grid.
   * @param {Document} doc
   * @param {object} view
   * @param {{explorers?: Array, rounds?: Array}} detail
   * @returns {Element} div.waves, or a div that holds div.waves and the rounds
   *   table when `detail.rounds` is not empty
   */
  function explorersBody(doc, view, detail) {
    var out = el(doc, 'div', 'waves');
    (detail.explorers || []).forEach(function (explorer) {
      var head = append(el(doc, 'div', 'wave-head'), [
        lamp(doc, lampClass(view, explorer.status)),
        el(doc, 'span', '', explorer.name),
        el(doc, 'span', 'count-badge', plural(explorer.total || 0, 'finding', 'findings')),
      ]);
      var block = append(el(doc, 'div', 'wave-block'), [head]);
      var shown = (explorer.findings || []).slice(0, EXPLORER_SAMPLES);
      shown.forEach(function (finding) {
        var text = el(doc, 'span', 'find-text', finding.summary);
        text.setAttribute('title', finding.summary || '');
        var row = append(el(doc, 'div', 'find-row'), [text]);
        if (finding.ref) row.appendChild(el(doc, 'span', 'find-ref', finding.ref));
        block.appendChild(row);
      });
      var more = view.explorerMore(explorer, shown.length);
      if (more > 0) block.appendChild(el(doc, 'div', 'find-more', more + ' more'));
      out.appendChild(block);
    });
    if ((detail.rounds || []).length === 0) return out;
    return append(el(doc, 'div', ''), [out, el(doc, 'div', 'wave-head', 'review rounds'), roundsBody(doc, view, detail)]);
  }

  function strongLine(doc, cls, parts) {
    var line = el(doc, 'div', cls);
    parts.forEach(function (part) {
      line.appendChild(part.strong ? el(doc, 'strong', '', part.text) : el(doc, 'span', '', part.text));
    });
    return line;
  }

  // The count with its unit word: the singular when n is 1.
  function countWord(n, one, many) {
    return ' ' + (n === 1 ? one : many);
  }

  /**
   * The totals line of the review rounds: `N iterations · V violations · F
   * fixes`, with `(sum)` at the end when the totals are sums of the per-round
   * counts and not counts of distinct findings. The server computes the
   * totals; the page only shows them.
   * @param {Document} doc
   * @param {{iterations: number, violations: number, fixes: number, distinct: boolean}} totals
   * @returns {Element} div.round-sum
   */
  function roundTotalsLine(doc, totals) {
    var iterations = totals.iterations || 0;
    var violations = totals.violations || 0;
    var fixes = totals.fixes || 0;
    return strongLine(doc, 'round-sum', [
      { strong: true, text: iterations },
      { text: countWord(iterations, 'iteration', 'iterations') + ' · ' },
      { strong: true, text: violations },
      { text: countWord(violations, 'violation', 'violations') + ' · ' },
      { strong: true, text: fixes },
      { text: countWord(fixes, 'fix', 'fixes') + (totals.distinct ? '' : ' (sum)') },
    ]);
  }

  /**
   * One answered finding of a plan review: `<choice> · <id> · <text> — <reason>`.
   * The ` — <reason>` part is left out when the reason is empty.
   * @param {Document} doc
   * @param {{id: string, text: string, choice: string, reason: string}} outcome
   * @returns {Element} div.find-row
   */
  function outcomeRow(doc, outcome) {
    var line = outcome.choice + ' · ' + outcome.id + ' · ' + outcome.text + (outcome.reason ? ' — ' + outcome.reason : '');
    var text = el(doc, 'span', 'find-text', line);
    text.setAttribute('title', line);
    return append(el(doc, 'div', 'find-row'), [text]);
  }

  /**
   * Rounds: the totals line from `roundTotals` (no line when the server sent
   * none), the `REPAIR LIMIT REACHED` flag, one row for each answered finding,
   * a head row, then one row for each round with one chip for each lens
   * verdict. The page does not add up the per-round counts.
   * @param {Document} doc
   * @param {object} view
   * @param {{rounds?: Array, roundTotals?: object, repairLimit?: boolean, outcomes?: Array}} detail
   * @returns {Element} div
   */
  function roundsBody(doc, view, detail) {
    var rounds = detail.rounds || [];
    var out = el(doc, 'div', '');
    if (detail.roundTotals) out.appendChild(roundTotalsLine(doc, detail.roundTotals));
    if (detail.repairLimit) {
      out.appendChild(append(el(doc, 'div', 'lens-chips'), [el(doc, 'span', 'lens-chip issues', 'REPAIR LIMIT REACHED')]));
    }
    (detail.outcomes || []).forEach(function (outcome) {
      out.appendChild(outcomeRow(doc, outcome));
    });
    out.appendChild(
      append(el(doc, 'div', 'round-row head'), [
        el(doc, 'span', '', 'round'),
        el(doc, 'span', '', 'issues found'),
        el(doc, 'span', '', 'fixed'),
        el(doc, 'span', '', 'lens verdicts'),
      ])
    );
    rounds.forEach(function (r) {
      var chips = el(doc, 'span', 'lens-chips');
      (r.lenses || []).forEach(function (lens) {
        var ok = lens.verdict === 'Approved';
        chips.appendChild(el(doc, 'span', ok ? 'lens-chip ok' : 'lens-chip issues', lens.name + ' · ' + (ok ? 'approved' : 'issues')));
      });
      out.appendChild(
        append(el(doc, 'div', 'round-row'), [
          el(doc, 'span', 'round-n', 'round ' + r.n),
          el(doc, 'span', '', r.found ? r.found : 'none'),
          el(doc, 'span', '', r.found ? r.fixed || 0 : '–'),
          chips,
        ])
      );
    });
    return out;
  }

  /**
   * Findings of one review dimension, one findingRow for each. A standalone
   * review step is one dimension, so the step name is the dimension name in
   * the finding keys.
   * @param {Document} doc
   * @param {object} view
   * @param {{findings?: Array}} detail
   * @param {{id?: string}} [pipeline] the pipeline of the step, for the finding keys
   * @param {{name?: string}} [step] the step of the detail
   * @returns {Element} div, or p.generic-line `No findings.`
   */
  function findingsBody(doc, view, detail, pipeline, step) {
    var findings = detail.findings || [];
    if (findings.length === 0) return el(doc, 'p', 'generic-line', 'No findings.');
    var out = el(doc, 'div', '');
    findings.forEach(function (finding, i) {
      out.appendChild(findingRow(doc, view, finding, findingKey(view, pipeline, step && step.name, i)));
    });
    return out;
  }

  /**
   * Guardrails of a plan setup station, on one line:
   * `N guardrails loaded (E error, W warning)`, or
   * `No plan guardrails configured` when none is loaded.
   * @param {Document} doc
   * @param {object} view
   * @param {{guardrails?: {total: number, error: number, warning: number}}} detail
   * @returns {Element} p.generic-line
   */
  function guardrailsBody(doc, view, detail) {
    var counts = detail.guardrails || {};
    var total = counts.total || 0;
    if (total === 0) return el(doc, 'p', 'generic-line', 'No plan guardrails configured');
    return el(
      doc,
      'p',
      'generic-line',
      plural(total, 'guardrail', 'guardrails') + ' loaded (' + (counts.error || 0) + ' error, ' + (counts.warning || 0) + ' warning)'
    );
  }

  /**
   * The result of a step, as one text line.
   * @param {Document} doc
   * @param {object} view
   * @param {{result?: string}} detail
   * @returns {Element} p.generic-line
   */
  function resultBody(doc, view, detail) {
    return el(doc, 'p', 'generic-line', detail.result);
  }

  // Lamp classes by the status of one fix of a received-review step.
  var LAMP_BY_FIX = { fixed: 'completed', fixing: 'running', failed: 'failed', queued: 'stalled', deferred: 'stalled' };

  /**
   * One fix of a received-review step: lamp by status, severity chip, the
   * finding title with its file and line under it, and the status word.
   * @param {Document} doc
   * @param {{title: string, severity: string, file?: string, line?: number|null, status: string}} item
   * @returns {Element} div.fix-row
   */
  function fixRow(doc, item) {
    var where = (item.file || '') + (item.line ? ':' + item.line : '');
    var main = append(el(doc, 'div', 'fix-main'), [el(doc, 'div', 'fix-title', item.title), where ? el(doc, 'div', 'fix-where', where) : null]);
    return append(el(doc, 'div', 'fix-row'), [
      lamp(doc, LAMP_BY_FIX[item.status] || 'stalled'),
      el(doc, 'span', 'sev sev-' + item.severity, item.severity),
      main,
      el(doc, 'span', 'fix-status ' + item.status, item.status),
    ]);
  }

  /**
   * Fixes of a received-review step: the progress line `F of N fixed · X
   * fixing · Y failed`, a progress bar, then one row for each fix. The line
   * leaves out a count of 0, except the fixed count. A step with no fix gives
   * `p.generic-line` `No fixes yet.`
   * @param {Document} doc
   * @param {object} view
   * @param {{fixes?: Array}} detail
   * @returns {Element} div, or p.generic-line
   */
  function fixesBody(doc, view, detail) {
    var items = detail.fixes || [];
    if (items.length === 0) return el(doc, 'p', 'generic-line', 'No fixes yet.');
    var counts = view.fixCounts(items);
    var parts = [
      { strong: true, text: counts.fixed },
      { text: ' of ' },
      { strong: true, text: counts.total },
      { text: ' fixed' },
    ];
    ['fixing', 'queued', 'failed', 'deferred'].forEach(function (status) {
      if (counts[status] === 0) return;
      parts.push({ text: ' · ' });
      parts.push({ strong: true, text: counts[status] });
      parts.push({ text: ' ' + status });
    });
    var bar = el(doc, 'progress', 'fix-progress');
    bar.setAttribute('max', String(counts.total));
    bar.setAttribute('value', String(counts.fixed));
    bar.setAttribute('aria-label', 'Fixes done');
    var out = append(el(doc, 'div', 'fixes'), [strongLine(doc, 'round-sum', parts), bar]);
    var list = el(doc, 'div', 'fix-list');
    items.forEach(function (item) {
      list.appendChild(fixRow(doc, item));
    });
    out.appendChild(list);
    return out;
  }

  // The order of the review queue. Open work first, then findings with no
  // fix record, then the closed ones.
  var QUEUE_STATUS_RANK = { fixing: 0, queued: 1, failed: 2, open: 3, deferred: 4, fixed: 5, below: 6 };
  var QUEUE_SEVERITY_RANK = { critical: 0, high: 1, medium: 2, low: 3, info: 4 };

  // One chip of the review queue filter. kind is 'dim' or 'src'.
  function queueChip(doc, pipelineId, kind, value, label, count, on) {
    var chip = el(doc, 'button', 'chip');
    chip.setAttribute('type', 'button');
    chip.setAttribute('data-q-pipe', pipelineId);
    chip.setAttribute('data-q-' + kind, value);
    chip.setAttribute('aria-pressed', String(on));
    return append(chip, [el(doc, 'span', '', label), el(doc, 'span', 'chip-n', count)]);
  }

  /**
   * The review queue of a ship run, from `detail.reviewQueue`. The review
   * totals line, the queue line `F of N fixed · …` with a progress bar, a row
   * of source chips (local review, PR comments), a row of dimension chips,
   * then one row for each finding: lamp
   * and word by fix status, severity chip, title, and file, line and
   * dimension. Each row opens the finding in the detail viewer.
   * @param {Document} doc
   * @param {object} view
   * @param {{reviewQueue: {threshold?: string, unrouted?: number, reason?: string, rows?: Array}, dimensions?: Array, reviewTotals?: object, queueFilter?: {dim: string, src: string}, runLive?: boolean}} detail
   * @param {{id?: string}} pipeline
   * @returns {Element} div.review-queue
   */
  function reviewQueueBody(doc, view, detail, pipeline) {
    var filter = detail.queueFilter || { dim: 'all', src: 'all' };
    var out = el(doc, 'div', 'review-queue');
    if (detail.reviewTotals) out.appendChild(el(doc, 'div', 'round-sum', view.reviewTotalsText(detail.reviewTotals)));

    // The review threshold of the run: a finding below it is not fixed. It
    // goes to the deferred list (source review-below-threshold).
    var thresholdLine = el(doc, 'div', 'round-sum q-threshold');
    var threshold = detail.reviewQueue.threshold;
    append(thresholdLine, [
      el(doc, 'span', '', 'Fix threshold: '),
      el(doc, 'strong', '', threshold),
      el(doc, 'span', '', ' · findings below it go to the deferred list'),
    ]);
    out.appendChild(thresholdLine);

    var rows = [];
    var dims = [];
    var dimCount = {};
    (detail.reviewQueue.rows || []).forEach(function (row, i) {
      if (row.dimension) dimCount[row.dimension] = (dimCount[row.dimension] || 0) + 1;
      rows.push({ dim: row.dimension, index: i, finding: row, status: row.status, order: i });
    });
    Object.keys(dimCount).forEach(function (name) {
      dims.push({ name: name, count: dimCount[name] });
    });

    var counts = { fixed: 0, fixing: 0, queued: 0, failed: 0, deferred: 0, open: 0, below: 0, pr: 0 };
    rows.forEach(function (r) {
      counts[r.status] = (counts[r.status] || 0) + 1;
      if (r.finding.origin === 'pr-comment') counts.pr++;
    });
    // Only the findings at or above the threshold qualify for a fix.
    var qualified = rows.length - counts.below;
    var parts = [{ strong: true, text: counts.fixed }, { text: ' of ' }, { strong: true, text: qualified }, { text: ' fixed' }];
    ['fixing', 'queued', 'failed', 'deferred', 'open', 'below'].forEach(function (status) {
      if (!counts[status]) return;
      parts.push({ text: ' · ' });
      parts.push({ strong: true, text: counts[status] });
      var word = ' ' + status;
      if (status === 'open') word = detail.runLive ? ' waiting for a fix' : ' with no fix record';
      if (status === 'below') word = ' below threshold';
      parts.push({ text: word });
    });
    var line = strongLine(doc, 'round-sum', parts);
    var bar = el(doc, 'progress', 'fix-progress');
    bar.setAttribute('max', String(qualified || 1));
    bar.setAttribute('value', String(counts.fixed));
    bar.setAttribute('aria-label', 'Qualified findings fixed');
    append(out, [line, bar]);
    var queue = detail.reviewQueue;
    if (queue.unrouted > 0) {
      out.appendChild(el(doc, 'p', 'generic-line', queue.unrouted + (queue.unrouted === 1 ? ' finding' : ' findings') + ' not routed yet'));
    }
    if (queue.reason === 'all-below-threshold') {
      var found = (detail.reviewTotals && detail.reviewTotals.found) || rows.length;
      out.appendChild(el(doc, 'p', 'generic-line', 'All ' + found + (found === 1 ? ' finding' : ' findings') + ' below threshold'));
    }

    var id = (pipeline && pipeline.id) || '';
    var srcRow = el(doc, 'div', 'chips q-filter');
    srcRow.setAttribute('role', 'group');
    srcRow.setAttribute('aria-label', 'Filter by source');
    var remote = queueChip(doc, id, 'src', 'pr', 'PR comments', counts.pr, filter.src === 'pr');
    append(srcRow, [
      queueChip(doc, id, 'src', 'all', 'all sources', rows.length, filter.src === 'all'),
      queueChip(doc, id, 'src', 'local', 'local review', rows.length - counts.pr, filter.src === 'local'),
      remote,
    ]);
    var dimRow = el(doc, 'div', 'chips q-filter');
    dimRow.setAttribute('role', 'group');
    dimRow.setAttribute('aria-label', 'Filter by dimension');
    dimRow.appendChild(queueChip(doc, id, 'dim', 'all', 'all dimensions', rows.length, filter.dim === 'all'));
    dims.forEach(function (d) {
      dimRow.appendChild(queueChip(doc, id, 'dim', d.name, d.name, d.count, filter.dim === d.name));
    });
    var clean = (detail.dimensions || []).filter(function (d) { return !d.findings; }).length;
    if (clean > 0) dimRow.appendChild(el(doc, 'span', 'q-clean', '+' + clean + ' clean'));
    append(out, [srcRow, dimRow]);

    var shown = rows.filter(function (r) {
      if (filter.src === 'pr' && r.finding.origin !== 'pr-comment') return false;
      if (filter.src === 'local' && r.finding.origin !== 'local-review') return false;
      return filter.dim === 'all' || r.dim === filter.dim;
    });
    shown.sort(function (a, b) {
      var s = QUEUE_STATUS_RANK[a.status] - QUEUE_STATUS_RANK[b.status];
      if (s) return s;
      var rank = function (sev) {
        return Object.prototype.hasOwnProperty.call(QUEUE_SEVERITY_RANK, sev) ? QUEUE_SEVERITY_RANK[sev] : 9;
      };
      var v = rank(a.finding.severity) - rank(b.finding.severity);
      return v || a.order - b.order;
    });
    if (shown.length === 0) {
      out.appendChild(el(doc, 'p', 'generic-line', filter.src === 'pr' ? 'No PR comments in the snapshot yet.' : 'No findings.'));
      return out;
    }
    var list = el(doc, 'div', 'fix-list');
    shown.forEach(function (r) {
      var f = r.finding;
      var where = [(f.file || '') + (f.line ? ':' + f.line : ''), r.dim].filter(Boolean).join(' · ');
      var word = r.status === 'open' ? (detail.runLive ? 'waiting' : 'no record') : r.status === 'below' ? 'below threshold' : r.status;
      var main = append(el(doc, 'div', 'fix-main'), [
        el(doc, 'div', 'fix-title', f.title),
        el(doc, 'div', 'fix-where', where),
      ]);
      list.appendChild(
        append(detailButton(doc, 'fix-row q-row', view.detailKey('queue-row', null, { pipeline: pipeline && pipeline.id, index: r.index })), [
          lamp(doc, LAMP_BY_FIX[r.status] || 'stalled'),
          el(doc, 'span', 'sev sev-' + f.severity, f.severity),
          main,
          el(doc, 'span', 'fix-status ' + r.status, word),
        ])
      );
    });
    out.appendChild(list);
    return out;
  }

  // --- Harden section ---------------------------------------------------------
  // Edit view on the left: each edit that harden applied, by surface and file,
  // with its rationale and patch. Run view on the right: run records, finding
  // funnel, fix pass, held-back proposals, timeline.

  var HARDEN_SURFACES = [
    { key: 'plan-guardrails', label: 'plan guardrails' },
    { key: 'execute-guardrails', label: 'execute guardrails' },
    { key: 'review-dimensions', label: 'review dimensions' },
    { key: 'copilot-instructions', label: 'copilot instructions' },
    { key: 'error-report-skill', label: 'error-report skill' },
    { key: 'skill-recommendation', label: 'skill recommendation' },
  ];
  var HARDEN_ACTIONS = ['add', 'strengthen', 'consolidate', 'repair', 'merge', 'remove'];
  var HARDEN_FUNNEL = [
    { key: 'fixNow', label: 'fix now', tone: 'fix' },
    { key: 'staysDeferred', label: 'stays deferred', tone: 'def' },
    { key: 'evidenceOnly', label: 'evidence only', tone: 'ev' },
    { key: 'suppressed', label: 'suppressed', tone: 'off' },
    { key: 'loneDisagree', label: 'lone disagree', tone: 'off' },
  ];

  function hardenHead(doc, label, count) {
    return append(el(doc, 'div', 'wave-head'), [el(doc, 'span', '', label), count == null ? null : el(doc, 'span', 'count-badge', count)]);
  }

  // The chip of an action. A class comes only from the known actions.
  function hardenAction(doc, action) {
    var known = HARDEN_ACTIONS.indexOf(action) !== -1 ? action : 'other';
    return el(doc, 'span', 'hd-act act-' + known, action || 'edit');
  }

  function patchStats(patch) {
    var stats = { add: 0, del: 0 };
    String(patch).split('\n').forEach(function (line) {
      if (line.charAt(0) === '+') stats.add++;
      else if (line.charAt(0) === '-') stats.del++;
    });
    return stats;
  }

  // The patch of one edit, behind a disclosure: `patch +N −M`, then the diff.
  function hardenPatch(doc, edit) {
    var stats = patchStats(edit.patch);
    var summary = append(el(doc, 'summary', 'hd-patch-sum'), [
      el(doc, 'span', '', 'patch'),
      el(doc, 'span', 'hd-add', '+' + stats.add),
      el(doc, 'span', 'hd-del', '−' + stats.del),
      edit.patchCut ? el(doc, 'span', 'hd-cutflag', 'cut at 1536 bytes') : null,
    ]);
    var diff = el(doc, 'pre', 'hd-diff');
    String(edit.patch).split('\n').forEach(function (line) {
      var kind = line.charAt(0) === '+' ? ' add' : line.charAt(0) === '-' ? ' del' : line.indexOf('@@') === 0 ? ' hunk' : '';
      diff.appendChild(el(doc, 'span', 'hd-line' + kind, line));
    });
    if (edit.patchCut) diff.appendChild(el(doc, 'span', 'hd-line cut', '… patch cut'));
    return append(el(doc, 'details', 'hd-patch'), [summary, diff]);
  }

  // One edit. A record from an older run has no rationale and no patch.
  function hardenEditRow(doc, edit) {
    var why = edit.rationale ? el(doc, 'div', 'hd-why', edit.rationale) : el(doc, 'div', 'hd-why none', 'No rationale recorded.');
    var main = append(el(doc, 'div', 'hd-edit-main'), [why, edit.patch ? hardenPatch(doc, edit) : null]);
    return append(el(doc, 'div', 'hd-edit'), [hardenAction(doc, edit.action), main]);
  }

  // Groups the edits by surface, then by target file. The surfaces come in the
  // order of HARDEN_SURFACES; the files of a surface in the order of their first edit.
  function groupHardenEdits(edits) {
    var surfaces = Object.create(null);
    edits.forEach(function (edit) {
      var key = edit.surface || 'other';
      var group = surfaces[key] || (surfaces[key] = { key: key, count: 0, files: Object.create(null), order: [] });
      var file = edit.targetFile || '';
      if (!group.files[file]) {
        group.files[file] = [];
        group.order.push(file);
      }
      group.files[file].push(edit);
      group.count++;
    });
    var rank = function (key) {
      for (var i = 0; i < HARDEN_SURFACES.length; i++) {
        if (HARDEN_SURFACES[i].key === key) return i;
      }
      return HARDEN_SURFACES.length;
    };
    return Object.keys(surfaces)
      .sort(function (a, b) {
        return rank(a) - rank(b);
      })
      .map(function (key) {
        return surfaces[key];
      });
  }

  function surfaceLabel(key) {
    for (var i = 0; i < HARDEN_SURFACES.length; i++) {
      if (HARDEN_SURFACES[i].key === key) return HARDEN_SURFACES[i].label;
    }
    return key;
  }

  function hardenEdits(doc, node, edits) {
    node.appendChild(hardenHead(doc, 'edits', edits.length));
    if (edits.length === 0) {
      node.appendChild(el(doc, 'p', 'generic-line', 'No edit applied.'));
      return node;
    }
    groupHardenEdits(edits).forEach(function (group) {
      var block = el(doc, 'div', 'hd-surface');
      block.appendChild(
        append(el(doc, 'div', 'hd-surface-head'), [el(doc, 'span', '', surfaceLabel(group.key)), el(doc, 'span', 'count-badge', plural(group.count, 'edit', 'edits'))])
      );
      group.order.forEach(function (file) {
        var fileBlock = el(doc, 'div', 'hd-file');
        if (file) fileBlock.appendChild(el(doc, 'div', 'hd-path', file));
        group.files[file].forEach(function (edit) {
          fileBlock.appendChild(hardenEditRow(doc, edit));
        });
        block.appendChild(fileBlock);
      });
      node.appendChild(block);
    });
    return node;
  }

  // One run record of harden. The snapshot sets `interrupted` on a started
  // record of a run that no longer runs.
  function hardenRunRow(doc, record) {
    var meta = append(el(doc, 'div', 'hd-row-meta'), [
      el(doc, 'span', 'lens-chip' + (record.classification === 'plugin-defect' ? ' issues' : ''), record.classification || 'unknown'),
      el(doc, 'span', '', (record.applied || 0) + ' applied · ' + (record.skipped || 0) + ' skipped'),
      record.interrupted ? el(doc, 'span', 'hd-cutflag', 'interrupted') : null,
    ]);
    var text = el(doc, 'div', 'hd-row-text', record.trigger);
    text.setAttribute('title', record.trigger || '');
    return append(el(doc, 'div', 'hd-row'), [lamp(doc, record.interrupted ? 'stalled' : 'completed'), append(el(doc, 'div', ''), [text, meta])]);
  }

  function hardenFunnel(doc, node, funnel) {
    node.appendChild(hardenHead(doc, 'finding funnel'));
    var max = 1;
    HARDEN_FUNNEL.forEach(function (row) {
      max = Math.max(max, Number(funnel[row.key]) || 0);
    });
    HARDEN_FUNNEL.forEach(function (row) {
      var n = Number(funnel[row.key]) || 0;
      var bar = el(doc, 'progress', 'hd-bar ' + row.tone);
      bar.setAttribute('max', String(max));
      bar.setAttribute('value', String(n));
      bar.setAttribute('aria-label', row.label);
      node.appendChild(append(el(doc, 'div', 'hd-funnel-row'), [el(doc, 'span', '', row.label), bar, el(doc, 'span', 'n', n)]));
    });
    return node;
  }

  // The fix pass: `K of T fixed`. The snapshot keeps no failed count.
  function hardenFixPass(doc, node, pass) {
    node.appendChild(hardenHead(doc, 'fix pass'));
    var total = Number(pass.total) || 0;
    if (total === 0) {
      node.appendChild(el(doc, 'p', 'generic-line', 'No fix pass.'));
      return node;
    }
    var parts = [{ strong: true, text: pass.fixed || 0 }, { text: ' of ' }, { strong: true, text: total }, { text: ' fixed' }];
    var bar = el(doc, 'progress', 'fix-progress');
    bar.setAttribute('max', String(total));
    bar.setAttribute('value', String(pass.fixed || 0));
    bar.setAttribute('aria-label', 'Fixes done');
    return append(node, [strongLine(doc, 'round-sum', parts), bar]);
  }

  // The proposals that harden did not apply. A person decides each one.
  function hardenHeld(doc, node, held) {
    node.appendChild(hardenHead(doc, 'held back for a person', held.length));
    if (held.length === 0) {
      node.appendChild(el(doc, 'p', 'generic-line', 'Nothing held back.'));
      return node;
    }
    held.forEach(function (item) {
      var main = append(el(doc, 'div', 'hd-edit-main'), [
        el(doc, 'div', 'hd-path', item.targetFile),
        el(doc, 'div', 'hd-why', item.label),
        item.deferredId ? el(doc, 'div', 'hd-path', 'deferred item ' + item.deferredId) : null,
      ]);
      node.appendChild(append(el(doc, 'div', 'hd-edit'), [hardenAction(doc, item.action), main]));
    });
    return node;
  }

  // The harden decisions, in stored order. The time shows in the browser time zone.
  function hardenTimeline(doc, view, node, steps) {
    node.appendChild(hardenHead(doc, 'timeline', steps.length));
    steps.forEach(function (item) {
      node.appendChild(append(el(doc, 'div', 'hd-tl'), [el(doc, 'span', 'hd-tl-time', view.clockLabel(item.at) || '—'), el(doc, 'span', 'hd-tl-text', item.decision)]));
    });
    return node;
  }

  /**
   * The harden tile: a marker for run records that could not be read, the
   * edit view, and the run view. `detail.harden` holds the values; a missing
   * list shows as empty and a missing funnel or fix pass shows as zero.
   * @param {Document} doc
   * @param {object} view
   * @param {{harden?: object}} detail
   * @returns {Element} div.hd
   */
  function hardenBody(doc, view, detail) {
    var data = detail.harden || {};
    var out = el(doc, 'div', 'hd');

    var bad = Number(data.malformed) || 0;
    if (bad > 0) {
      var badNode = el(doc, 'div', 'hd-bad', plural(bad, 'harden record', 'harden records') + ' could not be read. The other records show below.');
      badNode.setAttribute('role', 'status');
      out.appendChild(badNode);
    }

    var editsNode = el(doc, 'div', 'hd-edits');
    hardenEdits(doc, editsNode, data.edits || []);

    var clustersNode = el(doc, 'div', 'hd-clusters');
    var clusters = data.clusters || [];
    clustersNode.appendChild(hardenHead(doc, 'run records', clusters.length));
    clusters.forEach(function (record) {
      clustersNode.appendChild(hardenRunRow(doc, record));
    });

    var funnelNode = el(doc, 'div', 'hd-funnel');
    hardenFunnel(doc, funnelNode, data.funnel || {});
    var passNode = el(doc, 'div', 'hd-fixpass');
    hardenFixPass(doc, passNode, data.fixPass || {});
    var heldNode = el(doc, 'div', 'hd-held');
    hardenHeld(doc, heldNode, data.held || []);
    var timelineNode = el(doc, 'div', 'hd-timeline');
    hardenTimeline(doc, view, timelineNode, data.timeline || []);

    var run = append(el(doc, 'div', 'hd-run'), [clustersNode, funnelNode, passNode, heldNode, timelineNode]);
    return append(out, [append(el(doc, 'div', 'hd-cols'), [editsNode, run])]);
  }

  // Body builder by detail kind: (doc, view, detail, pipeline, step) -> Element.
  var TILE_BODIES = {
    harden: hardenBody,
    waves: wavesBody,
    dimensions: dimensionsBody,
    explorers: explorersBody,
    rounds: roundsBody,
    findings: findingsBody,
    guardrails: guardrailsBody,
    result: resultBody,
    fixes: fixesBody,
  };

  /**
   * The tile of one step with a section. A step of a finished run whose
   * detail is not loaded yet (detailKind, no detail) shows the text of the
   * load state of the run (view.detailText of pipeline.detailEntry) in
   * place of the body. The tile width follows the detailKind, so it does not
   * change when the detail loads.
   * @param {Document} doc
   * @param {object} view
   * @param {{commitWaves?: boolean, detailEntry?: object}} pipeline
   * @param {{name: string, status: string, detail?: object, detailKind?: string}} step
   * @param {number} index the station index of the step
   * @param {boolean} open
   * @param {boolean} selected true for the step of the marked station
   * @returns {Element} details.step-sec with data-section set to the step name
   */
  function stepTile(doc, view, pipeline, step, index, open, selected) {
    var detail = step.detail || {};
    var wide = view.isWideSection(step.detail || { kind: step.detailKind });
    var cls = 'step-sec' + (wide ? ' wide' : '') + (selected ? ' selected' : '');
    var details = tile(doc, cls, step.name, lampClass(view, step.status), view.sectionMeta(step), open);
    var body = detail.reviewQueue ? reviewQueueBody : TILE_BODIES[detail.kind];
    if (!step.detail && step.detailKind) {
      details.appendChild(el(doc, 'p', 'detail-state', view.detailText(pipeline.detailEntry, 'run')));
    } else if (body) details.appendChild(body(doc, view, detail, pipeline, step));
    var rows = instructionRows(doc, step.instructions);
    if (rows) details.appendChild(rows);
    return details;
  }

  // The longest instruction text a row shows. The title attribute holds the full text.
  var INSTRUCTION_TEXT_MAX = 60;

  // Instruction status -> lamp class. "not run" has a space, so its class has a dash.
  var LAMP_BY_INSTRUCTION = {
    pending: 'lamp-pending',
    running: 'lamp-running',
    done: 'lamp-done',
    failed: 'lamp-failed',
    'not run': 'lamp-not-run',
  };

  /**
   * One instruction row: lamp, label, short text, outcome. The text and the
   * outcome go in with textContent and setAttribute, never as markup.
   * @param {Document} doc
   * @param {{key: string, number: number, source: string, text: string, status: string, outcome?: string}} item
   * @returns {Element} div.instr-row
   */
  function instructionRow(doc, item) {
    var text = String(item.text == null ? '' : item.text);
    var shown = text.length > INSTRUCTION_TEXT_MAX ? text.slice(0, INSTRUCTION_TEXT_MAX) + '…' : text;
    var status = String(item.status == null ? '' : item.status);
    var lampCls = Object.prototype.hasOwnProperty.call(LAMP_BY_INSTRUCTION, status) ? LAMP_BY_INSTRUCTION[status] : 'lamp-pending';
    var row = el(doc, 'div', 'instr-row');
    row.setAttribute('data-status', status);
    var textNode = el(doc, 'span', 'instr-text', shown);
    textNode.setAttribute('title', text);
    var parts = [lamp(doc, lampCls), el(doc, 'span', 'instr-label', item.key + ' #' + item.number + ' (' + item.source + ')'), textNode];
    if (item.outcome) {
      var outcome = el(doc, 'span', 'instr-outcome', item.outcome);
      outcome.setAttribute('title', item.outcome);
      parts.push(outcome);
    }
    return append(row, parts);
  }

  /**
   * The instruction rows of a step: one row for each record, in list order.
   * @param {Document} doc
   * @param {Array<object>} [instructions] the instructions of a step
   * @returns {Element|null} div.instr-list, null when there are no records
   */
  function instructionRows(doc, instructions) {
    if (!instructions || instructions.length === 0) return null;
    var list = el(doc, 'div', 'instr-list');
    for (var i = 0; i < instructions.length; i++) {
      if (instructions[i]) list.appendChild(instructionRow(doc, instructions[i]));
    }
    return list;
  }

  /**
   * The end group of a run: its label, then the rows of the instructions that
   * belong to no step. It shows after the last step tile.
   * @param {Document} doc
   * @param {{endInstructions?: Array, endLabel?: string}} pipeline
   * @returns {Element|null} div.end-group, null when the run has no end instructions
   */
  function endGroup(doc, pipeline) {
    var rows = instructionRows(doc, pipeline && pipeline.endInstructions);
    if (!rows) return null;
    var group = el(doc, 'div', 'end-group');
    return append(group, [el(doc, 'div', 'end-label', pipeline.endLabel || 'end of run'), rows]);
  }

  /**
   * One tile for each step with a section, in track order. A step with no
   * section gives no tile. Step tiles are open unless the user closed them.
   * @param {Document} doc
   * @param {object} view
   * @param {{steps?: Array}} pipeline
   * @param {{key: string, closed?: Object<string, boolean>, selected?: number}} state
   *   key is the pipelineKey of the block
   * @returns {Array<Element>}
   */
  function stepTiles(doc, view, pipeline, state) {
    var steps = (pipeline && pipeline.steps) || [];
    var out = [];
    for (var i = 0; i < steps.length; i++) {
      if (!view.hasSection(steps[i])) continue;
      var open = tileOpen(state && state.closed, view.sectionKey(state && state.key, steps[i].name), true);
      out.push(stepTile(doc, view, pipeline, steps[i], i, open, !!state && state.selected === i));
    }
    return out;
  }

  /**
   * The issues tile: `N open`, then one row for each issue, highest severity
   * first: severity chip, rationale (2 lines at most; the detail viewer shows
   * all of it), and location. The stalled issue shows the age of the last
   * update in place of a location. Each row is a button whose data-detail
   * key is the pipeline id and the row index. The count is view.issueTotal,
   * so a finished run shows its issueCount before its issue list loads.
   * @param {Document} doc
   * @param {object} view
   * @param {{issues?: Array, issueCount?: number, updatedAt?: string}} pipeline
   * @param {boolean} open
   * @param {Date|number} now
   * @param {string} [tz] IANA time zone; the local zone when absent
   * @returns {Element|null} null when the pipeline has no issues
   */
  function issuesTile(doc, view, pipeline, open, now, tz) {
    var issues = (pipeline && pipeline.issues) || [];
    var total = view.issueTotal(pipeline);
    if (total === 0) return null;
    var hot = issues.some(function (issue) {
      return issue.severity === 'critical' || issue.severity === 'high';
    });
    var details = tile(doc, 'step-sec span2', 'issues', hot ? 'failed' : 'running', total + ' open', open);
    // Highest severity first. The row keeps the position of its issue in the list for the detail key.
    view.severityOrder(issues).forEach(function (i) {
      var issue = issues[i];
      var main = append(el(doc, 'div', 'issue-main'), [el(doc, 'div', 'issue-text', issue.text)]);
      var location = view.issueLocation(issue);
      if (issue.source === 'pipeline') {
        var age = view.relativeWhen(pipeline.updatedAt, now, tz);
        location = age ? 'last update ' + age : '';
      }
      if (location) main.appendChild(el(doc, 'div', 'issue-path', location));
      var row = detailButton(doc, 'issue-row', view.detailKey('issue', null, { pipeline: pipeline.id, index: i }));
      details.appendChild(append(row, [el(doc, 'span', 'sev sev-' + issue.severity, issue.severity), main]));
    });
    return details;
  }

  // Mark of the largest command group in the group table.
  var MAJORITY_GLYPH = '◆';

  // 0.67 -> '67%'. The server rounds the share to 2 decimals.
  function sharePercent(share) {
    return Math.round((share || 0) * 100) + '%';
  }

  /**
   * The command group table of a session: one row for each group with the
   * label, the count, the share, and a mark on the majority group. The
   * server sends the groups largest first and sets `majority`; the page
   * does not sort or count.
   * @param {Document} doc
   * @param {Array<{label: string, count: number, share: number, majority: boolean}>} groups
   * @returns {Element|null} table.cmd-groups, or null for no groups
   */
  function commandGroupTable(doc, groups) {
    var list = groups || [];
    if (list.length === 0) return null;
    var headRow = el(doc, 'tr', '');
    ['command', 'count', 'share', 'majority'].forEach(function (name) {
      headRow.appendChild(el(doc, 'th', '', name));
    });
    var body = el(doc, 'tbody', '');
    list.forEach(function (group) {
      var mark = el(doc, 'td', 'cg-mark');
      if (group.majority) {
        var glyph = el(doc, 'span', 'cg-glyph', MAJORITY_GLYPH);
        glyph.setAttribute('aria-hidden', 'true');
        append(mark, [glyph, el(doc, 'span', 'sr-only', 'yes')]);
      }
      body.appendChild(
        append(el(doc, 'tr', group.majority ? 'cg-row majority' : 'cg-row'), [
          el(doc, 'td', 'cg-label', group.label),
          el(doc, 'td', 'cg-count', group.count),
          el(doc, 'td', 'cg-share', sharePercent(group.share)),
          mark,
        ])
      );
    });
    return append(el(doc, 'table', 'cmd-groups'), [append(el(doc, 'thead', ''), [headRow]), body]);
  }

  /**
   * The session tile: closed unless the user opened it. Counts in the
   * summary; open, the short id, the command group table (only when the
   * session ran commands), then one row for each timeline event.
   * @param {Document} doc
   * @param {object} view
   * @param {{id: string, active?: boolean, counts?: object, commandGroups?: Array, timeline?: Array}|null} session
   * @param {boolean} open
   * @param {string} [tz] IANA time zone; the local zone when absent
   * @returns {Element|null} null when there is no session
   */
  function sessionTile(doc, view, session, open, tz) {
    if (!session) return null;
    var counts = session.counts || {};
    var meta = [
      plural(counts.prompts || 0, 'prompt', 'prompts'),
      plural(counts.commands || 0, 'command', 'commands'),
      plural(counts.mcpCalls || 0, 'mcp call', 'mcp calls'),
    ].join(' · ');
    var details = tile(doc, 'step-sec span2', 'session', session.active ? 'running' : 'stalled', meta, open);
    var id = el(doc, 'div', 'sec-id', 'id ' + view.shortId(session.id));
    id.setAttribute('title', session.id || '');
    append(details, [id, commandGroupTable(doc, session.commandGroups || [])]);
    // The page snapshot has no timeline; it loads when the tile opens.
    if (!session.timeline) details.appendChild(el(doc, 'p', 'detail-state', view.detailText(session.detailEntry, 'session')));
    (session.timeline || []).forEach(function (event) {
      details.appendChild(
        append(el(doc, 'div', 'timeline-row'), [
          el(doc, 'span', 't-time', view.clockLabel(event.at, tz)),
          el(doc, 'span', 't-kind', event.kind),
          el(doc, 'span', 't-text', event.text),
        ])
      );
    });
    return details;
  }

  /**
   * One pipeline block: the wait banner (only with an attention), the head,
   * then the track panel with the track and div.step-detail: the step tiles,
   * the issues tile, and the session tile. A block with an attention has the
   * class `attn`.
   * @param {Document} doc
   * @param {object} view
   * @param {{root: string, name: string, sessions?: Array}} repo
   * @param {object} pipeline
   * @param {{collapsed: boolean, selected: number, closed?: Object<string, boolean>, now?: (Date|number), tz?: string}} state
   *   closed holds the user's tile choices by sectionKey: true closed, false opened
   * @returns {Element} article.pipe-block with data-key and data-id
   */
  function pipelineBlock(doc, view, repo, pipeline, state) {
    var collapsed = !!(state && state.collapsed);
    var selected = state && typeof state.selected === 'number' ? state.selected : view.defaultStationIndex(pipeline.steps);
    var closed = (state && state.closed) || {};
    var now = state && state.now != null ? state.now : Date.now();
    var tz = state && state.tz;
    var session = view.pickSession(pipeline, repo.sessions);
    var key = view.pipelineKey(repo, pipeline);

    var cls = 'pipe-block' + (collapsed ? ' collapsed' : '') + (pipeline.attention ? ' attn' : '');
    var block = el(doc, 'article', cls);
    block.setAttribute('data-key', key);
    block.setAttribute('data-id', pipeline.id);

    var detail = append(el(doc, 'div', 'step-detail'), stepTiles(doc, view, pipeline, { key: key, closed: closed, selected: selected }));
    append(detail, [
      endGroup(doc, pipeline),
      issuesTile(doc, view, pipeline, tileOpen(closed, view.sectionKey(key, 'issues'), true), now, tz),
      sessionTile(doc, view, session, tileOpen(closed, view.sectionKey(key, 'session'), false), tz),
    ]);

    var panel = el(doc, 'div', 'track-panel');
    var wrap = append(el(doc, 'div', 'detail-wrap'), [detail]);
    append(panel, [stationTrack(doc, view, pipeline, selected, now), wrap]);

    // The wait banner comes first, so a collapsed block still shows it.
    if (pipeline.attention) append(block, attentionRows(doc, view, pipeline.attention, now));
    return append(block, [blockHead(doc, view, repo, pipeline, collapsed, view.tileCount(pipeline, session), now), panel]);
  }

  // The columns of the History table, in order. A column with a sort key has a sort control.
  var HISTORY_COLUMNS = ['outcome', 'kind', 'branch', 'repo', 'finished', 'plan', 'ship', 'total'];
  var HISTORY_SORTABLE = { finished: true, plan: true, ship: true, total: true };

  // The key of a History row for the selection: repo root, kind, branch and end time.
  function historyKey(repo, run) {
    return [(repo && repo.root) || '', run.kind || '', run.branch || '', run.endedAt || ''].join('\n');
  }

  // One time cell of the History table: '—' when the value is unknown.
  function historyTime(doc, view, ms) {
    var text = ms === null ? '' : view.formatDuration(ms);
    return el(doc, 'td', 'h-dur', text || '—');
  }

  /**
   * One sortable header cell: th.sortable with aria-sort, and button.sort-btn[attr=name] with the name and an arrow (↕, ▲ or ▼).
   * @param {Document} doc
   * @param {string} name the column name and the sort key
   * @param {{key: string, dir: string}|null} sort the active sort
   * @param {string} attr 'data-hist-sort' | 'data-pp-sort'
   * @returns {Element} th.sortable
   */
  function sortHeader(doc, name, sort, attr) {
    var on = !!sort && sort.key === name;
    var th = el(doc, 'th', 'sortable');
    th.setAttribute('aria-sort', on ? (sort.dir === 'asc' ? 'ascending' : 'descending') : 'none');
    var button = el(doc, 'button', 'sort-btn' + (on ? ' on' : ''));
    button.setAttribute('type', 'button');
    button.setAttribute(attr, name);
    var arrow = el(doc, 'span', 'sort-arrow', on ? (sort.dir === 'asc' ? '▲' : '▼') : '↕');
    arrow.setAttribute('aria-hidden', 'true');
    append(button, [el(doc, 'span', '', name), arrow]);
    th.appendChild(button);
    return th;
  }

  /**
   * The History tab: `Finished runs (n)`, a row of outcome chips that filter
   * the table, and one table of the runs of the repos in scope. The finished,
   * plan, ship and total controls sort the table: a new control starts with the largest
   * value first, and a click on the active control flips the order. With no
   * active control the rows show newest first. Rows do not open.
   * @param {Document} doc
   * @param {object} view
   * @param {Array} repos
   * @param {Set<string>} scope
   * @param {Date|number} now
   * @param {string} [tz] IANA time zone; the local zone when absent
   * @param {{historyOutcome: string, historySort: {key: string, dir: string}|null}} [ui]
   *   the page state; view.defaultUi() when absent
   * @returns {Element} section.list-panel.hist-panel
   */
  function historyTable(doc, view, repos, scope, now, tz, ui) {
    ui = ui || view.defaultUi();
    var outcome = ui.historyOutcome || 'all';
    var sort = ui.historySort || null;
    var all = [];
    var owner = new Map();
    (repos || []).forEach(function (repo) {
      if (!view.inScope(scope, repo.root)) return;
      (repo.history || []).forEach(function (run) {
        all.push(run);
        owner.set(run, repo);
      });
    });
    var runs = view.sortHistory(view.filterHistory(all, outcome), sort);

    var panel = el(doc, 'section', 'list-panel hist-panel');
    var heading = el(doc, 'h2', 'list-title', 'Finished runs ');
    heading.appendChild(el(doc, 'span', 'n', '(' + runs.length + ')'));
    panel.appendChild(heading);
    if (all.length === 0) return append(panel, [emptyState(doc, 'no-history')]);

    // The outcome chips: all, success, failure, partial, then any other outcome
    // of the runs (a plan run ends with 'done'). The chosen chip stays with a
    // count of 0 when a refresh removes its last run.
    var counts = view.historyOutcomeCounts(all);
    if (!Object.prototype.hasOwnProperty.call(counts, outcome)) counts[outcome] = 0;
    var bar = el(doc, 'div', 'hist-filter chips');
    bar.setAttribute('role', 'group');
    bar.setAttribute('aria-label', 'Filter by outcome');
    Object.keys(counts).forEach(function (name) {
      var chip = el(doc, 'button', 'chip');
      chip.setAttribute('type', 'button');
      chip.setAttribute('data-hist-outcome', name);
      chip.setAttribute('aria-pressed', String(name === outcome));
      if (name !== 'all') {
        var mark = el(doc, 'span', 'out ' + name, view.outcomeGlyph(name));
        mark.setAttribute('aria-hidden', 'true');
        chip.appendChild(mark);
      }
      append(chip, [el(doc, 'span', '', name), el(doc, 'span', 'chip-n', counts[name])]);
      bar.appendChild(chip);
    });
    panel.appendChild(bar);
    if (runs.length === 0) return append(panel, [emptyState(doc, 'no-history-outcome')]);

    // The selection: the picked rows among the rows shown.
    var picked = ui.historyPicked || {};
    var pickedCount = runs.filter(function (run) {
      return picked[historyKey(owner.get(run), run)];
    }).length;
    var tools = el(doc, 'div', 'hist-tools');
    var countText = pickedCount === 0 ? 'Select rows to delete them' : pickedCount + ' selected';
    var count = el(doc, 'span', 'hist-picked' + (pickedCount ? ' on' : ''), countText);
    count.setAttribute('aria-live', 'polite');
    // stop-btn gives the frame, the red hover and the disabled look of the header buttons.
    var del = el(doc, 'button', 'stop-btn hist-delete', 'Delete selected');
    del.setAttribute('type', 'button');
    del.setAttribute('data-hist-delete', '');
    del.setAttribute('title', 'Delete the selected runs from the history for good');
    if (pickedCount === 0) del.disabled = true;
    panel.appendChild(append(tools, [count, del]));

    var headRow = el(doc, 'tr', '');
    var allBox = el(doc, 'input', 'hist-pick');
    allBox.setAttribute('type', 'checkbox');
    allBox.setAttribute('data-hist-pick-all', '');
    allBox.setAttribute('aria-label', 'Select all shown runs');
    allBox.checked = pickedCount > 0 && pickedCount === runs.length;
    allBox.indeterminate = pickedCount > 0 && pickedCount < runs.length;
    headRow.appendChild(append(el(doc, 'th', 'h-pick'), [allBox]));
    HISTORY_COLUMNS.forEach(function (name) {
      if (!HISTORY_SORTABLE[name]) {
        headRow.appendChild(el(doc, 'th', '', name));
        return;
      }
      headRow.appendChild(sortHeader(doc, name, sort, 'data-hist-sort'));
    });
    var body = el(doc, 'tbody', '');
    runs.forEach(function (run) {
      var repo = owner.get(run);
      var cells = view.historyCells(run);
      var glyph = el(doc, 'span', '', view.outcomeGlyph(run.outcome));
      glyph.setAttribute('aria-hidden', 'true');
      var outcomeTag = append(el(doc, 'span', 'out ' + run.outcome), [glyph, el(doc, 'span', '', run.outcome)]);
      var repoCell = el(doc, 'td', 'h-repo', repo.name);
      repoCell.setAttribute('title', repo.root);
      var when = el(doc, 'td', 'h-when', view.relativeWhen(run.endedAt, now, tz));
      when.setAttribute('title', run.endedAt || '');
      var planCell = historyTime(doc, view, cells.planMs);
      var totalCell = historyTime(doc, view, cells.totalMs);
      var key = historyKey(repo, run);
      var box = el(doc, 'input', 'hist-pick');
      box.setAttribute('type', 'checkbox');
      box.setAttribute('data-hist-pick', key);
      box.setAttribute('aria-label', 'Select ' + run.kind + ' ' + run.branch + ', ' + (run.endedAt || ''));
      box.checked = !!picked[key];
      // The first cell is the checkbox and has no label. The others follow HISTORY_COLUMNS.
      var tds = [
        append(el(doc, 'td', 'h-pick'), [box]),
        append(el(doc, 'td', ''), [outcomeTag]),
        el(doc, 'td', 'h-kind', run.kind),
        el(doc, 'td', 'h-branch', run.branch),
        repoCell,
        when,
        planCell,
        historyTime(doc, view, cells.shipMs),
        totalCell,
      ];
      HISTORY_COLUMNS.forEach(function (name, i) {
        labelled(tds[i + 1], name);
      });
      body.appendChild(append(el(doc, 'tr', box.checked ? 'picked' : ''), tds));
    });
    var table = append(el(doc, 'table', 'hist'), [append(el(doc, 'thead', ''), [headRow]), body]);
    return append(panel, [table]);
  }

  /**
   * Header counts over every repo; the repo filter does not apply.
   * @param {Document} doc
   * @param {object} view
   * @param {Array} repos
   * @returns {Array<Element>} four spans: running, stalled, failed, waiting
   */
  function headerTotals(doc, view, repos) {
    var counts = view.headerCounts(repos);
    return [
      ['c-run', 'running', counts.running],
      ['c-stall', 'stalled', counts.stalled],
      ['c-fail', 'failed', counts.failed],
      ['c-wait', 'waiting', counts.waiting],
    ].map(function (row) {
      var span = el(doc, 'span', row[0], row[1] + ' · ');
      span.appendChild(el(doc, 'strong', '', row[2]));
      return span;
    });
  }

  function listPanel(doc, title, count) {
    var panel = el(doc, 'section', 'list-panel');
    var heading = el(doc, 'h2', 'list-title', title + ' ');
    heading.appendChild(el(doc, 'span', 'n', '(' + count + ')'));
    panel.appendChild(heading);
    return panel;
  }

  // One activity row, a button: the list keeps the first 200 characters, and
  // the detail viewer shows the full text. data-repo names the repo of the item:
  // two clones of one repo hold items with the same id.
  function activityRow(doc, view, chip, text, meta, key, root) {
    var main = el(doc, 'div', 'act-main');
    var body = el(doc, 'div', 'act-text', view.cutText(text, 200));
    append(main, [body, el(doc, 'div', 'act-meta', meta)]);
    var button = detailButton(doc, 'act-row', key);
    button.setAttribute('data-repo', root || '');
    return append(button, [chip, main]);
  }

  /**
   * The bin button that deletes one item. Each field of ds becomes a data-*
   * attribute, in order; the page reads them back with
   * view.deleteKeyFromDataset.
   * @param {Document} doc
   * @param {object} view
   * @param {string} cls the class of the button, next to `archive-btn`
   * @param {string} name the accessible name
   * @param {string} title the tooltip
   * @param {Object<string, string>} ds kind, repo, the key fields, and label
   * @returns {Element|null} null when view.deleteKeyFromDataset rejects ds,
   *   so a row with an empty key has no bin
   */
  function deleteButton(doc, view, cls, name, title, ds) {
    if (!view.deleteKeyFromDataset(ds)) return null;
    var button = el(doc, 'button', 'archive-btn ' + cls);
    button.setAttribute('type', 'button');
    button.setAttribute('aria-label', name);
    button.setAttribute('title', title);
    Object.keys(ds).forEach(function (field) {
      button.setAttribute('data-' + field, ds[field]);
    });
    return button;
  }

  // An Activity row between its select box and its bin button. The row is a
  // button that opens the detail viewer, and a button cannot hold a control, so
  // both sit next to the row in div.act-item. A row with an empty key has
  // neither of them.
  //   row: an entry of view.activityRows; name: 'deferred item' | 'learning'
  function activityItem(doc, view, button, row, name, label, picked) {
    var box = null;
    if (row.key) {
      box = el(doc, 'input', 'act-pick');
      box.setAttribute('type', 'checkbox');
      box.setAttribute('data-item-pick', row.key);
      box.setAttribute('aria-label', 'Select ' + name + ' ' + label);
      box.checked = picked[row.key] === true;
    }
    var del = deleteButton(
      doc,
      view,
      'act-del',
      'Delete ' + name,
      'Delete this ' + name + ' for good',
      { kind: 'item', repo: row.repo.root || '', id: row.item.id || '', label: label }
    );
    return append(el(doc, 'div', 'act-item' + (box && box.checked ? ' picked' : '')), [box, button, del]);
  }

  // The selection controls of one item box: `select all shown`, the count of
  // the selected rows and `Delete selected`. keys are the itemPickKey values of
  // the rows shown. box is 'deferred' | 'learnings'.
  function itemTools(doc, box, keys, picked) {
    var pickedCount = keys.filter(function (key) {
      return picked[key] === true;
    }).length;
    var all = el(doc, 'input', 'act-pick');
    all.setAttribute('type', 'checkbox');
    all.setAttribute('data-item-pick-all', box);
    all.checked = pickedCount > 0 && pickedCount === keys.length;
    all.indeterminate = pickedCount > 0 && pickedCount < keys.length;
    var label = append(el(doc, 'label', 'act-all'), [all, el(doc, 'span', '', 'select all shown')]);

    var countText = pickedCount === 0 ? 'Select rows to delete them' : pickedCount + ' selected';
    var count = el(doc, 'span', 'act-picked' + (pickedCount ? ' on' : ''), countText);
    count.setAttribute('aria-live', 'polite');

    var del = el(doc, 'button', 'stop-btn act-delete', 'Delete selected');
    del.setAttribute('type', 'button');
    del.setAttribute('data-item-delete', box);
    del.setAttribute('title', 'Delete the selected items for good');
    if (pickedCount === 0) del.disabled = true;
    return append(el(doc, 'div', 'act-tools'), [label, count, del]);
  }

  function metaLine(parts) {
    return parts
      .filter(function (part) {
        return !!part;
      })
      .join(' · ');
  }

  /**
   * One row of filter chips. The chosen chip stays with a count of 0 when a
   * refresh removes its last row.
   * @param {Document} doc
   * @param {string} cls the class of the row, next to `chips`
   * @param {string} label the accessible name of the row
   * @param {string} attr the data attribute that holds the chip name
   * @param {Object<string, number>} counts chip name -> count, in chip order
   * @param {string} chosen the chosen chip name
   * @param {function(string): (Element|null)} mark the mark before the name of a chip
   * @param {string} [title] a visible name in front of the chips, for a panel with two rows
   * @returns {Element} div.chips
   */
  function chipRow(doc, cls, label, attr, counts, chosen, mark, title) {
    if (!Object.prototype.hasOwnProperty.call(counts, chosen)) counts[chosen] = 0;
    var bar = el(doc, 'div', cls + ' chips');
    bar.setAttribute('role', 'group');
    bar.setAttribute('aria-label', label);
    if (title) bar.appendChild(el(doc, 'span', 'chips-name', title));
    Object.keys(counts).forEach(function (name) {
      var chip = el(doc, 'button', 'chip');
      chip.setAttribute('type', 'button');
      chip.setAttribute(attr, name);
      chip.setAttribute('aria-pressed', String(name === chosen));
      append(chip, [name === 'all' ? null : mark(name), el(doc, 'span', '', name), el(doc, 'span', 'chip-n', counts[name])]);
      bar.appendChild(chip);
    });
    return bar;
  }

  /**
   * One read-only row of the Activity tab Preplans box: the title line, the
   * goal line and the meta line of view.preplanSummaryLine, each in a div.
   * It is a div, not a button: the row has no detail viewer, no status menu
   * and no bin button. The Preplans tab keeps those controls. Every text goes
   * in through textContent.
   * @param {Document} doc
   * @param {object} view
   * @param {object} item one view.preplanSummaryItems entry
   * @returns {Element} div.act-row.act-preplan holding div.act-main with
   *   div.pp-name (title), div.act-text (goal) and div.act-meta (meta)
   */
  function preplanSummaryRow(doc, view, item) {
    var line = view.preplanSummaryLine(item);
    var main = append(el(doc, 'div', 'act-main'), [
      el(doc, 'div', 'pp-name', line.title),
      el(doc, 'div', 'act-text', line.goal),
      el(doc, 'div', 'act-meta', line.meta),
    ]);
    return append(el(doc, 'div', 'act-row act-preplan'), [main]);
  }

  /**
   * The Preplans box of the Activity tab: `Preplans (n)` and one
   * preplanSummaryRow for each topic file of the repos in scope, in the order
   * of view.preplanSummaryItems. The collector keeps at most 100 topic files
   * for each repo in a snapshot, so the box shows at most 100 rows for each
   * repo; older topic files are not in the snapshot. With no topic file in
   * scope the box shows the empty state `No preplans.`. The box spans the
   * whole grid row (class act-wide).
   * @param {Document} doc
   * @param {object} view
   * @param {Array} repos
   * @param {Set<string>} scope
   * @returns {Element} section.list-panel.act-wide
   */
  function preplanSummaryPanel(doc, view, repos, scope) {
    var items = view.preplanSummaryItems(repos, scope);
    var panel = listPanel(doc, 'Preplans', items.length);
    panel.className += ' act-wide';
    panel.appendChild(
      items.length > 0
        ? append(
            el(doc, 'div', 'list'),
            items.map(function (item) {
              return preplanSummaryRow(doc, view, item);
            })
          )
        : emptyState(doc, NO_PREPLANS_ACTIVITY)
    );
    return panel;
  }

  /**
   * One read-only row of the Activity tab Research box: the title line and the
   * meta line of view.researchSummaryLine, each in a div. Every text goes in
   * through textContent.
   * @param {Document} doc
   * @param {object} view
   * @param {object} item one view.researchSummaryItems entry
   * @returns {Element} div.act-row.act-research holding div.act-main with
   *   div.pp-name (title) and div.act-meta (meta)
   */
  function researchSummaryRow(doc, view, item) {
    var line = view.researchSummaryLine(item);
    var main = append(el(doc, 'div', 'act-main'), [
      el(doc, 'div', 'pp-name', line.title),
      el(doc, 'div', 'act-meta', line.meta),
    ]);
    return append(el(doc, 'div', 'act-row act-research'), [main]);
  }

  /**
   * The Research box of the Activity tab: `Research (n)`, one
   * researchSummaryRow for each of the newest research files of the repos in
   * scope (view.researchSummaryItems, at most 5), and a link to the Research
   * tab. With no research file in scope the box shows the empty state
   * `No research`. The box has its own class and not act-wide: the Preplans box
   * is the only element of the page with act-wide.
   * @param {Document} doc
   * @param {object} view
   * @param {Array} repos
   * @param {Set<string>} scope
   * @returns {Element} section.list-panel.act-research-box
   */
  function researchSummaryPanel(doc, view, repos, scope) {
    var items = view.researchSummaryItems(repos, scope);
    var panel = listPanel(doc, 'Research', items.length);
    panel.className += ' act-research-box';
    if (items.length === 0) return append(panel, [emptyState(doc, 'no-research')]);
    var link = el(doc, 'a', 'act-link', 'Open the Research tab');
    link.setAttribute('href', '#research');
    return append(panel, [
      append(
        el(doc, 'div', 'list'),
        items.map(function (item) {
          return researchSummaryRow(doc, view, item);
        })
      ),
      append(el(doc, 'p', 'hint'), [link]),
    ]);
  }

  /**
   * The Activity tab: `Open deferred (n)` first, then `Learnings (n)`, both
   * over the repos in scope, then the Preplans box (preplanSummaryPanel),
   * which spans the whole grid row. A row of priority chips and a row of
   * severity chips filter the deferred list; an item must match both. The
   * count of a chip is the count of rows that the list shows after a click on
   * that chip. Both chip rows are hidden when no deferred item is in scope.
   * Each item box has selection controls (itemTools) when it shows a row that
   * can be selected. Each deferred and learning row is a button with a
   * data-detail key (view.detailKey) that opens the item in the detail viewer,
   * in a div.act-item between its select box and its bin button
   * (activityItem). The rows of the Preplans box and of the Research box
   * (researchSummaryPanel) are read only.
   * @param {Document} doc
   * @param {object} view
   * @param {Array} repos
   * @param {Set<string>} scope
   * @param {{deferredPriority: string, deferredSeverity: string, itemPicked: Object<string, boolean>}} [ui]
   *   the page state; view.defaultUi() when absent
   * @returns {Element} div.act-grid with four boxes: Open deferred, Learnings, Preplans, Research
   */
  function activityPanel(doc, view, repos, scope, ui) {
    ui = ui || view.defaultUi();
    var priority = ui.deferredPriority || 'all';
    var severity = ui.deferredSeverity || 'all';
    var picked = ui.itemPicked || {};
    var shown = view.activityRows(repos, scope, ui);
    var allDeferred = view.activityRows(repos, scope, view.defaultUi()).deferred.map(function (row) {
      return row.item;
    });

    // The selection controls and the list of one item box.
    function fillBox(panel, box, rows, draw) {
      var keys = rows
        .map(function (row) {
          return row.key;
        })
        .filter(Boolean);
      if (keys.length > 0) panel.appendChild(itemTools(doc, box, keys, picked));
      panel.appendChild(append(el(doc, 'div', 'list'), rows.map(draw)));
    }

    var deferredPanel = listPanel(doc, 'Open deferred', shown.deferred.length);
    if (allDeferred.length > 0) {
      var dot = function (name) {
        return el(doc, 'span', 'chip-dot sev-' + name);
      };
      append(deferredPanel, [
        chipRow(doc, 'act-filter', 'Filter deferred items by priority', 'data-act-priority',
          view.priorityCounts(view.filterDeferred(allDeferred, 'all', severity)), priority, dot, 'priority'),
        chipRow(doc, 'act-filter', 'Filter deferred items by severity', 'data-act-severity',
          view.severityCounts(view.filterDeferred(allDeferred, priority, 'all')), severity, dot, 'severity'),
      ]);
    }
    if (shown.deferred.length > 0) {
      fillBox(deferredPanel, 'deferred', shown.deferred, function (row) {
        var item = row.item;
        var button = activityRow(
          doc,
          view,
          el(doc, 'span', 'sev sev-' + item.priority, item.priority),
          item.description,
          metaLine([row.repo.name, item.id]),
          view.detailKey('deferred', item),
          row.repo.root
        );
        return activityItem(doc, view, button, row, 'deferred item', item.id || '', picked);
      });
      var hint = el(doc, 'p', 'hint', 'Triage these with ');
      hint.appendChild(el(doc, 'code', '', '/sdlc:deferred'));
      deferredPanel.appendChild(hint);
    } else {
      deferredPanel.appendChild(emptyState(doc, allDeferred.length > 0 ? 'no-deferred-priority' : 'no-deferred'));
    }

    var learningsPanel = listPanel(doc, 'Learnings', shown.learnings.length);
    if (shown.learnings.length > 0) {
      fillBox(learningsPanel, 'learnings', shown.learnings, function (row) {
        var item = row.item;
        var button = activityRow(
          doc,
          view,
          el(doc, 'span', 'sev', 'learning'),
          item.heading,
          metaLine([row.repo.name, item.branch]),
          view.detailKey('learning', item),
          row.repo.root
        );
        return activityItem(doc, view, button, row, 'learning', item.heading || '', picked);
      });
    } else {
      learningsPanel.appendChild(emptyState(doc, 'no-learnings'));
    }

    var preplanBox = preplanSummaryPanel(doc, view, repos, scope);
    var researchBox = researchSummaryPanel(doc, view, repos, scope);
    return append(el(doc, 'div', 'act-grid'), [deferredPanel, learningsPanel, preplanBox, researchBox]);
  }

  // The class and glyph of each preplan status, and of a status outside
  // view.PREPLAN_STATUSES (unknown).
  var PREPLAN_MARKS = {
    'in progress': { cls: 'pp-progress', glyph: '◐' },
    'ready for plan': { cls: 'pp-ready', glyph: '●' },
    paused: { cls: 'pp-paused', glyph: '‖' },
    planned: { cls: 'pp-planned', glyph: '✓' },
    unknown: { cls: 'pp-unknown', glyph: '?' },
  };

  // The status mark of a chip; a chip name outside PREPLAN_MARKS gets the unknown mark.
  function preplanMark(doc, status) {
    var m = PREPLAN_MARKS[status] || PREPLAN_MARKS.unknown;
    var mark = el(doc, 'span', 'pp-status ' + m.cls, m.glyph);
    mark.setAttribute('aria-hidden', 'true');
    return mark;
  }

  /**
   * The status cell of a preplan row: the status glyph and a menu of the
   * statuses of view.PREPLAN_STATUSES. A choice in the menu sets the status of
   * the topic file. A status outside the list shows as a disabled "unknown"
   * entry, so the menu still shows the real value.
   * @param {Document} doc
   * @param {object} view
   * @param {{repo: {root: string}, slug: string, topic?: string, status: string}} item
   * @returns {Element} span.pp-status with the glyph and select.pp-menu
   */
  function preplanStatusMenu(doc, view, item) {
    var label = view.preplanStatus(item.status);
    var m = PREPLAN_MARKS[label];
    var glyph = el(doc, 'span', 'pp-glyph', m.glyph);
    glyph.setAttribute('aria-hidden', 'true');
    var menu = el(doc, 'select', 'pp-menu');
    menu.setAttribute('aria-label', 'Status of ' + (item.topic || item.slug));
    menu.setAttribute('title', 'Change the status of this preplan');
    menu.setAttribute('data-pp-set', item.slug);
    menu.setAttribute('data-repo', item.repo.root || '');
    var values = label === 'unknown' ? ['unknown'].concat(view.PREPLAN_STATUSES) : view.PREPLAN_STATUSES;
    values.forEach(function (value) {
      var option = el(doc, 'option', '', value);
      option.value = value;
      if (value === 'unknown') option.disabled = true;
      if (value === label) option.selected = true;
      menu.appendChild(option);
    });
    return append(el(doc, 'span', 'pp-status pp-set ' + m.cls), [glyph, menu]);
  }

  // The columns of the Preplans table, in order. The last column holds the bin button and has no name.
  var PREPLAN_COLUMNS = ['status', 'topic', 'repo', 'updated', 'duration', ''];
  var PREPLAN_SORTABLE = { repo: true, updated: true, duration: true };

  /**
   * The Preplans tab: `Preplans (n)`, one repo-warning line for each warning
   * of a repo in scope, a row of status chips that filter the table, then one
   * row for each topic file, newest change first. The repo, updated and
   * duration controls sort the table (view.sortPreplans). A status outside
   * view.PREPLAN_STATUSES shows as unknown. The unknown chip always shows,
   * even when its count is 0.
   * @param {Document} doc
   * @param {object} view
   * @param {Array} repos
   * @param {Set<string>} scope
   * @param {{preplanStatus: string, preplanSort: {key: string, dir: string}|null}} [ui]
   *   the page state; view.defaultUi() when absent
   * @returns {Element} section.list-panel.hist-panel.pp-panel
   */
  function preplanPanel(doc, view, repos, scope, ui) {
    ui = ui || view.defaultUi();
    var status = ui.preplanStatus || 'all';
    var all = view.preplanItems(repos, scope);
    var sort = ui.preplanSort || null;
    var items = view.sortPreplans(
      all.filter(function (item) {
        return status === 'all' || view.preplanStatus(item.status) === status;
      }),
      sort
    );

    var panel = el(doc, 'section', 'list-panel hist-panel pp-panel');
    var heading = el(doc, 'h2', 'list-title', 'Preplans ');
    heading.appendChild(el(doc, 'span', 'n', '(' + items.length + ')'));
    panel.appendChild(heading);
    (repos || []).forEach(function (repo) {
      if (!view.inScope(scope, repo.root)) return;
      (repo.warnings || []).forEach(function (w) {
        panel.appendChild(emptyState(doc, 'repo-warning', { name: repo.name, warning: w }));
      });
    });
    if (all.length === 0) return append(panel, [emptyState(doc, 'no-preplans')]);

    var counts = view.preplanStatusCounts(all);
    panel.appendChild(
      chipRow(doc, 'pp-filter', 'Filter by status', 'data-pp-status', counts, status, function (name) {
        return preplanMark(doc, name);
      })
    );
    if (items.length === 0) return append(panel, [emptyState(doc, 'no-preplans-status')]);

    var headRow = el(doc, 'tr', '');
    PREPLAN_COLUMNS.forEach(function (name) {
      headRow.appendChild(PREPLAN_SORTABLE[name] ? sortHeader(doc, name, sort, 'data-pp-sort') : el(doc, 'th', '', name));
    });
    var body = el(doc, 'tbody', '');
    items.forEach(function (item) {
      var remove = deleteButton(doc, view, 'pp-remove', 'Delete preplan', 'Delete this preplan and its topic file', {
        kind: 'preplan',
        repo: item.repo.root || '',
        slug: item.slug,
        path: item.path,
        status: item.status,
        label: item.topic || item.slug,
      });
      var tag = preplanStatusMenu(doc, view, item);
      var topic = append(el(doc, 'td', 'pp-topic'), [
        el(doc, 'div', 'pp-name', item.topic || item.slug),
        el(doc, 'div', 'pp-path', item.path),
      ]);
      var repoCell = el(doc, 'td', 'h-repo', item.repo.name);
      repoCell.setAttribute('title', item.repo.root);
      var when = el(doc, 'td', 'h-when', view.dateLabel(item.updatedAt));
      when.setAttribute('title', item.updatedAt);
      // historyTime shows '—' for null. positiveMs turns the unknown value 0 into null.
      var duration = historyTime(doc, view, view.positiveMs(item.durationMs));
      duration.setAttribute('title', 'Time from the start of the preplan to its last change');
      // The cells follow PREPLAN_COLUMNS. The last column has no name and no label.
      var ppCells = [
        append(el(doc, 'td', ''), [tag]),
        topic,
        repoCell,
        when,
        duration,
        append(el(doc, 'td', 'pp-act'), [remove]),
      ];
      PREPLAN_COLUMNS.forEach(function (name, i) {
        labelled(ppCells[i], name);
      });
      body.appendChild(append(el(doc, 'tr', ''), ppCells));
    });
    var table = append(el(doc, 'table', 'hist pp'), [append(el(doc, 'thead', ''), [headRow]), body]);
    return append(panel, [table]);
  }

  // The class of each research status text. The statuses of view.RESEARCH_STATUS_MENU show a
  // menu, so they use the preplan marks; the other statuses and an unknown one show as text.
  var RESEARCH_TEXT_CLASS = {
    polishing: 'pp-progress',
    complete: 'pp-ready',
    partial: 'pp-paused',
  };

  /**
   * The status cell of a research row. A row with the status `in progress` or
   * `paused` shows a menu of view.RESEARCH_STATUS_MENU with the status chosen;
   * a choice sets the status of the research file. Any other status, and an
   * unread row, shows as text and has no menu.
   * @param {Document} doc
   * @param {object} view
   * @param {{repo: {root: string}, slug: string, topic: string, status: string, unread: boolean}} item
   * @returns {Element} span.pp-status
   */
  function researchStatusCell(doc, view, item) {
    if (item.unread || view.RESEARCH_STATUS_MENU.indexOf(item.status) === -1) {
      var text = el(doc, 'span', 'pp-status ' + (RESEARCH_TEXT_CLASS[item.status] || 'pp-unknown'), item.status || '—');
      return text;
    }
    var m = PREPLAN_MARKS[item.status];
    var glyph = el(doc, 'span', 'pp-glyph', m.glyph);
    glyph.setAttribute('aria-hidden', 'true');
    var menu = el(doc, 'select', 'pp-menu');
    menu.setAttribute('aria-label', 'Status of ' + (item.topic || item.slug));
    menu.setAttribute('title', 'Change the status of this research file');
    menu.setAttribute('data-rs-set', item.slug);
    menu.setAttribute('data-repo', item.repo.root || '');
    view.RESEARCH_STATUS_MENU.forEach(function (value) {
      var option = el(doc, 'option', '', value);
      option.value = value;
      if (value === item.status) option.selected = true;
      menu.appendChild(option);
    });
    return append(el(doc, 'span', 'pp-status pp-set ' + m.cls), [glyph, menu]);
  }

  // The columns of the Research table, in order. The last column holds the bin button and has no name.
  var RESEARCH_COLUMNS = ['status', 'topic', 'caller', 'started', ''];

  /**
   * The Research tab: `Research (n)` and one row for each research file of the
   * repos in scope, in the order of view.researchItems. A row shows the status
   * (a menu on an `in progress` or `paused` row, text on any other row), the
   * topic with the repo name, the caller, the start time and a bin button. An
   * unread row shows the label view.RESEARCH_UNREAD_LABEL under its topic. With
   * no research file in scope the panel shows the empty state `No research`.
   * @param {Document} doc
   * @param {object} view
   * @param {Array} repos
   * @param {Set<string>} scope
   * @returns {Element} section.list-panel.hist-panel.rs-panel
   */
  function researchPanel(doc, view, repos, scope) {
    var items = view.researchItems(repos, scope);
    var panel = el(doc, 'section', 'list-panel hist-panel rs-panel');
    var heading = el(doc, 'h2', 'list-title', 'Research ');
    heading.appendChild(el(doc, 'span', 'n', '(' + items.length + ')'));
    panel.appendChild(heading);
    if (items.length === 0) return append(panel, [emptyState(doc, 'no-research')]);

    var headRow = el(doc, 'tr', '');
    RESEARCH_COLUMNS.forEach(function (name) {
      headRow.appendChild(el(doc, 'th', '', name));
    });
    var body = el(doc, 'tbody', '');
    items.forEach(function (item) {
      var remove = deleteButton(doc, view, 'pp-remove', 'Delete research', 'Delete this research file and its working folder', {
        kind: 'research',
        repo: item.repo.root || '',
        slug: item.slug,
        status: item.status,
        label: item.topic || item.slug,
      });
      var topic = append(el(doc, 'td', 'pp-topic'), [
        el(doc, 'div', 'pp-name', item.topic || item.slug),
        el(doc, 'div', 'pp-path', item.repo.name),
        item.unread ? el(doc, 'div', 'pp-path rs-unread', view.RESEARCH_UNREAD_LABEL) : null,
      ]);
      var caller = el(doc, 'td', 'rs-caller', item.caller || '—');
      var when = el(doc, 'td', 'h-when', view.dateLabel(item.startedAt) || '—');
      if (item.startedAt) when.setAttribute('title', item.startedAt);
      // The cells follow RESEARCH_COLUMNS. The last column has no name and no label.
      var cells = [
        append(el(doc, 'td', ''), [researchStatusCell(doc, view, item)]),
        topic,
        caller,
        when,
        append(el(doc, 'td', 'pp-act'), [remove]),
      ];
      RESEARCH_COLUMNS.forEach(function (name, i) {
        labelled(cells[i], name);
      });
      body.appendChild(append(el(doc, 'tr', ''), cells));
    });
    var table = append(el(doc, 'table', 'hist pp'), [append(el(doc, 'thead', ''), [headRow]), body]);
    return append(panel, [table]);
  }

  /**
   * The body of the detail viewer for one item of view.detailItem: the title,
   * the metadata list, and the full text. Every value goes in through
   * textContent. The text keeps its line breaks through the class
   * `detail-text` in app.css, never through an inline style.
   * @param {Document} doc
   * @param {{title?: string, text?: string, meta?: Array<Array<string>>}} item
   *   meta is a list of [label, value] pairs
   * @returns {Element} div.detail-body: h2.detail-heading (tabindex -1, so
   *   a script can focus it), dl.detail-meta (left out when meta is empty),
   *   and div.detail-text (always there, so a learning body can fill it
   *   later)
   */
  function detailBody(doc, item) {
    var it = item || {};
    var heading = el(doc, 'h2', 'detail-heading', it.title);
    heading.setAttribute('tabindex', '-1');
    var pairs = it.meta || [];
    var meta = null;
    if (pairs.length > 0) {
      meta = el(doc, 'dl', 'detail-meta');
      pairs.forEach(function (pair) {
        append(meta, [el(doc, 'dt', '', pair[0]), el(doc, 'dd', '', pair[1])]);
      });
    }
    return append(el(doc, 'div', 'detail-body'), [heading, meta, el(doc, 'div', 'detail-text', it.text)]);
  }

  function editButton(doc, cls, text) {
    var button = el(doc, 'button', cls, text);
    button.setAttribute('type', 'button');
    return button;
  }

  /**
   * The editor of one item in the detail viewer: the text field, the priority
   * menu of a deferred item, the message, the text of a refused save, and the
   * buttons. The page builds it once for each open item. sync changes it in
   * place, so the cursor of the field stays. Every text goes in as a field
   * value or through textContent.
   * @param {Document} doc
   * @param {object} view
   * @param {object} edit the state of view.editNext
   * @returns {{node: Element, field: Element, menu: Element, save: Element, cancel: Element,
   *   reload: Element, sync: function(object): void}} node is div.edit
   */
  function itemEditor(doc, view, edit) {
    var field = el(doc, 'textarea', 'edit-field');
    field.setAttribute('aria-label', 'Text of the item');
    field.setAttribute('rows', '12');

    var menu = el(doc, 'select', 'edit-priority');
    // A file can hold another priority or none. The empty option shows it, and the user cannot pick it.
    [''].concat(view.DEFERRED_PRIORITIES).forEach(function (value) {
      var option = el(doc, 'option', '', value || 'not set');
      option.value = value;
      if (!value) option.disabled = true;
      menu.appendChild(option);
    });
    var priority = append(el(doc, 'label', 'edit-menu'), [el(doc, 'span', '', 'Priority'), menu]);

    var message = el(doc, 'p', 'edit-message');
    message.setAttribute('role', 'status');

    var theirsText = el(doc, 'div', 'detail-text edit-theirs-text');
    var theirs = append(el(doc, 'section', 'edit-theirs'), [el(doc, 'h3', '', 'Your text (not saved)'), theirsText]);

    var reload = editButton(doc, 'edit-reload', 'Load the text again');
    var cancel = editButton(doc, 'edit-cancel', 'Cancel');
    var save = editButton(doc, 'edit-save', 'Save');
    var actions = append(el(doc, 'div', 'dialog-actions edit-actions'), [reload, cancel, save]);

    function sync(state) {
      var shown = ['loading', 'failed', 'gone'].indexOf(state.status) === -1;
      var known = view.DEFERRED_PRIORITIES.indexOf(state.priority) !== -1;
      field.hidden = !shown;
      // A write of an equal value can move the cursor.
      if (field.value !== state.body) field.value = state.body;
      // A read-only field keeps the focus and the cursor. A disabled field loses both.
      field.readOnly = state.status === 'saving';
      priority.hidden = !shown || state.priority === null;
      if (menu.value !== (known ? state.priority : '')) menu.value = known ? state.priority : '';
      menu.disabled = state.status === 'saving';
      if (message.textContent !== state.message) message.textContent = state.message;
      theirs.hidden = state.theirs === '';
      if (theirsText.textContent !== state.theirs) theirsText.textContent = state.theirs;
      save.hidden = !shown;
      cancel.hidden = !shown;
      save.disabled = !view.editCanSave(state);
      cancel.disabled = save.disabled;
      reload.hidden = state.status !== 'failed' && state.status !== 'stale';
    }

    sync(edit);
    return {
      node: append(el(doc, 'div', 'edit'), [field, priority, message, actions, theirs]),
      field: field,
      menu: menu,
      save: save,
      cancel: cancel,
      reload: reload,
      sync: sync,
    };
  }

  /**
   * The repeats of the group of the open item. Each entry is a button with the
   * detail key in data-repeat; a click opens that item in the same viewer. The
   * list of a repeat starts with the root item.
   * @param {Document} doc
   * @param {{links?: Array<{id: string, key: string, root: boolean, current: boolean}>}} item a view.detailItem result
   * @returns {Element|null} section.repeats, null when the item has no repeat
   */
  function repeatList(doc, item) {
    var links = item.links || [];
    if (links.length === 0) return null;
    var count = links.filter(function (link) {
      return !link.root;
    }).length;
    var list = append(
      el(doc, 'ul', ''),
      links.map(function (link) {
        var button = editButton(doc, 'repeat-link', (link.root ? 'Root item ' : 'Repeat ') + link.id);
        button.setAttribute('data-repeat', link.key);
        if (link.current) button.setAttribute('aria-current', 'true');
        return append(el(doc, 'li', ''), [button]);
      })
    );
    return append(el(doc, 'section', 'repeats'), [el(doc, 'h3', '', 'Repeats (' + count + ')'), list]);
  }

  /**
   * One empty-state line.
   * @param {Document} doc
   * @param {string} kind no-pipelines | none-in-scope | no-thread-run | repo-error | repo-warning | no-deferred |
   *   no-deferred-priority | no-learnings | no-history | no-history-outcome | no-preplans | no-preplans-status |
   *   no-preplans-activity | no-research
   * @param {string|{name: string, error?: string, warning?: string}} [detail] the text for no-pipelines
   *   (view.emptyText), the repo for repo-error, {name, warning} for repo-warning; other kinds ignore it
   * @returns {Element} p.generic-line with data-empty set to kind
   */
  function emptyState(doc, kind, detail) {
    var text = EMPTY_TEXTS[kind] || '';
    if (kind === 'no-pipelines') text = detail || '';
    if (kind === 'repo-error') text = 'Cannot read ' + ((detail && detail.name) || '') + ': ' + ((detail && detail.error) || '');
    if (kind === 'repo-warning') text = 'Warning for ' + ((detail && detail.name) || '') + ': ' + ((detail && detail.warning) || '');
    var line = el(doc, 'p', 'generic-line', text);
    line.setAttribute('data-empty', kind);
    return line;
  }

  var api = {
    el: el,
    filterChips: filterChips,
    blockHead: blockHead,
    stationTrack: stationTrack,
    elapsedText: elapsedText,
    attentionRows: attentionRows,
    loneWaitCard: loneWaitCard,
    scopedTitle: scopedTitle,
    tickElapsed: tickElapsed,
    pipelineBlock: pipelineBlock,
    headerTotals: headerTotals,
    activityPanel: activityPanel,
    preplanPanel: preplanPanel,
    researchPanel: researchPanel,
    emptyState: emptyState,
    TILE_BODIES: TILE_BODIES,
    stepTile: stepTile,
    instructionRows: instructionRows,
    endGroup: endGroup,
    INSTRUCTION_TEXT_MAX: INSTRUCTION_TEXT_MAX,
    stepTiles: stepTiles,
    wavesBody: wavesBody,
    dimensionsBody: dimensionsBody,
    packDimensionGrid: packDimensionGrid,
    explorersBody: explorersBody,
    roundsBody: roundsBody,
    findingsBody: findingsBody,
    findingRow: findingRow,
    commandGroupTable: commandGroupTable,
    detailBody: detailBody,
    itemEditor: itemEditor,
    repeatList: repeatList,
    guardrailsBody: guardrailsBody,
    hardenBody: hardenBody,
    resultBody: resultBody,
    issuesTile: issuesTile,
    sessionTile: sessionTile,
    historyTable: historyTable,
    durationTitle: durationTitle,
  };

  if (typeof module === 'object' && module.exports) {
    module.exports = api;
  } else {
    root.sdlcRender = api;
  }
})(this);
