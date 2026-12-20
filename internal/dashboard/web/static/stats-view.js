/**
 * DOM builders for the Stats tab of the sdlc dashboard. The module form is the
 * one of render.js: the same file runs as a browser script (window.sdlcStats)
 * and under Node's test runner (module.exports) with a fake document. The
 * stats text goes into the page through textContent only, and the bar heights
 * through style.height.
 *
 * The builders use only createElement, setAttribute, appendChild, replaceChildren
 * (on the container), and the textContent, className and style.height properties.
 * Colours come from class names in app.css, never from inline styles.
 */
(function (root) {
  'use strict';

  var NO_DATA = 'No data';
  var STATS_URL = '/api/stats';

  // The blocks in page order: the key of the payload, the heading and the columns
  // of the table. The first column holds the scope name (Total or a repo).
  var BLOCKS = [
    { key: 'items', title: 'Items', columns: ['Scope', 'Closed', 'Open', 'Open over 30 days', 'Median age'] },
    { key: 'pipelines', title: 'Pipelines', columns: ['Scope', 'Ship', 'Plan'] },
    { key: 'skills', title: 'Skills', columns: ['Skill', 'About', 'By user', 'By skill'] },
    { key: 'phases', title: 'Phases', columns: ['Phase', 'Runs', 'Average', 'Median', 'Work and wait'] },
    { key: 'issues', title: 'Issues', columns: ['Scope', 'Runs', 'Found', 'Fixed', 'Left open'] },
  ];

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

  // A table cell. Below 640 px the table rows are cards, and the CSS shows the
  // data-label before the cell text.
  function cell(doc, label, text, className) {
    var td = el(doc, 'td', className || '', text);
    td.setAttribute('data-label', label);
    return td;
  }

  function noData(doc) {
    return el(doc, 'p', 'generic-line', NO_DATA);
  }

  // A number, or the text No data for null and undefined.
  function num(value, suffix) {
    return value == null ? NO_DATA : String(value) + (suffix || '');
  }

  // '26s', '12m' or '1h 02m'. Under 1 s it shows '0s'.
  function duration(ms) {
    if (typeof ms !== 'number' || !isFinite(ms) || ms < 0) return NO_DATA;
    var seconds = Math.floor(ms / 1000);
    if (seconds < 60) return seconds + 's';
    var minutes = Math.floor(seconds / 60);
    if (minutes < 60) return minutes + 'm';
    var rest = minutes % 60;
    return Math.floor(minutes / 60) + 'h ' + (rest < 10 ? '0' : '') + rest + 'm';
  }

  // The average and the median of a count, or No data.
  function sample(s) {
    return s == null ? NO_DATA : 'avg ' + s.average + ', median ' + s.median;
  }

  /**
   * @param {Document} doc
   * @param {Array<{weekStart: string, opened: number, closed: number}>} weeks payload.totals.items.weeks
   * @returns {Element} one div.stats-weeks with one div.stats-week for each week
   */
  function weekChart(doc, weeks) {
    var list = Array.isArray(weeks) ? weeks : [];
    var max = 0;
    list.forEach(function (w) {
      max = Math.max(max, w.opened, w.closed);
    });
    function height(value) {
      return (max > 0 ? Math.round((value / max) * 100) : 0) + '%';
    }
    var chart = el(doc, 'div', 'stats-weeks');
    list.forEach(function (w) {
      var week = el(doc, 'div', 'stats-week');
      week.setAttribute('title', w.weekStart + ': ' + w.opened + ' opened, ' + w.closed + ' closed');
      var opened = el(doc, 'span', 'bar-opened');
      opened.style.height = height(w.opened);
      var closed = el(doc, 'span', 'bar-closed');
      closed.style.height = height(w.closed);
      append(week, [opened, closed, el(doc, 'span', 'week-label', String(w.weekStart).slice(5))]);
      chart.appendChild(week);
    });
    return chart;
  }

  // The scopes of a block: the total first, then one entry for each repo.
  // data is null when the block has no source, and then every cell reads No data.
  // error is set when the repo could not be read at all.
  function scopes(block, totals, repos) {
    var out = [{ label: 'Total', data: totals ? totals[block] : null, error: null, note: null }];
    (Array.isArray(repos) ? repos : []).forEach(function (repo) {
      out.push({
        label: repo.name || repo.root || '',
        data: repo.stats ? repo.stats[block] : null,
        error: repo.stats ? null : (repo.error || NO_DATA),
        note: repo.stats ? repo.error : null,
      });
    });
    return out;
  }

  // The cell that names a scope. A read error of a repo that still has data
  // shows under the name.
  function scopeCell(doc, scope) {
    var td = cell(doc, 'Scope', scope.label);
    if (scope.note) td.appendChild(el(doc, 'div', 'generic-line stats-error', scope.note));
    return td;
  }

  // One row that spans the table: the cause of a repo error, or a No data line.
  function spanRow(doc, scope, columns, text) {
    var td = el(doc, 'td', '', text);
    td.setAttribute('colspan', String(columns));
    return append(el(doc, 'tr', ''), [cell(doc, 'Scope', scope.label), td]);
  }

  function itemsRows(doc, scope, columns) {
    var d = scope.data;
    if (!d) return [spanRow(doc, scope, columns, scope.error || NO_DATA)];
    var closed = d.closedPercent == null ? NO_DATA
      : d.closedPercent + '%' + (d.closed != null && d.recorded != null ? ' (' + d.closed + ' of ' + d.recorded + ')' : '');
    var main = append(el(doc, 'tr', ''), [
      scopeCell(doc, scope),
      cell(doc, 'Closed', closed),
      cell(doc, 'Open', num(d.open)),
      cell(doc, 'Open over 30 days', num(d.openOver30Days)),
      cell(doc, 'Median age', num(d.medianAgeDays, ' d')),
    ]);
    var detail = el(doc, 'td', '');
    detail.setAttribute('colspan', String(columns));
    var weeks = Array.isArray(d.weeks) ? d.weeks : [];
    detail.appendChild(el(doc, 'p', 'generic-line', 'Weeks: opened (left bar) and closed (right bar)'));
    detail.appendChild(weeks.length === 0 ? noData(doc) : weekChart(doc, weeks));
    detail.appendChild(el(doc, 'p', 'generic-line', 'Oldest open high items'));
    var oldest = Array.isArray(d.oldestHigh) ? d.oldestHigh : [];
    if (oldest.length === 0) {
      detail.appendChild(noData(doc));
    } else {
      oldest.forEach(function (item) {
        var line = item.id + ' ' + item.title + ' (' + item.ageDays + ' d' + (item.repo ? ', ' + item.repo : '') + ')';
        detail.appendChild(el(doc, 'div', 'stats-old', line));
      });
    }
    return [main, append(el(doc, 'tr', ''), [detail])];
  }

  function pipelinesRows(doc, scope, columns) {
    var d = scope.data;
    if (!d) return [spanRow(doc, scope, columns, scope.error || NO_DATA)];
    return [append(el(doc, 'tr', ''), [
      scopeCell(doc, scope),
      cell(doc, 'Ship', num(d.ship)),
      cell(doc, 'Plan', num(d.plan)),
    ])];
  }

  function issuesRows(doc, scope, columns) {
    var d = scope.data;
    if (!d) return [spanRow(doc, scope, columns, scope.error || NO_DATA)];
    return [append(el(doc, 'tr', ''), [
      scopeCell(doc, scope),
      cell(doc, 'Runs', num(d.runs)),
      cell(doc, 'Found', sample(d.found)),
      cell(doc, 'Fixed', sample(d.fixed)),
      cell(doc, 'Left open', sample(d.leftOpen)),
    ])];
  }

  // A row that names the scope above the rows of a list, with a No data line
  // when the list is empty.
  function groupRows(doc, scope, columns, title, list, rowFn) {
    var head = el(doc, 'td', 'stats-scope', scope.label + (title ? ' · ' + title : ''));
    head.setAttribute('colspan', String(columns));
    var rows = [append(el(doc, 'tr', 'stats-group'), [head])];
    if (scope.error) {
      var err = el(doc, 'td', '', scope.error);
      err.setAttribute('colspan', String(columns));
      return rows.concat([append(el(doc, 'tr', ''), [err])]);
    }
    if (list.length === 0) {
      var none = el(doc, 'td', '', NO_DATA);
      none.setAttribute('colspan', String(columns));
      return rows.concat([append(el(doc, 'tr', ''), [none])]);
    }
    return rows.concat(list.map(rowFn));
  }

  function skillsRows(doc, scope, columns) {
    var d = scope.data;
    var title = d && d.recordedSince ? 'recorded since ' + d.recordedSince : '';
    var scopeError = scope.error || (d && d.error) || null;
    var list = d && Array.isArray(d.rows) ? d.rows : [];
    return groupRows(doc, { label: scope.label, error: scopeError }, columns, title, list, function (row) {
      var unused = row.byUser === 0 && row.bySkill === 0;
      var cells = [cell(doc, 'Skill', row.name), cell(doc, 'About', row.about)];
      if (unused) {
        var label = cell(doc, 'Usage', 'Not used');
        label.setAttribute('colspan', '2');
        cells.push(label);
      } else {
        cells.push(cell(doc, 'By user', num(row.byUser)), cell(doc, 'By skill', num(row.bySkill)));
      }
      return append(el(doc, 'tr', ''), cells);
    });
  }

  function splitText(split) {
    if (!split) return NO_DATA;
    return 'work ' + duration(split.averageWorkMs) + ' / ' + duration(split.medianWorkMs)
      + ', wait ' + duration(split.averageWaitMs) + ' / ' + duration(split.medianWaitMs);
  }

  function phasesRows(doc, scope, columns) {
    var list = scope.data && Array.isArray(scope.data) ? scope.data : [];
    return groupRows(doc, scope, columns, '', list, function (p) {
      return append(el(doc, 'tr', ''), [
        cell(doc, 'Phase', p.name),
        cell(doc, 'Runs', num(p.runs)),
        cell(doc, 'Average', duration(p.averageMs)),
        cell(doc, 'Median', duration(p.medianMs)),
        cell(doc, 'Work and wait', splitText(p.split)),
      ]);
    });
  }

  var ROW_BUILDERS = {
    items: itemsRows,
    pipelines: pipelinesRows,
    skills: skillsRows,
    phases: phasesRows,
    issues: issuesRows,
  };

  // True for the empty list of a block: phases [], or skills with no rows and no error.
  function emptyList(data) {
    if (Array.isArray(data)) return data.length === 0;
    return !!data && Array.isArray(data.rows) && data.rows.length === 0 && !data.error;
  }

  /**
   * @param {Document} doc
   * @param {string} block 'items' | 'pipelines' | 'skills' | 'phases' | 'issues'
   * @param {object} totals payload.totals
   * @param {Array} repos payload.repos
   * @returns {Element} one section: the heading, then one table with the total
   *   and one entry for each repo
   */
  function statsBlock(doc, block, totals, repos) {
    var spec = BLOCKS.filter(function (b) { return b.key === block; })[0];
    var section = el(doc, 'section', 'list-panel hist-panel stats-block');
    section.appendChild(el(doc, 'h2', 'list-title', spec.title));
    var all = scopes(block, totals, repos);
    // An empty list of the total, with no repo to show, is one No data line.
    if (all.length === 1 && emptyList(all[0].data)) {
      return append(section, [noData(doc)]);
    }
    var headRow = el(doc, 'tr', '');
    spec.columns.forEach(function (name) {
      headRow.appendChild(el(doc, 'th', '', name));
    });
    var body = el(doc, 'tbody', '');
    all.forEach(function (scope) {
      ROW_BUILDERS[block](doc, scope, spec.columns.length).forEach(function (row) {
        body.appendChild(row);
      });
    });
    var table = append(el(doc, 'table', 'hist stats-table'), [append(el(doc, 'thead', ''), [headRow]), body]);
    return append(section, [table]);
  }

  /**
   * @param {Document} doc
   * @param {Element} container #panel-stats; its children are replaced
   * @param {object} payload the GET /api/stats body
   */
  function renderStats(doc, container, payload) {
    var totals = payload && payload.totals;
    var repos = payload && payload.repos;
    var sections = BLOCKS.map(function (b) {
      return statsBlock(doc, b.key, totals, repos);
    });
    container.replaceChildren.apply(container, sections);
  }

  function showMessage(doc, container, text) {
    container.replaceChildren(el(doc, 'p', 'generic-line', text));
  }

  /**
   * Fetches /api/stats and draws it. A fetch error shows its message in the
   * container. When a newer load starts before this one ends, this one draws nothing.
   * @param {Document} doc
   * @param {Element} container
   * @param {function(string): Promise} fetchFn like window.fetch
   * @returns {Promise}
   */
  function loadStats(doc, container, fetchFn) {
    var seq = (container.statsSeq || 0) + 1;
    container.statsSeq = seq;
    return fetchFn(STATS_URL).then(function (res) {
      if (!res.ok) throw new Error('Stats request failed: HTTP ' + res.status);
      return res.json();
    }).then(function (payload) {
      if (container.statsSeq === seq) renderStats(doc, container, payload);
    }).catch(function (err) {
      if (container.statsSeq === seq) showMessage(doc, container, err && err.message ? err.message : 'Stats request failed');
    });
  }

  var api = { renderStats: renderStats, statsBlock: statsBlock, weekChart: weekChart, loadStats: loadStats };

  if (typeof module === 'object' && module.exports) {
    module.exports = api;
  } else {
    root.sdlcStats = api;
  }
})(this);
