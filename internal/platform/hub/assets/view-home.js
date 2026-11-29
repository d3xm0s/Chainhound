// Public documents are linked only after a source confirms the full wallet address.
import { h, api, qs, go, clear, copyBtn, empty, ext, loading, note } from './core.js';
import { t } from './i18n.js';

const examples = [
  { publisher: 'Freedom of the Press Foundation', title: 'os_example_foundation', chain: 'ethereum', address: '0xC423F8aEDf1753Bc0ab58e455B0b5421CafE949e' },
  { publisher: 'FBI Internet Crime Complaint Center', title: 'os_example_bybit', chain: 'ethereum', address: '0x51E9d833Ecae4E8D9D8Be17300AEE6D3398C135D' }
];
const kinds = ['published_address', 'public_label', 'mention'];
let lastLookup;

function searchLink(q, chain) {
  return '#/osint' + qs({ q, chain });
}

function exampleList() {
  return h('section', { class: 'os-examples section' }, h('h2', { class: 'h2' }, t('os_examples')),
    h('div', { class: 'os-example-grid' }, examples.map(ex =>
      h('a', { class: 'os-example', href: searchLink(ex.address, ex.chain) },
        h('small', null, ex.publisher), h('strong', null, t(ex.title)),
        h('code', null, ex.address), h('span', { class: 'os-example-link' }, t('os_lookup'), ' →')))));
}

function evidenceCard(row) {
  const isJSON = ['GitHub', 'ENS Ideas', 'Blockscout'].includes(row.source);
  return h('article', { class: 'os-evidence' },
    h('div', { class: 'os-card-head' }, h('h4', null, row.label), row.label === row.source ? null : h('span', { class: 'os-publisher' }, row.source)),
    h('blockquote', null, row.excerpt),
    h('div', { class: 'os-card-foot' }, ext(row.url, t(isJSON ? 'os_record' : 'os_source')),
      row.source === 'GitHub' ? h('small', { class: 'dim' }, t('os_network_note')) : null));
}

function results(report, networks, retry) {
  const mentions = report.mentions || [], checks = report.checks || [];
  const incomplete = checks.some(c => ['partial', 'limited', 'unavailable'].includes(c.status));
  const net = networks.find(n => n.key === report.chain)?.name || report.chain;
  const stamp = new Date(report.checked_at);
  const box = h('div', { class: 'os-results' });
  box.append(h('div', { class: 'os-result-head' },
    h('div', null, h('h2', null, t('os_results')), h('div', { class: 'os-subject' },
      h('span', { class: 'chip plain' }, net), h('code', null, report.address), copyBtn(report.address))),
    Number.isFinite(stamp.getTime()) ? h('time', { class: 'os-checked', dateTime: stamp.toISOString() },
      t('os_checked'), ' ', stamp.toISOString().slice(0, 19).replace('T', ' '), ' UTC') : null));
  if (!mentions.length) {
    box.append(empty(!checks.length ? t('os_unsupported') : t(incomplete ? 'os_no_partial' : 'os_no_matches')));
  } else {
    for (const kind of kinds) {
      const rows = mentions.filter(row => row.kind === kind);
      if (!rows.length) continue;
      box.append(h('section', { class: 'os-group' },
        h('h3', null, t('os_' + kind), h('span', { class: 'os-count' }, String(rows.length))),
        h('p', { class: 'os-group-help' }, t('os_help_' + kind)), rows.map(evidenceCard)));
    }
  }
  if (checks.length) {
    const done = checks.filter(c => c.status === 'matched' || c.status === 'no_match').length;
    box.append(h('details', { class: 'os-checks', open: incomplete || !mentions.length },
      h('summary', null, t('os_checks'), h('span', null, t('os_done', done, checks.length))),
      h('ul', null, checks.map(check => h('li', null,
        h('span', null, check.source),
        h('span', { class: 'os-check-status', dataset: { state: check.status } }, t('os_status_' + check.status))))),
      checks.some(c => c.source === 'GitHub') ? h('p', null, t('os_issues_scope')) : null));
  }
  if (checks.some(c => c.status === 'partial' || c.status === 'unavailable')) box.append(h('button', { type: 'button', class: 'btn-ghost os-repeat', onClick: retry }, t('os_repeat')));
  return box;
}

export function mount(root, route, { meta, alive }) {
  const q = (route.params.get('q') || '').trim(), chain = route.params.get('chain') || '';
  const address = h('input', { id: 'os-address', value: q, required: true, maxLength: 128, spellcheck: false,
    autoComplete: 'off', autocapitalize: 'off', placeholder: t('os_placeholder') });
  const network = h('select', { id: 'os-network' }, h('option', { value: '' }, t('os_auto')),
    meta.chains.map(n => h('option', { value: n.key }, n.name)));
  network.value = chain;
  const form = h('form', { class: 'os-form', onSubmit: event => {
    event.preventDefault();
    const value = address.value.trim();
    if (!value) return;
    lastLookup = undefined;
    go(searchLink(value, network.value));
  } }, h('label', null, t('os_wallet'), address), h('label', null, t('network'), network),
    h('button', { type: 'submit' }, t('os_lookup')));
  const output = h('div', { class: 'os-output' });
  root.append(h('div', { class: 'os-page' }, h('header', { class: 'os-search-panel' },
    h('h1', null, t('os_title')), h('p', null, t('os_intro')), form), output));
  if (meta.data_note) root.append(note('', meta.data_note));
  if (!q) { output.append(exampleList()); return; }

  const controller = new AbortController();
  const key = JSON.stringify([q, chain]);
  async function lookup(force) {
    const retry = () => lookup(true);
    if (!force && lastLookup?.key === key && Date.now() - lastLookup.time < 60000) {
      clear(output).append(results(lastLookup.report, meta.chains, retry));
      return;
    }
    clear(output).append(h('div', { role: 'status' }, loading(t('os_loading'))));
    try {
      const report = await api('/mentions' + qs({address: q, chain}), { signal: controller.signal });
      if (!alive()) return;
      lastLookup = { key, time: Date.now(), report };
      clear(output).append(results(report, meta.chains, retry));
    } catch (e) {
      if (!alive() || controller.signal.aborted) return;
      clear(output).append(note('bad', t(e.status === 400 ? 'os_invalid' : 'os_failed')));
      if (e.status !== 400) output.append(h('button', { type: 'button', class: 'btn-ghost os-repeat', onClick: retry }, t('os_repeat')));
    }
  }
  lookup(false);
  return () => controller.abort();
}
