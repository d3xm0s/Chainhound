// Chainhound - inspector: one search box for addresses, transactions, pages and names

import { h, clear, api, qs, empty, note, loading, ext, addrView, categoryChip, chainChip, copyBtn, short,
  fmtAmount, fmtUSD, fmtTime, ago, section } from './core.js';
import { t, tOr } from './i18n.js';
import { loadBridgeResult } from './view-bridges.js';

const SEVERITY_ORDER = { high: 0, medium: 1, low: 2 };

// ---------- address ----------

function flagsBlock(entity) {
  const box = h('div');
  const flags = entity.flags || [];
  if (!flags.length) {
    const n = (entity.sources || []).length;
    box.append(n ? note('info', t('ins_no_flags', n)) : note('', t('ins_risk_unavailable')));
    return box;
  }
  // one card per flag: several sources saying the same thing corroborate each other
  const rank = sev => SEVERITY_ORDER[sev] ?? 3;
  const groups = new Map();
  for (const f of flags) {
    let g = groups.get(f.code);
    if (!g) groups.set(f.code, g = { code: f.code, severity: f.severity, items: [] });
    if (rank(f.severity) < rank(g.severity)) g.severity = f.severity;
    g.items.push(f);
  }
  const ordered = [...groups.values()].sort((a, b) => rank(a.severity) - rank(b.severity) || b.items.length - a.items.length);
  for (const g of ordered) {
    const chip = g.severity === 'high' ? 'red' : g.severity === 'medium' ? 'amber' : 'yellow';
    box.append(h('div', { class: 'flag ' + g.severity },
      h('div', { class: 'grow' },
        h('div', { class: 'flag-code' }, tOr('flag_' + g.code, g.code)),
        g.items.map(f => h('div', { class: 'flag-line' },
          h('span', { class: 'flag-src' }, f.source),
          h('span', { class: 'small' }, f.detail || '')))),
      h('div', { class: 'flag-side' },
        h('span', { class: 'chip ' + chip }, t('sev_' + g.severity)),
        h('span', { class: 'small faint' }, t('ins_flag_sources', g.items.length)))));
  }
  return box;
}

function tagsBlock(entity, role) {
  const tags = entity.tags || [];
  if (!tags.length && !role) return empty(t('ins_no_tags'));
  const rows = tags.map(tag => h('tr', null,
    h('td', null, h('span', { class: 'chip' }, tOr('tag_' + tag.kind, tag.kind))),
    h('td', null, tag.kind === 'category' ? tOr('cat_' + tag.value, tag.value) : tag.value, tag.detail ? h('div', { class: 'small dim' }, tag.detail) : null),
    h('td', { class: 'dim small nowrap' }, tag.source)));
  if (role) rows.unshift(h('tr', null,
    h('td', null, h('span', { class: 'chip' }, tOr('cat_' + role.kind, role.kind))),
    h('td', null, role.name),
    h('td', { class: 'small' }, ext(role.source_url, role.source))));
  return h('div', { class: 'table-wrap' }, h('table', null,
    h('thead', null, h('tr', null, h('th', null, t('kind')), h('th', null, t('statement')), h('th', null, t('source')))),
    h('tbody', null, rows)));
}

function presenceBlock(card) {
  const rows = card.presence || [];
  const active = rows.filter(r => r.active);
  const failed = rows.filter(r => r.error);
  const partial = rows.filter(r => !r.error && r.warning);
  const quiet = rows.filter(r => !r.active && !r.error && !r.warning).length;
  const box = h('div');
  if (active.length) {
    box.append(h('div', { class: 'table-wrap' }, h('table', null,
      h('thead', null, h('tr', null,
        h('th', null, t('network')), h('th', { class: 'num' }, t('ins_native')), h('th', null, t('ins_tokens')),
        h('th', { class: 'num' }, t('ins_sent')), h('th', { class: 'num' }, 'USD'), h('th', null, ''))),
      h('tbody', null, active.map(r => h('tr', null,
        h('td', null, h('b', null, r.chain_name), r.is_contract ? h('span', { class: 'chip violet' }, t('contract')) : null),
        h('td', { class: 'num' }, fmtAmount(r.native) + ' ' + r.native_asset),
        h('td', { class: 'mono small' }, (r.tokens || []).length
          ? r.tokens.map(tk => h('div', null, fmtAmount(tk.amount) + ' ' + tk.asset))
          : h('span', { class: 'faint' }, '-')),
        h('td', { class: 'num' }, String(r.nonce)),
        h('td', { class: 'num usd' }, fmtUSD(r.usd) || '-'),
        h('td', { class: 'nowrap' },
          r.can_trace ? h('a', { class: 'btn-ghost btn-mini', href: '/' + qs({ address: card.address, chain: r.chain }) }, t('graph')) : null,
          ' ', r.explorer_url ? ext(r.explorer_url, t('explorer'), 'small') : null)))))));
  } else if (!rows.length) {
    box.append(note('', t('ins_info_failed')));
  }
  if (quiet) box.append(h('p', { class: 'small faint section-gap' }, t('ins_no_presence', quiet)));
  if (partial.length) box.append(note('', t('ins_partial_tokens', partial.map(r => r.chain_name).join(', '))));
  if (failed.length) {
    box.append(h('div', { class: 'section-gap' },
      note('', t('ins_unchecked', failed.map(r => r.chain_name).join(', ')))));
  }
  return box;
}

function caseButton(subject) {
  return h('a', { class: 'btn-ghost', href: '#/cases' + qs({ add: subject.value, kind: subject.kind, chain: subject.chain }) }, t('act_case'));
}

function addressView(root, card, alive, networks, scoped) {
  const e = card.entity || {};
  const name = card.role?.name || e.name;
  const network = card.network || e.chain || card.family;
  const networkName = networks.find(n => n.key === network)?.name || network;
  const traceURL = '/' + qs({ address: card.address, chain: scoped ? network : '' });
  const head = h('div', { class: 'subject' },
    h('div', { class: 'subject-top' },
      h('span', { class: 'chip' }, t('kind_address')),
      chainChip(networkName),
      card.role ? categoryChip(card.role.kind) : null,
      e.category !== card.role?.kind ? categoryChip(e.category) : null,
      name ? h('span', { class: 'subject-name' }, name) : h('span', { class: 'dim' }, t('ins_unattributed'))),
    h('div', { class: 'addr-line' }, h('span', { class: 'addr big' }, card.address), copyBtn(card.address)),
    card.total_usd >= 0.01 ? h('div', { class: 'section-gap' }, h('span', { class: 'dim small mono' }, t(card.family === 'evm' ? 'ins_evm_holdings' : 'ins_holdings') + ' '), h('span', { class: 'usd' }, fmtUSD(card.total_usd))) : null,
    card.price_note ? h('div', { class: 'small faint' }, card.price_note) : null,
    h('div', { class: 'subject-actions' },
      !scoped || card.can_trace ? h('a', { class: 'btn-ghost primary', href: traceURL }, t('act_trace'), ' →') : null,
      h('a', { class: 'btn-ghost', href: '#/monitor' + qs({ add: card.address }) }, t('act_watch')),
      h('a', { class: 'btn-ghost', href: '#/osint' + qs({ q: card.address, chain: network }) }, t('nav_osint')),
      caseButton({ kind: 'address', value: card.address, chain: network }),
      h('a', { class: 'btn-ghost', href: '#/bridges' + qs({ q: card.address }) }, t('act_bridges')),
      card.explorer ? ext(card.explorer, t('explorer'), 'btn-ghost') : null));
  root.append(head);

  root.append(section(t('ins_risk') + ' · ' + networkName, flagsBlock(e)));

  if (card.family === 'evm') {
    root.append(section(t('ins_networks'), presenceBlock(card)));
  } else {
    const box = h('div', { class: 'panel' });
    if (card.info) {
      box.append(h('dl', { class: 'kv' },
        h('dt', null, t('balance')), h('dd', { class: 'mono' }, fmtAmount(card.info.balance) + ' ' + card.info.asset,
          card.info_usd ? h('span', { class: 'usd' }, '  ' + fmtUSD(card.info_usd)) : null),
        h('dt', null, t('ins_txs')), h('dd', { class: 'mono' }, card.info.tx_count_unavailable ? t('unknown') : String(card.info.tx_count))));
    } else {
      box.append(note('', t('ins_info_failed'), ' ', card.info_error || ''));
    }
    root.append(section(t('ins_state'), box));
  }

  root.append(section(t('ins_attribution') + ' · ' + networkName, tagsBlock(e, card.role)));
  if (e.errors && Object.keys(e.errors).length) {
    root.append(h('div', { class: 'section-gap' }, note('', t('ins_sources_failed', Object.keys(e.errors).join(', ')))));
  }

  const bridgeBox = h('div', null, loading(t('br_loading')));
  root.append(section(t('ins_crosschain'), bridgeBox));
  loadBridgeResult(bridgeBox, { address: card.address, limit: 25 }, { alive });
}

// ---------- transaction ----------

function party(address, labels, chain) {
  return addrView(address, { label: labels[address], chain });
}

function txView(root, tx, labels) {
  const statusClass = tx.status === 'success' ? 'green' : tx.status === 'failed' ? 'red' : 'amber';
  const total = (tx.movements || []).reduce((s, m) => s + (m.amount_usd || 0), 0);
  root.append(h('div', { class: 'subject' },
    h('div', { class: 'subject-top' },
      h('span', { class: 'chip' }, t('kind_tx')),
      chainChip(tx.chain_name),
      h('span', { class: 'chip ' + statusClass }, tOr('tx_' + tx.status, tx.status)),
      tx.method ? h('span', { class: 'chip plain violet' }, tx.method) : (tx.selector ? h('span', { class: 'chip plain' }, tx.selector) : null)),
    h('div', { class: 'addr-line' }, h('span', { class: 'addr big' }, tx.hash), copyBtn(tx.hash)),
    h('dl', { class: 'kv section-gap' },
      h('dt', null, t('time')), h('dd', null, fmtTime(tx.timestamp), tx.timestamp ? h('span', { class: 'dim' }, '  ' + ago(tx.timestamp)) : null),
      tx.block ? [h('dt', null, t('block')), h('dd', { class: 'mono' }, String(tx.block))] : null,
      tx.from ? [h('dt', null, t('ins_initiator')), h('dd', null, party(tx.from, labels, tx.chain))] : null,
      tx.to ? [h('dt', null, t('ins_target')), h('dd', null, party(tx.to, labels, tx.chain))] : null,
      h('dt', null, t('fee')), h('dd', { class: 'mono' }, fmtAmount(tx.fee) + ' ' + (tx.fee_asset || '')),
      total >= 0.01 ? [h('dt', null, t('ins_moved')), h('dd', { class: 'usd' }, fmtUSD(total), h('span', { class: 'faint small' }, '  ' + t('ins_moved_hint')))] : null),
    h('div', { class: 'subject-actions' },
      caseButton({ kind: 'tx', value: tx.hash, chain: tx.chain }),
      tx.explorer_url ? ext(tx.explorer_url, t('explorer'), 'btn-ghost') : null)));

  (tx.notes || []).forEach(n => root.append(h('div', { class: 'section-gap' }, note('', n))));

  const moves = tx.movements || [];
  const table = moves.length
    ? h('div', { class: 'table-wrap' }, h('table', null,
        h('thead', null, h('tr', null,
          h('th', null, '#'), h('th', null, t('kind')), h('th', null, t('from')), h('th', null, ''), h('th', null, t('to')),
          h('th', { class: 'num' }, t('amount')), h('th', { class: 'num' }, 'USD'))),
        h('tbody', null, moves.map((m, i) => h('tr', null,
          h('td', { class: 'faint mono' }, String(i + 1)),
          h('td', null, h('span', { class: 'chip' }, tOr('mv_' + m.kind, m.kind))),
          h('td', null, party(m.from, labels, tx.chain)),
          h('td', { class: 'arrow' }, '→'),
          h('td', null, party(m.to, labels, tx.chain)),
          h('td', { class: 'num amount' }, (m.amount_raw && !m.amount ? m.amount_raw + ' ' + m.asset + ' ' + t('br_raw') : fmtAmount(m.amount) + ' ' + m.asset) + (m.token_id ? ' #' + short(m.token_id, 6, 4) : '')),
          h('td', { class: 'num usd' }, fmtUSD(m.amount_usd) || '-'))))))
    : empty(t('ins_no_moves'));
  root.append(section(t('ins_movements') + ' (' + moves.length + ')', table));
}

function txResult(root, ans, alive) {
  const errors = Object.keys(ans.errors || {});
  if (errors.length) root.append(note('', t('ins_tx_errors', errors.join(', '))));
  if (!ans.txs.length) {
    const answered = ans.tried.filter(chain => !errors.includes(chain));
    if (answered.length) root.append(empty(t('ins_tx_missing', answered.length)));
    return;
  }
  if (ans.txs.length > 1) root.append(note('info', t('ins_tx_multi', ans.txs.length)));
  ans.txs.forEach(tx => txView(root, tx, ans.labels_by_chain?.[tx.chain] || (ans.txs.length === 1 && ans.labels) || {}));

  const bridgeBox = h('div', null, loading(t('br_loading')));
  root.append(section(t('ins_crosschain'), bridgeBox));
  loadBridgeResult(bridgeBox, { hash: ans.query }, { alive });
}

// ---------- page ----------

function urlView(root, pageURL, alive) {
  root.append(h('div', { class: 'subject' },
    h('div', { class: 'subject-top' }, h('span', { class: 'chip' }, t('kind_url'))),
    h('div', { class: 'addr-line' }, h('span', { class: 'addr big' }, pageURL), copyBtn(pageURL)),
    h('p', { class: 'small dim section-gap' }, t('ins_url_hint')),
    h('div', { class: 'subject-actions' },
      h('a', { class: 'btn-ghost primary', href: '#/cases' + qs({ evidence: pageURL }) }, t('act_evidence')))));

  const box = h('div', { class: 'panel' }, loading(t('ins_archive_loading')));
  root.append(section(t('ins_archive'), box));
  api('/archive' + qs({ url: pageURL })).then(d => {
    if (!alive()) return;
    clear(box);
    const hist = d.history || {};
    if (d.error) box.append(note('', d.error));
    if (hist.first) {
      box.append(h('dl', { class: 'kv' },
        h('dt', null, t('ins_first_seen')), h('dd', null, ext(hist.first.url, hist.first.time.replace('T', ' ').replace('Z', ' UTC'))),
        h('dt', null, t('ins_last_seen')), h('dd', null, ext(hist.last.url, hist.last.time.replace('T', ' ').replace('Z', ' UTC'))),
        h('dt', null, t('ins_months')), h('dd', { class: 'mono small' }, String(hist.months.length))));
    } else if (!d.error) {
      box.append(empty(t('ins_never_archived')));
    }
    const links = h('div', { class: 'row tight section-gap' });
    if (hist.calendar) links.append(ext(hist.calendar, t('ins_calendar'), 'btn-ghost btn-mini'));
    if (hist.archive_today) links.append(ext(hist.archive_today, 'Archive.today', 'btn-ghost btn-mini'));
    if (hist.submit_today) links.append(ext(hist.submit_today, t('ins_submit_today'), 'btn-ghost btn-mini'));
    box.append(links);
  }).catch(e => alive() && clear(box).append(note('bad', e.message)));
}

export async function mount(root, route, { alive, meta }) {
  const q = (route.params.get('q') || '').trim();
  root.append(h('div', { class: 'page-head' },
    h('div', null,
      h('div', { class: 'page-title' }, t('nav_inspect')),
      h('div', { class: 'page-sub' }, t('ins_sub')))));
  const body = h('div');
  root.append(body);

  const field = document.getElementById('q');
  if (field && q) field.value = q;
  if (!q) {
    body.append(empty(h('b', null, t('ins_empty_title')), h('br'), t('ins_empty')));
    if (field) field.focus();
    return;
  }

  body.append(loading(t('ins_loading')));
  let s;
  try {
    s = await api('/resolve' + qs({ q, chain: route.params.get('chain') }));
  } catch (e) {
    clear(body).append(note('bad', e.message));
    return;
  }
  if (!alive()) return;

  try {
    if (s.kind === 'ens') {
      if (!s.address) {
        clear(body).append(note('', t('ins_ens_failed', s.value), ' ', s.note || ''));
        return;
      }
      s = { kind: 'address', value: s.address, chain: 'evm', ens: s.value };
    }
    if (s.kind === 'address') {
      const chain = route.params.get('chain');
      const card = await api('/address' + qs({ address: s.value, chain }));
      if (!alive()) return;
      clear(body);
      if (s.ens) body.append(h('div', { class: 'section-gap-b' }, note('info', t('ins_ens_resolved', s.ens))));
      addressView(body, card, alive, meta.chains, Boolean(chain));
    } else if (s.kind === 'tx') {
      clear(body).append(loading(t('ins_tx_loading')));
      const ans = await api('/tx' + qs({ hash: s.value, chain: route.params.get('chain') ? s.chain : '' }));
      if (!alive()) return;
      clear(body);
      txResult(body, ans, alive);
    } else if (s.kind === 'url') {
      clear(body);
      urlView(body, s.value, alive);
    } else {
      clear(body).append(note('info', t('ins_query', s.value)));
    }
  } catch (e) {
    if (alive()) clear(body).append(note('bad', e.message));
  }
}
