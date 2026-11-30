// Chainhound - hub navigation rail
// One script for both pages: it mounts the rail, keeps the alert badge fresh
// and, on the graph page, offers hub actions for the node under the cursor.
(function () {
  'use strict';
  if (window.ChainhoundRail) return;

  var script = document.currentScript;
  var active = (script && script.dataset.active) || 'hub';
  var onGraph = active === 'graph';

  var TEXT = {
    en: { hub: 'OSINT', graph: 'GRAPH', inspect: 'INSPECTOR', bridges: 'BRIDGES', monitor: 'MONITOR', cases: 'CASES', keys: 'KEYS',
          a_inspect: 'INSPECT', a_bridges: 'BRIDGES', a_watch: 'WATCH', a_case: 'TO CASE', exit: 'Sign out', exitError: 'Sign-out failed. Try again.' },
    ru: { hub: 'OSINT', graph: 'ГРАФ', inspect: 'ИНСПЕКТОР', bridges: 'МОСТЫ', monitor: 'МОНИТОРИНГ', cases: 'КЕЙСЫ', keys: 'КЛЮЧИ',
          a_inspect: 'ИНСПЕКТОР', a_bridges: 'МОСТЫ', a_watch: 'НАБЛЮДАТЬ', a_case: 'В КЕЙС', exit: 'Выйти', exitError: 'Не удалось выйти. Попробуйте ещё раз.' }
  };
  function lang() {
    return document.documentElement.lang === 'ru' ? 'ru' : 'en';
  }
  function tr(key) { return TEXT[lang()][key] || key; }

  var ICONS = {
    hub: 'M4 4h7v7H4zM13 4h7v7h-7zM4 13h7v7H4zM13 13h7v7h-7z',
    graph: 'M5 6a2 2 0 1 0 0 .01M19 5a2 2 0 1 0 0 .01M12 13a2 2 0 1 0 0 .01M18 19a2 2 0 1 0 0 .01M6.7 7.2l3.8 4.4M17.4 6.5l-4 5M13.6 14.3l3.1 3.4',
    inspect: 'M10.5 4a6.5 6.5 0 1 0 0 13a6.5 6.5 0 0 0 0-13zM15.5 15.5L20 20',
    bridges: 'M3 17V9M21 17V9M3 11c4.5 0 4.5 5 9 5s4.5-5 9-5M3 17h18M8 17v-3.4M16 17v-3.4M12 17v-1',
    monitor: 'M12 4a6 6 0 0 0-6 6v3.2L4.5 16h15L18 13.2V10a6 6 0 0 0-6-6zM10 18.5a2 2 0 0 0 4 0',
    cases: 'M3.5 7.5a1 1 0 0 1 1-1h4.2l1.8 2h9a1 1 0 0 1 1 1V18a1 1 0 0 1-1 1h-15a1 1 0 0 1-1-1zM3.5 11.5h17',
    keys: 'M13.5 4a5.5 5.5 0 1 0 .01 0M13.5 4a5.5 5.5 0 1 1-4.7 5.3L3 15.1V19h3v-2h2v-2h2v-2h2.3A5.5 5.5 0 0 1 13.5 4zM15.5 8a1.5 1.5 0 1 0 .01 0'
  };
  var ITEMS = [
    { key: 'hub', href: '/hub#/osint' },
    { key: 'graph', href: '/' },
    { key: 'inspect', href: '/hub#/inspect' },
    { key: 'bridges', href: '/hub#/bridges' },
    { key: 'monitor', href: '/hub#/monitor' },
    { key: 'cases', href: '/hub#/cases' },
    { key: 'keys', href: '/hub#/keys' }
  ];
  var SVG = 'http://www.w3.org/2000/svg';

  function icon(d) {
    var svg = document.createElementNS(SVG, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('fill', 'none');
    svg.setAttribute('stroke', 'currentColor');
    svg.setAttribute('stroke-width', '1.6');
    svg.setAttribute('stroke-linecap', 'round');
    svg.setAttribute('stroke-linejoin', 'round');
    svg.setAttribute('aria-hidden', 'true');
    var path = document.createElementNS(SVG, 'path');
    path.setAttribute('d', d);
    svg.appendChild(path);
    return svg;
  }

  function mark() {
    var svg = document.createElementNS(SVG, 'svg');
    svg.setAttribute('viewBox', '0 0 100 100');
    svg.setAttribute('aria-hidden', 'true');
    [[50, 64, 24, 20], [26, 40, 10, 13], [43, 30, 10, 13], [60, 30, 10, 13], [76, 40, 10, 13]].forEach(function (e) {
      var el = document.createElementNS(SVG, 'ellipse');
      el.setAttribute('cx', e[0]); el.setAttribute('cy', e[1]);
      el.setAttribute('rx', e[2]); el.setAttribute('ry', e[3]);
      el.setAttribute('fill', '#ff2e2e');
      svg.appendChild(el);
    });
    return svg;
  }

  var links = {}, tips = {}, badge = null, current = active;

  function build() {
    var css = document.querySelector('link[data-ch-rail]');
    if (!css) {
      css = document.createElement('link');
      css.rel = 'stylesheet';
      css.href = '/hub/assets/rail.css?v=1.2';
      css.dataset.chRail = '1';
      document.head.appendChild(css);
    }
    var rail = document.createElement('nav');
    rail.className = 'ch-rail';
    rail.setAttribute('aria-label', 'Chainhound');
    // fade in together with the page padding - one smooth motion, no jump
    rail.style.opacity = '0';

    var top = document.createElement('div');
    top.className = 'ch-rail-mark';
    top.appendChild(mark());
    rail.appendChild(top);

    var nav = document.createElement('div');
    nav.className = 'ch-rail-nav';
    ITEMS.forEach(function (it) {
      var a = document.createElement('a');
      a.className = 'ch-rail-item';
      a.href = it.href;
      a.appendChild(icon(ICONS[it.key]));
      var tip = document.createElement('span');
      tip.className = 'ch-rail-tip';
      a.appendChild(tip);
      if (it.key === 'monitor') {
        badge = document.createElement('span');
        badge.className = 'ch-rail-badge';
        badge.hidden = true;
        a.appendChild(badge);
      }
      links[it.key] = a;
      tips[it.key] = tip;
      nav.appendChild(a);
    });
    rail.appendChild(nav);

    var foot = document.createElement('div');
    foot.className = 'ch-rail-foot';
    foot.textContent = 'v1.0';
    rail.appendChild(foot);
    mountExit(foot);

    document.body.appendChild(rail);
    paint();

    var reveal = function () {
      rail.style.opacity = '';
      document.body.classList.add('ch-has-rail');
      // the graph canvas sizes itself from its container, tell it the width changed
      window.dispatchEvent(new Event('resize'));
    };
    try {
      if (css.sheet && css.sheet.cssRules.length) { reveal(); return; }
    } catch (e) {}
    css.addEventListener('load', reveal);
    css.addEventListener('error', reveal);
    setTimeout(reveal, 1200);
  }

  function paint() {
    if (exit) {
      exit.setAttribute('aria-label', tr('exit'));
      exitTip.textContent = tr('exit');
      if (!exitStatus.hidden) exitStatus.textContent = tr('exitError');
    }
    ITEMS.forEach(function (it) {
      var label = tr(it.key);
      tips[it.key].textContent = label;
      links[it.key].setAttribute('aria-label', label);
      links[it.key].classList.toggle('on', it.key === current);
      if (it.key === current) links[it.key].setAttribute('aria-current', 'page');
      else links[it.key].removeAttribute('aria-current');
    });
  }

  function setActive(key) { current = key; paint(); }

  // An expired session returns to the same view after sign-in.
  function toLogin() {
    location.assign('/login?next=' + encodeURIComponent(location.pathname + location.search + location.hash));
  }
  var logoutKey = 'chainhound_logout_v1';
  var signedOut = false;
  function finishLogout(broadcast) {
    if (signedOut) return;
    signedOut = true;
    document.documentElement.hidden = true;
    window.dispatchEvent(new Event('chainhound:logout'));
    try { sessionStorage.removeItem('chainhound_history_running_v1'); } catch (e) {}
    try {
      if (broadcast) localStorage.setItem(logoutKey, String(Date.now()));
      localStorage.removeItem('chainhound_state_v1');
      localStorage.removeItem('ch_alert_seen');
      Object.keys(localStorage).forEach(function (key) {
        if (key.startsWith('chainhound_history_scope/')) localStorage.removeItem(key);
      });
    } catch (e) {}
    function leave() { location.replace('/login'); }
    // Every active graph closes its history connection on versionchange.
    try {
      var deletion = indexedDB.deleteDatabase('chainhound-evm-history-v1');
      deletion.onsuccess = deletion.onerror = deletion.onblocked = leave;
    } catch (e) { leave(); }
  }
  window.addEventListener('storage', function (e) {
    if (e.key === logoutKey && e.newValue) finishLogout(false);
  });
  window.addEventListener('pageshow', function (e) {
    if (e.persisted) location.reload();
  });

  var exit, exitTip, exitStatus;
  function mountExit(foot) {
    fetch('/api/v1/session')
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (s) {
        var guarded = !!(s && s.required);
        exit = document.createElement('button');
        exit.type = 'button';
        exit.className = 'ch-rail-exit';
        exit.appendChild(icon('M10 4H5v16h5M14 8l4 4-4 4M18 12H9'));
        exitTip = document.createElement('span');
        exitTip.className = 'ch-rail-tip';
        exitTip.setAttribute('aria-hidden', 'true');
        exit.appendChild(exitTip);

        exitStatus = document.createElement('span');
        exitStatus.className = 'ch-rail-error';
        exitStatus.setAttribute('role', 'alert');
        exitStatus.hidden = true;
        exit.addEventListener('click', async function () {
          if (exit.disabled) return;
          exit.disabled = true;
          exitStatus.hidden = true;
          exitTip.hidden = false;
          try {
            var response = await fetch('/api/v1/logout', { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Chainhound': '1' }, body: '{}' });
            if (!response.ok && response.status !== 401) throw new Error('logout failed');
            // without a password the workspace survives the sign-out click
            if (guarded) { finishLogout(true); } else { location.replace('/'); }
          } catch (e) {
            exit.disabled = false;
            exitTip.hidden = true;
            exitStatus.hidden = false;
            exitStatus.textContent = tr('exitError');
            exit.focus();
          }
        });
        foot.parentNode.insertBefore(exit, foot);
        foot.appendChild(exitStatus);
        paint();
      })
      .catch(function () {});
  }

  // unread alerts: everything newer than the last alert the investigator has seen
  var SEEN_KEY = 'ch_alert_seen';
  function refreshBadge() {
    if (!badge) return;
    var seen = '';
    try { seen = localStorage.getItem(SEEN_KEY) || ''; } catch (e) {}
    fetch('/api/v1/alerts?limit=99' + (seen ? '&after=' + encodeURIComponent(seen) : ''))
      .then(function (r) {
        if (r.status === 401) toLogin();
        return r.ok ? r.json() : null;
      })
      .then(function (d) {
        var n = d && d.alerts ? d.alerts.length : 0;
        badge.hidden = n === 0;
        badge.textContent = n > 98 ? '99+' : String(n);
      })
      .catch(function () {});
  }
  function markSeen(id) {
    try { if (id) localStorage.setItem(SEEN_KEY, id); } catch (e) {}
    if (badge) badge.hidden = true;
  }

  // graph page: hub actions for the selected node, and deep links into a trace
  var dock = null, dockAddr = null, dockLinks = {}, shownId = '';

  function selectedNode() {
    try {
      /* global selected */
      if (typeof selected !== 'undefined' && selected && typeof selected.id === 'string') return selected;
    } catch (e) {}
    return null;
  }

  function buildDock() {
    dock = document.createElement('div');
    dock.className = 'ch-dock';
    dock.hidden = true;
    dockAddr = document.createElement('span');
    dockAddr.className = 'ch-dock-addr';
    dock.appendChild(dockAddr);
    ['a_inspect', 'a_bridges', 'a_watch', 'a_case'].forEach(function (k) {
      var a = document.createElement('a');
      dockLinks[k] = a;
      dock.appendChild(a);
    });
    var tools = document.getElementById('node-tools');
    if (tools) tools.after(dock);
    else document.body.appendChild(dock);
  }

  function paintDock() {
    var node = selectedNode();
    var id = node ? node.id : '';
    var chain = '';
    if (node && typeof graphEntities !== 'undefined') {
      var evidence = graphEntities.desc(node);
      // When several networks are visible, prefer the network behind the label.
      chain = evidence.records[0]?.chain || evidence.scopes[0] || '';
    }
    if (id === shownId && dock.dataset.lang === lang() && dock.dataset.chain === chain) return;
    dock.dataset.chain = chain;
    shownId = id;
    dock.dataset.lang = lang();
    dock.hidden = !id;
    if (!id) return;
    var q = encodeURIComponent(id);
    var scope = chain ? '&chain=' + encodeURIComponent(chain) : '';
    dockAddr.textContent = id.length > 20 ? id.slice(0, 10) + '...' + id.slice(-6) : id;
    dockAddr.title = id;
    var targets = {
      a_inspect: '/hub#/inspect?q=' + q + scope,
      a_bridges: '/hub#/bridges?q=' + q,
      a_watch: '/hub#/monitor?add=' + q,
      a_case: '/hub#/cases?add=' + q + scope
    };
    Object.keys(targets).forEach(function (k) {
      dockLinks[k].href = targets[k];
      dockLinks[k].textContent = tr(k);
    });
  }

  // /?address=0x... starts a trace on arrival, so the hub can hand a subject over
  function consumeDeepLink() {
    var params;
    try { params = new URLSearchParams(location.search); } catch (e) { return; }
    var addr = params.get('address');
    if (!addr || !/^[A-Za-z0-9:_-]{24,110}$/.test(addr)) return;
    var input = document.getElementById('addr');
    /* global runTrace */
    if (!input || typeof runTrace !== 'function') return;
    input.value = addr;
    history.replaceState(null, '', location.pathname);
    runTrace(params.get('chain') || '');
  }

  function start() {
    build();
    refreshBadge();
    setInterval(refreshBadge, 30000);
    if (onGraph) {
      buildDock();
      document.addEventListener('chainhound:graph-view', paintDock);
      dock.addEventListener('click', paintDock, true);
      consumeDeepLink();
      setInterval(paintDock, 400);
      new MutationObserver(function () { paint(); paintDock(); })
        .observe(document.documentElement, { attributes: true, attributeFilter: ['lang'] });
    }
  }

  window.ChainhoundRail = { get signedOut() { return signedOut; }, setActive: setActive, repaint: paint, refreshBadge: refreshBadge, markSeen: markSeen };

  if (document.body) start();
  else document.addEventListener('DOMContentLoaded', start);
})();
