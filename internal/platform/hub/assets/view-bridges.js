// Chainhound - bridges: both sides of a cross-chain transfer, by transaction hash or by wallet

import { h, clear, api, qs, empty, note, loading, ext, addrView, short, copyBtn, fmtUSD, fmtTime } from './core.js';
import { t, tOr } from './i18n.js';

const preciseAmount = new Intl.NumberFormat('en-US', { useGrouping: false, maximumSignificantDigits: 21 });
const STATUS_CLASS = { completed: 'green', pending: 'amber', refunded: 'yellow', failed: 'red', unknown: '' };

function leg(side, l, role) {
  const box = h('div', { class: 'leg' },
    h('div', { class: 'leg-side' }, side),
    h('div', { class: 'leg-chain' }, l.chain_name || l.chain || t('unknown')));
  const amount = l.amount ? preciseAmount.format(l.amount) + ' ' + (l.token || '') : (l.amount_raw ? l.amount_raw + ' ' + (l.token || '') + ' ' + t('br_raw') : '');
  if (amount) {
    box.append(h('div', { class: 'leg-amount' }, amount,
      l.amount_usd ? h('span', { class: 'usd small' }, '  ' + fmtUSD(l.amount_usd)) : null));
  }
  if (l.amount && l.amount_raw) {
    box.append(h('details', { class: 'leg-units' }, h('summary', null, t('br_units')), h('code', null, l.amount_raw)));
  }
  if (l.address) box.append(h('div', { class: 'leg-row' }, h('span', null, role), addrView(l.address)));
  if (l.tx_hash) {
    box.append(h('div', { class: 'leg-row' }, h('span', null, 'tx'),
      h('span', { class: 'addr-line' },
        h('a', { class: 'addr', href: '#/inspect?q=' + encodeURIComponent(l.tx_hash), title: l.tx_hash }, short(l.tx_hash, 12, 8)),
        copyBtn(l.tx_hash),
        l.tx_url ? ext(l.tx_url, t('explorer'), 'small') : null)));
  } else {
    box.append(h('div', { class: 'leg-row' }, h('span', null, 'tx'), h('span', { class: 'faint' }, t('br_no_tx'))));
  }
  if (l.timestamp) box.append(h('div', { class: 'leg-row' }, h('span', null, t('time')), fmtTime(l.timestamp)));
  return box;
}

// routeCard - one transfer: where it left, through what, where it landed, and what to do next
function routeCard(tr) {
  const foot = h('div', { class: 'route-foot' });
  const dest = tr.destination || {};
  if (dest.address) {
    foot.append(
      h('a', { class: 'btn-ghost btn-mini primary', href: '/?address=' + encodeURIComponent(dest.address) }, t('br_trace_dest'), ' →'),
      h('a', { class: 'btn-ghost btn-mini', href: '#/inspect?q=' + encodeURIComponent(dest.address) }, t('br_inspect_dest')));
  }
  if (tr.explorer_url) foot.append(ext(tr.explorer_url, t('br_receipt'), 'btn-ghost btn-mini'));
  return h('div', { class: 'route' },
    h('div', { class: 'route-head' },
      h('span', { class: 'route-title' }, tr.protocol || t('br_route')),
      h('span', { class: 'chip ' + (STATUS_CLASS[tr.status] || '') }, tr.payout_proof === 'thorchain_bitcoin_outbound' ? t('br_verified_btc') : tOr('br_status_' + tr.status, tr.status)),
      tr.note ? h('span', { class: 'small dim' }, tr.note) : null),
    h('div', { class: 'route-body' },
      leg(t('br_source'), tr.source || {}, t('br_from')),
      h('div', { class: 'route-mid', 'aria-hidden': 'true' }, '→'),
      leg(t('br_dest'), dest, t('br_to'))),
    foot.childNodes.length ? foot : null);
}

function bridgeResult(res, retry, limit) {
  const { checked, total } = res.coverage;
  const incomplete = checked < total;
  const out = h('div', { class: 'bridge-results' });
  if (total) {
    const state = incomplete ? 'partial' : 'complete';
    out.append(h('section', { class: 'bridge-coverage', dataset: { state }, 'aria-label': t('br_coverage') },
      h('div', { class: 'bridge-coverage-line' },
        h('span', { class: 'bridge-signal', 'aria-hidden': 'true' }),
        h('strong', { role: 'status' }, incomplete ? t('br_partial_coverage') : t('br_checked_all')),
        h('span', { class: 'bridge-ratio' }, t('br_ratio', checked, total)),
        incomplete ? h('button', { type: 'button', class: 'btn-ghost btn-mini bridge-retry', onClick: retry }, t('br_retry')) : null)));
  }
  if (res.transfers.length) {
    if (res.kind === 'wallet' && limit) out.append(h('p', { class: 'small dim' }, t('br_window', limit)));
    res.transfers.forEach(tr => out.append(routeCard(tr)));
  } else if (!total) {
    out.append(empty(t('br_no_sources')));
  } else if (checked) {
    out.append(empty(t(res.kind === 'wallet' ? 'br_none_wallet' : 'br_none_tx')));
  } else {
    out.append(empty(t('br_wait_sources')));
  }
  return out;
}

// Both the inspector and the bridge search retry the original hash or wallet.
// Keep visible routes while a retry is in flight.
export function loadBridgeResult(box, params, { alive, signal, heading = false }) {
  let previous, pending = false;
  const current = () => alive() && !signal?.aborted;
  async function read() {
    if (pending || !current()) return;
    pending = true;
    const retry = box.querySelector('.bridge-retry');
    if (retry) { retry.disabled = true; retry.textContent = t('br_retrying'); }
    if (!previous) clear(box).append(loading(t('br_loading')));
    box.setAttribute('aria-busy', 'true');
    try {
      const res = await api('/bridge' + qs(params), { signal });
      if (!current()) return;
      clear(box);
      if (heading) box.append(h('h2', { class: 'h2' }, res.kind === 'wallet' ? t('br_wallet_title') : t('br_tx_title'),
        res.transfers.length ? h('span', { class: 'count' }, String(res.transfers.length)) : null));
      box.append(bridgeResult(res, read, params.limit));
      previous = res;
    } catch (err) {
      if (!current()) return;
      if (!previous) clear(box);
      box.querySelector('.bridge-request-error')?.remove();
      const message = h('div', { class: 'bridge-request-error', role: 'status' }, err.message);
      if (!previous) message.append(h('button', { type: 'button', class: 'btn-ghost btn-mini bridge-retry', onClick: read }, t('br_retry')));
      box.prepend(message);
    } finally {
      pending = false;
      if (current()) {
        box.removeAttribute('aria-busy');
        if (retry?.isConnected) { retry.disabled = false; retry.textContent = t('br_retry'); }
      }
    }
  }
  return read();
}

export async function mount(root, route, { alive }) {
  const input = h('input', { type: 'text', spellcheck: false, placeholder: t('br_ph'), class: 'grow', value: route.params.get('q') || '' });
  const body = h('div', { class: 'section' });

  root.append(
    h('div', { class: 'page-head' },
      h('div', null,
        h('div', { class: 'page-title' }, t('nav_bridges')),
        h('div', { class: 'page-sub' }, t('br_sub')))),
    h('form', { class: 'panel row', onSubmit: e => { e.preventDefault(); run(); } },
      input, h('button', { type: 'submit' }, t('br_resolve'))),
    body);

  let pending;
  async function run() {
    pending?.abort();
    const request = new AbortController();
    pending = request;
    const current = () => alive() && !request.signal.aborted;
    const options = { signal: request.signal };
    const q = input.value.trim();
    if (!q) { clear(body); return; }
    clear(body).append(loading(t('br_loading')));
    try {
      const s = await api('/resolve' + qs({ q }), options);
      if (!current()) return;
      let params;
      if (s.kind === 'tx') params = { hash: s.value };
      else if (s.kind === 'address') params = { address: s.value, limit: 50 };
      else if (s.kind === 'ens' && s.address) params = { address: s.address, limit: 50 };
      else { clear(body).append(note('', t('br_need'))); return; }
      await loadBridgeResult(body, params, { alive, signal: request.signal, heading: true });
    } catch (e) {
      if (current()) clear(body).append(note('bad', e.message));
    }
  }

  if (input.value) run();
  return () => pending?.abort();
}
