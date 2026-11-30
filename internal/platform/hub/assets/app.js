// Chainhound - hub entry point: routing, top bar, language switch

import { clear, api, note, go } from './core.js';
import { t, getLang, setLang } from './i18n.js';
import * as osint from './view-home.js';
import * as inspect from './view-inspect.js';
import * as bridges from './view-bridges.js';
import * as monitor from './view-monitor.js';
import * as cases from './view-cases.js';
import * as keys from './view-keys.js';

const VIEWS = { osint, inspect, bridges, monitor, cases, keys };

let meta = null;      // static platform description, loaded once
let startupError = null;
let cleanup = null;   // teardown of the mounted view
let generation = 0;   // guards against a slow view painting over a newer one

function parseRoute() {
  const raw = location.hash.replace(/^#\/?/, '');
  const cut = raw.indexOf('?');
  const path = cut < 0 ? raw : raw.slice(0, cut);
  const query = cut < 0 ? '' : raw.slice(cut + 1);
  const parts = path.split('/').filter(Boolean).map(p => {
    try { return decodeURIComponent(p); } catch (e) { return p; }
  });
  return { name: parts[0] || 'osint', parts: parts.slice(1), params: new URLSearchParams(query) };
}

async function render() {
  const route = parseRoute();
  const name = Object.hasOwn(VIEWS, route.name) ? route.name : 'osint';
  const mine = ++generation;
  if (cleanup) {
    try { cleanup(); } catch (e) { /* a failing teardown must not block navigation */ }
    cleanup = null;
  }
  const root = clear(document.getElementById('view'));
  if (window.ChainhoundRail) window.ChainhoundRail.setActive(name === 'osint' ? 'hub' : name);
  document.title = 'Chainhound - ' + t('nav_' + name);
  window.scrollTo(0, 0);
  try {
    const teardown = await VIEWS[name].mount(root, route, { meta, alive: () => mine === generation });
    if (mine !== generation) {
      if (teardown) teardown();
      return;
    }
    cleanup = teardown || null;
  } catch (e) {
    if (mine === generation) root.append(note('bad', t('err_view'), ' ', e.message));
  }
}

function paintChrome() {
  document.documentElement.lang = getLang();
  document.getElementById('logo-sub').textContent = t('logo_sub');
  document.getElementById('q').placeholder = t('search_ph');
  document.getElementById('q').setAttribute('aria-label', t('search_ph'));
  document.getElementById('go').textContent = t('search_btn');
  for (const code of ['en', 'ru']) {
    const control = document.getElementById('lang-' + code);
    control.classList.toggle('on', getLang() === code);
    control.setAttribute('aria-pressed', String(getLang() === code));
  }
  document.querySelector('.langs').setAttribute('aria-label', t('language'));
  if (window.ChainhoundRail) window.ChainhoundRail.repaint();
}

function switchLang(lang) {
  if (getLang() === lang) return;
  setLang(lang);
  paintChrome();
  if (meta) render();
  else if (startupError) showStartupError();
}

function showStartupError() {
  const reason = startupError.status === 0 ? t('err_network') : startupError.message;
  clear(document.getElementById('view')).append(note('bad', t('err_meta'), ' ', reason));
}

async function boot() {
  paintChrome();
  document.getElementById('lang-en').addEventListener('click', () => switchLang('en'));
  document.getElementById('lang-ru').addEventListener('click', () => switchLang('ru'));
  document.getElementById('search').addEventListener('submit', async e => {
    e.preventDefault();
    const q = document.getElementById('q').value.trim();
    if (!q) return;
    const target = '#/inspect?q=' + encodeURIComponent(q);
    if (['home', 'osint'].includes(parseRoute().name) && /^[a-z0-9:_+/=-]{14,128}$/i.test(q)) {
      const view = generation;
      try {
        const subject = await api('/resolve?q=' + encodeURIComponent(q));
        if (view !== generation || q !== document.getElementById('q').value.trim()) return;
        if (subject.kind === 'address') { go('#/osint?q=' + encodeURIComponent(q)); return; }
      } catch (e) {
        if (view !== generation || e.status === 401) return;
      }
    }
    go(target);
  });
  window.addEventListener('hashchange', render);

  try {
    meta = await api('/meta');
  } catch (e) {
    startupError = e;
    showStartupError();
    return;
  }
  render();
}

boot();
