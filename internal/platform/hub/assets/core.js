// Chainhound - hub core: DOM builder, API client, formatting, toasts.
// Rule of the house: data never becomes markup. Every string coming from an
// API, a chain or the investigator lands in a text node or a checked attribute.

import { t, tOr, getLang } from './i18n.js';

// properties that would turn a string into markup are refused outright
const MARKUP_PROPS = new Set(['innerHTML', 'outerHTML', 'srcdoc']);

// h - build an element; string children become text nodes
export function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  if (props) {
    for (const [k, v] of Object.entries(props)) {
      if (v === undefined || v === null || v === false) continue;
      if (MARKUP_PROPS.has(k)) throw new Error('markup property refused: ' + k);
      if (k === 'class') el.className = v;
      else if (k === 'text') el.textContent = v;
      else if (k === 'href') setHref(el, v);
      else if (k === 'dataset') Object.assign(el.dataset, v);
      else if (k.startsWith('on') && typeof v === 'function') el.addEventListener(k.slice(2).toLowerCase(), v);
      else if (k in el && k !== 'list' && k !== 'form') { try { el[k] = v; } catch (e) { el.setAttribute(k, v); } }
      else el.setAttribute(k, v === true ? '' : v);
    }
  }
  append(el, kids);
  return el;
}

export function append(el, kids) {
  for (const kid of kids.flat(Infinity)) {
    if (kid === undefined || kid === null || kid === false || kid === '') continue;
    el.appendChild(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return el;
}

export function clear(el) {
  while (el.firstChild) el.removeChild(el.firstChild);
  return el;
}

// safeURL - only web links and in-app routes may become an href
export function safeURL(url) {
  if (typeof url !== 'string' || /[\\\x00-\x1f\x7f]/.test(url)) return '';
  try {
    const parsed = new URL(url, location.origin);
    if (/^https?:\/\//i.test(url)) return parsed.username || parsed.password ? '' : parsed.href;
    if ((url.startsWith('/') || url.startsWith('#')) && !url.startsWith('//') && parsed.origin === location.origin) return url;
  } catch (err) { /* malformed link */ }
  return '';
}

function setHref(el, url) {
  const ok = safeURL(url);
  if (!ok) return;
  el.setAttribute('href', ok);
  if (/^https?:\/\//i.test(ok)) {
    el.setAttribute('target', '_blank');
    el.setAttribute('rel', 'noopener noreferrer');
  }
}

// ext - external link with the outbound arrow
export function ext(url, text, cls) {
  if (!safeURL(url)) return h('span', { class: cls }, text);
  return h('a', { href: url, class: cls }, text, ' ↗');
}

// toLogin - the session is gone: ask for the password and come back to this view
export function toLogin() {
  location.assign('/login?next=' + encodeURIComponent(location.pathname + location.search + location.hash));
}

export class APIError extends Error {
  constructor(message, status) {
    super(message);
    this.status = status;
  }
}

// api - JSON call to the hub; the custom header is the same-origin proof the server expects
export async function api(path, { method = 'GET', body, signal } = {}) {
  const opts = { method, signal, headers: { 'X-Chainhound': '1' } };
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(body);
  }
  let resp;
  try {
    resp = await fetch('/api/v1' + path, opts);
  } catch (e) {
    if (e.name === 'AbortError') throw e;
    throw new APIError(t('err_network'), 0);
  }
  let data = null;
  try { data = await resp.json(); } catch (e) { /* non-JSON answer is handled below */ }
  if (resp.status === 401) toLogin();
  if (!resp.ok) throw new APIError((data && data.error) || ('HTTP ' + resp.status), resp.status);
  return data;
}

export function qs(obj) {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(obj)) {
    if (v !== undefined && v !== null && v !== '') p.set(k, v);
  }
  const s = p.toString();
  return s ? '?' + s : '';
}

export function short(a, head = 10, tail = 6) {
  if (!a) return '';
  return a.length <= head + tail + 3 ? a : a.slice(0, head) + '...' + a.slice(-tail);
}

export function fmtAmount(v) {
  if (typeof v !== 'number' || !isFinite(v)) return '-';
  const abs = Math.abs(v);
  if (abs === 0) return '0';
  if (abs >= 1000) return v.toLocaleString('en-US', { maximumFractionDigits: 0 });
  if (abs >= 1) return v.toLocaleString('en-US', { maximumFractionDigits: 4 });
  if (abs >= 0.0001) return String(parseFloat(v.toFixed(6)));
  return v.toLocaleString('en-US', { useGrouping: false, maximumSignificantDigits: 3 });
}

export function fmtUSD(v) {
  if (typeof v !== 'number' || !isFinite(v) || v < 0.01) return '';
  return '$' + v.toLocaleString('en-US', { maximumFractionDigits: v >= 1000 ? 0 : 2 });
}

export function fmtTime(unix) {
  if (!unix) return '-';
  return new Date(unix * 1000).toISOString().slice(0, 16).replace('T', ' ') + ' UTC';
}

export function ago(unix) {
  if (!unix) return '';
  const s = Math.max(0, Math.floor(Date.now() / 1000 - unix));
  if (s < 60) return t('ago_now');
  if (s < 3600) return t('ago_min', Math.floor(s / 60));
  if (s < 86400) return t('ago_hour', Math.floor(s / 3600));
  return t('ago_day', Math.floor(s / 86400));
}

export function toast(message, bad) {
  const box = document.getElementById('toasts');
  if (!box) return;
  const el = h('div', { class: 'toast' + (bad ? ' bad' : ''), role: bad ? 'alert' : 'status' }, message);
  box.appendChild(el);
  setTimeout(() => el.remove(), bad ? 6000 : 3200);
}

export async function copy(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast(t('copied'));
  } catch (e) {
    toast(t('copy_failed'), true);
  }
}

export function copyBtn(text) {
  return h('button', { class: 'icon-btn', type: 'button', title: t('copy'), 'aria-label': t('copy'), onClick: () => copy(text) }, '⧉');
}

export function loading(label) {
  return h('div', { class: 'loading' }, h('span', { class: 'spin' }), label || t('loading'));
}

export function empty(...kids) {
  return h('div', { class: 'empty' }, ...kids);
}

export function note(kind, ...kids) {
  return h('div', { class: 'note ' + (kind || '') }, ...kids);
}

export function section(title, ...kids) {
  return h('section', { class: 'section' }, h('h2', { class: 'h2' }, title), ...kids);
}

// L - pick the active language from an { en, ru } pair coming from the API
export function L(pair) {
  if (!pair) return '';
  return pair[getLang()] || pair.en || '';
}

const CATEGORY_CLASS = {
  exchange: 'cyan', mixer: 'amber', sanctioned: 'red', exploit: 'red', scam: 'red',
  bridge: 'violet', defi: 'green', service: 'green'
};

export function categoryChip(category) {
  if (!category) return null;
  return h('span', { class: 'chip ' + (CATEGORY_CLASS[category] || '') }, tOr('cat_' + category, category));
}

// addrView - an address with its attribution, a copy button and a way into the inspector
export function addrView(address, opts = {}) {
  if (!address) return h('span', { class: 'faint' }, '-');
  const { label, full, noLink } = opts;
  const text = full ? address : short(address);
  const body = noLink
    ? h('span', { class: 'addr', title: address }, text)
    : h('a', { class: 'addr', href: '#/inspect' + qs({ q: address, chain: opts.chain }), title: address }, text);
  const line = h('span', { class: 'addr-line' }, body, copyBtn(address));
  if (label && (label.name || label.category)) {
    line.prepend(h('span', { class: 'addr-label cat-' + (label.category || '') }, label.name || tOr('cat_' + label.category, label.category)));
  }
  return line;
}

export function chainChip(name) {
  return name ? h('span', { class: 'chip plain' }, name) : null;
}

export function go(hash) {
  if (location.hash === hash) window.dispatchEvent(new HashChangeEvent('hashchange'));
  else location.hash = hash;
}
