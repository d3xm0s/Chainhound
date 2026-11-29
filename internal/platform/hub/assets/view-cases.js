// Chainhound - cases: subjects, links between them, facts kept apart from hypotheses, preserved evidence

import { h, clear, api, qs, empty, note, loading, ext, addrView, short, copy, copyBtn, fmtTime, ago, toast, go } from './core.js';
import { t, tOr } from './i18n.js';

const ROLES = ['victim', 'suspect', 'intermediary', 'exchange', 'service', 'other'];
const ROLE_CLASS = { victim: 'cyan', suspect: 'red', intermediary: 'amber', exchange: 'green', service: 'violet', other: '' };
const NOTE_KINDS = ['fact', 'hypothesis', 'todo'];
const EVIDENCE_CLASS = { saved: 'green', found: 'cyan', pending: 'amber', failed: 'red' };
const GRAPH_STATE_KEY = 'chainhound_state_v1';

const field = (label, control) => h('label', { class: 'field' }, h('span', null, label), control);

// ---------- list ----------

async function mountList(root, route, alive) {
  const pending = {
    value: route.params.get('add') || '',
    kind: route.params.get('kind') || 'address',
    chain: route.params.get('chain') || '',
    evidence: route.params.get('evidence') || ''
  };
  const hasPending = pending.value || pending.evidence;

  root.append(h('div', { class: 'page-head' },
    h('div', null,
      h('div', { class: 'page-title' }, t('nav_cases')),
      h('div', { class: 'page-sub' }, t('case_sub')))));

  const pendBox = h('div');
  const listBox = h('div', { class: 'section' }, loading());
  root.append(pendBox);

  // new case form
  const fTitle = h('input', { type: 'text', placeholder: t('case_title_ph'), maxLength: 160, required: true });
  const fSource = h('input', { type: 'text', placeholder: t('case_source_ph'), maxLength: 500 });
  const fSummary = h('textarea', { placeholder: t('case_summary_ph'), rows: 2 });
  const file = h('input', { type: 'file', accept: '.json,application/json', hidden: true, onChange: async () => {
    const f = file.files[0];
    if (!f) return;
    try {
      const d = await api('/cases/import', { method: 'POST', body: JSON.parse(await f.text()) });
      toast(t('case_imported'));
      go('#/cases/' + encodeURIComponent(d.case.id));
    } catch (err) {
      toast(t('case_import_failed') + ' ' + err.message, true);
    } finally {
      file.value = '';
    }
  } });

  async function attach(caseId) {
    if (pending.value) {
      await api('/cases/' + caseId + '/subjects', { method: 'POST', body: { kind: pending.kind, value: pending.value, chain: pending.chain } });
    }
    if (pending.evidence) {
      await api('/cases/' + caseId + '/evidence', { method: 'POST', body: { url: pending.evidence } });
    }
  }

  const create = h('button', { type: 'submit' }, hasPending ? t('case_create_add') : t('case_create'));
  root.append(h('section', { class: 'section' },
    h('h2', { class: 'h2' }, t('case_new'), h('span', { class: 'spacer' }),
      h('button', { type: 'button', class: 'btn-ghost btn-mini', onClick: () => file.click() }, t('case_import')), file),
    h('form', { class: 'panel', onSubmit: async e => {
      e.preventDefault();
      if (create.disabled) return;
      create.disabled = true;
      try {
        const d = await api('/cases', { method: 'POST', body: { title: fTitle.value, source: fSource.value, summary: fSummary.value } });
        if (hasPending) {
          try { await attach(d.case.id); }
          catch (err) { toast(t('case_attach_failed') + ' ' + err.message, true); }
        }
        if (alive()) go('#/cases/' + encodeURIComponent(d.case.id));
      } catch (err) {
        toast(err.message, true);
        create.disabled = false;
      }
    } },
      h('div', { class: 'grid2' }, field(t('case_title'), fTitle), field(t('case_source'), fSource)),
      h('div', { class: 'section-gap' }, field(t('case_summary'), fSummary)),
      h('div', { class: 'row section-gap' },
        create))));
  root.append(listBox);

  let list;
  try {
    list = (await api('/cases')).cases;
  } catch (e) {
    clear(listBox).append(note('bad', e.message));
    return;
  }
  if (!alive()) return;

  if (hasPending) {
    const what = pending.value || pending.evidence;
    const select = h('select', null, list.map(c => h('option', { value: c.id }, c.title)));
    pendBox.append(h('div', { class: 'panel section-gap-b' },
      h('div', { class: 'row' },
        h('span', { class: 'chip amber' }, pending.evidence ? t('kind_url') : t('kind_' + pending.kind)),
        h('span', { class: 'addr grow' }, what),
        list.length ? [select, h('button', { type: 'button', onClick: async () => {
          try { await attach(select.value); toast(t('case_added')); go('#/cases/' + encodeURIComponent(select.value)); }
          catch (err) { toast(err.message, true); }
        } }, t('case_add_here'))] : h('span', { class: 'dim small' }, t('case_pending_new')))));
    fTitle.focus();
  }

  clear(listBox).append(h('h2', { class: 'h2' }, t('case_all'), h('span', { class: 'count' }, String(list.length))));
  if (!list.length) {
    listBox.append(empty(h('b', null, t('case_empty_title')), h('br'), t('case_empty')));
    return;
  }
  listBox.append(h('div', { class: 'cards' }, list.map(c => h('a', { class: 'card', href: '#/cases/' + encodeURIComponent(c.id) },
    h('div', { class: 'row tight' },
      h('span', { class: 'chip ' + (c.status === 'open' ? 'green' : '') }, t('status_' + c.status)),
      h('span', { class: 'small faint' }, ago(c.updated))),
    h('div', { class: 'card-title' }, c.title),
    h('div', { class: 'small dim' }, t('case_counts', c.subjects, c.notes, c.evidence, c.movements))))));
}

// ---------- detail ----------

async function mountDetail(root, id, alive, focusMovement, chains) {
  const base = '/cases/' + encodeURIComponent(id);
  let c;
  let poll = null;
  const body = h('div');
  root.append(body);

  // every mutation answers with the fresh case; repaint from it
  async function mutate(path, method, payload, done) {
    try {
      const d = await api(base + path, { method, body: payload });
      if (!alive()) return false;
      c = d.case;
      paint();
      if (done) toast(done);
      return true;
    } catch (err) {
      toast(err.message, true);
      return false;
    }
  }

  function header() {
    const title = h('input', { class: 'title-input', type: 'text', value: c.title, maxLength: 160, 'aria-label': t('case_title'),
      onChange: () => mutate('', 'PATCH', { title: title.value }) });
    const summary = h('textarea', { rows: 3, placeholder: t('case_summary_ph'), 'aria-label': t('case_summary'),
      onChange: () => mutate('', 'PATCH', { summary: summary.value }, t('saved')) });
    summary.value = c.summary || '';
    const source = h('input', { type: 'text', value: c.source || '', placeholder: t('case_source_ph'),
      onChange: () => mutate('', 'PATCH', { source: source.value }, t('saved')) });
    const exp = fmt => h('a', { class: 'btn-ghost btn-mini', href: '/api/v1' + base + '/export?format=' + fmt, download: '' }, t('exp_' + fmt));
    return h('div', { class: 'subject' },
      h('div', { class: 'row' },
        h('a', { class: 'btn-ghost btn-mini', href: '#/cases' }, '← ' + t('case_all')),
        h('span', { class: 'chip ' + (c.status === 'open' ? 'green' : '') }, t('status_' + c.status)),
        h('span', { class: 'small faint' }, t('case_opened', fmtTime(c.created))),
        h('span', { class: 'grow' }),
        exp('md'), exp('canvas'), exp('json'),
        h('button', { type: 'button', class: 'btn-ghost btn-mini',
          onClick: () => mutate('', 'PATCH', { status: c.status === 'open' ? 'closed' : 'open' }) },
          c.status === 'open' ? t('case_close') : t('case_reopen')),
        h('button', { type: 'button', class: 'btn-ghost btn-mini danger', onClick: async () => {
          if (!confirm(t('case_confirm_delete'))) return;
          try { await api(base, { method: 'DELETE' }); toast(t('removed')); go('#/cases'); }
          catch (err) { toast(err.message, true); }
        } }, t('remove'))),
      h('div', { class: 'section-gap' }, title),
      h('div', { class: 'grid2 section-gap' }, field(t('case_summary'), summary), field(t('case_source'), source)),
      h('p', { class: 'small faint section-gap' }, t('exp_hint')));
  }

  function movements() {
    if (!c.movements.length) return null;
    const detail = (label, content) => h('div', {class:'case-movement-field'}, h('dt', null, label), h('dd', null, content));
    return h('section', {class:'section'}, h('h2', {class:'h2'}, t('movement_title'),
      h('span', {class:'count'}, String(c.movements.length))),
      c.movements.map(m => {
        const target = m.id === focusMovement;
        const time = m.timestamp ? new Date(m.timestamp * 1000).toISOString().slice(0,19).replace('T',' ') + ' UTC' : '-';
        const amount = (m.amount_exact || String(m.amount)) + ' ' + m.asset;
        const chainName = chains.find(ch => ch.key === m.chain)?.name || m.chain;
        const identity = short(m.tx_id) + (m.event_id ? ' · ' + m.event_id : m.occurrence > 1 ? ' · #' + m.occurrence : '');
        const share = '#/cases/' + encodeURIComponent(c.id) + '?movement=' + encodeURIComponent(m.id);
        return h('details', {class:'case-movement', dataset:{movementId:m.id}, open:target},
          h('summary', null, h('b', null, amount), h('span', {class:'chip'}, chainName),
            h('span', {class:'dim small'}, time), h('span', {class:'dim small'}, identity)),
          h('dl', null,
            detail(t('from'), m.from ? addrView(m.from, {full:true}) : t('movement_unknown')),
            detail(t('to'), m.to ? addrView(m.to, {full:true}) : t('movement_unknown')),
            detail(t('kind_tx'), h('span', {class:'addr-line'},
              h('a', {class:'addr', href:'#/inspect?q=' + encodeURIComponent(m.tx_id) + '&chain=' + encodeURIComponent(m.chain)}, m.tx_id), copyBtn(m.tx_id))),
            m.asset_id ? detail(t('movement_asset_id'), m.asset_id) : null,
            m.event_id ? detail(t('movement_event_id'), m.event_id) : null,
            m.occurrence > 1 ? detail(t('movement_occurrence'), m.occurrence) : null),
          h('div', {class:'row section-gap'},
            m.from && m.to ? h('a', {class:'btn-ghost btn-mini primary', target:'_blank', rel:'noopener noreferrer',
              href:'/?case=' + encodeURIComponent(c.id) + '&movement=' + encodeURIComponent(m.id)}, t('movement_graph')) : null,
            h('button', {type:'button', class:'btn-ghost btn-mini',
              onClick:() => copy(new URL(share, location.href).href)}, t('movement_link')),
            h('button', {type:'button', class:'btn-ghost btn-mini danger',
              onClick:() => mutate('/movements/' + encodeURIComponent(m.id), 'DELETE', undefined, t('removed'))}, t('remove'))));
      }));
  }

  function subjects() {
    const fValue = h('input', { type: 'text', spellcheck: false, placeholder: t('sub_value_ph'), required: true });
    const fLabel = h('input', { type: 'text', placeholder: t('sub_label_ph'), maxLength: 120 });
    const fRole = h('select', null, ROLES.map(r => h('option', { value: r, selected: r === 'other' }, t('role_' + r))));
    const add = h('form', { class: 'panel section-gap', onSubmit: async e => {
      e.preventDefault();
      const value = fValue.value.trim();
      let kind = 'address';
      try {
        const s = await api('/resolve' + qs({ q: value }));
        if (s.kind === 'tx') kind = 'tx';
        else if (s.kind !== 'address') { toast(t('sub_need'), true); return; }
      } catch (err) { toast(err.message, true); return; }
      await mutate('/subjects', 'POST', { kind, value, label: fLabel.value, role: fRole.value }, t('case_added'));
    } },
      h('div', { class: 'row' }, h('div', { class: 'grow' }, field(t('sub_value'), fValue)),
        field(t('label'), fLabel), field(t('role'), fRole), h('button', { type: 'submit' }, t('add'))));

    const importBtn = h('button', { type: 'button', class: 'btn-ghost btn-mini', onClick: importFlagged }, t('sub_import'));
    const sec = h('section', { class: 'section' },
      h('h2', { class: 'h2' }, t('sub_title'), h('span', { class: 'count' }, String(c.subjects.length)), h('span', { class: 'spacer' }), importBtn));

    if (!c.subjects.length) {
      sec.append(empty(t('sub_empty')));
    } else {
      sec.append(h('div', { class: 'table-wrap' }, h('table', null,
        h('thead', null, h('tr', null, h('th', null, t('role')), h('th', null, t('label')), h('th', null, t('sub_value')),
          h('th', null, t('network')), h('th', null, t('sub_note')), h('th', null, ''))),
        h('tbody', null, c.subjects.map(s => {
          const external = s.kind === 'address' && (s.unverified || (s.chain !== 'evm' && !chains.some(ch => ch.key === s.chain)));
          const role = h('select', { class: 'chip ' + (ROLE_CLASS[s.role] || ''), 'aria-label': t('role'),
            onChange: () => mutate('/subjects/' + s.id, 'PATCH', { role: role.value }) },
            ROLES.map(r => h('option', { value: r, selected: r === s.role }, t('role_' + r))));
          const label = h('input', { type: 'text', value: s.label || '', maxLength: 120, 'aria-label': t('label'),
            onChange: () => mutate('/subjects/' + s.id, 'PATCH', { label: label.value }) });
          const noteIn = h('input', { type: 'text', value: s.note || '', 'aria-label': t('sub_note'),
            onChange: () => mutate('/subjects/' + s.id, 'PATCH', { note: noteIn.value }) });
          return h('tr', null,
            h('td', null, role),
            h('td', null, label),
            h('td', null, h('span', { class: 'chip' }, t(external ? 'case_external_address' : 'kind_' + s.kind)), ' ',
              external ? h('span', { class: 'addr' }, s.value, ' ', copyBtn(s.value)) : addrView(s.value, { chain: s.chain })),
            h('td', { class: 'small dim' }, tOr('family_' + s.chain, s.chain || '-')),
            h('td', null, noteIn),
            h('td', { class: 'nowrap right' },
              s.kind === 'address' && !external ? h('a', { class: 'btn-ghost btn-mini', href: '/' + qs({ address: s.value, chain: s.chain === 'evm' ? '' : s.chain }) }, t('graph')) : null, ' ',
              h('button', { type: 'button', class: 'btn-ghost btn-mini danger',
                onClick: () => mutate('/subjects/' + s.id, 'DELETE', undefined, t('removed')) }, t('remove'))));
        })))));
    }
    sec.append(add);
    return sec;
  }

  // flagged nodes of the graph workspace become subjects: red flag is a suspect
  async function importFlagged() {
    let nodes = [];
    try {
      nodes = (JSON.parse(localStorage.getItem(GRAPH_STATE_KEY) || '{}').nodes || []).filter(n => n && n.marked && typeof n.id === 'string');
    } catch (e) { /* unreadable workspace is the same as an empty one */ }
    if (!nodes.length) { toast(t('sub_import_none'), true); return; }
    let added = 0;
    for (const n of nodes) {
      const red = String(n.marked).toLowerCase() === '#ff2e2e';
      try {
        const d = await api(base + '/subjects', { method: 'POST', body: {
          kind: 'address', value: n.id, label: typeof n.label === 'string' ? n.label : '',
          role: red ? 'suspect' : 'other', chain: typeof n.chain === 'string' ? n.chain : ''
        } });
        c = d.case;
        added++;
      } catch (e) { /* a node the server rejects is skipped */ }
    }
    if (!alive()) return;
    paint();
    toast(t('sub_imported', added));
  }

  function relations() {
    const sec = h('section', { class: 'section' },
      h('h2', { class: 'h2' }, t('rel_title'), h('span', { class: 'count' }, String(c.relations.length))));
    const name = id => {
      const s = c.subjects.find(x => x.id === id);
      return s ? (s.label || short(s.value)) : '?';
    };
    if (c.relations.length) {
      sec.append(h('div', { class: 'panel' }, c.relations.map(r => h('div', { class: 'list-item' },
        h('div', { class: 'grow' },
          h('b', null, name(r.from)), h('span', { class: 'arrow' }, '  →  '), h('b', null, name(r.to)),
          r.label ? h('span', { class: 'dim' }, '  ' + r.label) : null),
        h('button', { type: 'button', class: 'btn-ghost btn-mini danger',
          onClick: () => mutate('/relations/' + r.id, 'DELETE', undefined, t('removed')) }, t('remove'))))));
    }
    if (c.subjects.length < 2) {
      sec.append(empty(t('rel_need')));
      return sec;
    }
    const opt = () => c.subjects.map(s => h('option', { value: s.id }, (s.label ? s.label + ' - ' : '') + short(s.value)));
    const from = h('select', null, opt());
    const to = h('select', null, opt());
    to.selectedIndex = 1;
    const label = h('input', { type: 'text', placeholder: t('rel_label_ph'), maxLength: 120 });
    sec.append(h('form', { class: 'panel section-gap', onSubmit: e => {
      e.preventDefault();
      mutate('/relations', 'POST', { from: from.value, to: to.value, label: label.value }, t('case_added'));
    } }, h('div', { class: 'row' }, field(t('from'), from), field(t('to'), to),
      h('div', { class: 'grow' }, field(t('rel_label'), label)), h('button', { type: 'submit' }, t('add')))));
    return sec;
  }

  function notes() {
    const cols = NOTE_KINDS.map(kind => {
      const items = c.notes.filter(n => n.kind === kind);
      const text = h('textarea', { rows: 2, placeholder: t('note_ph_' + kind), 'aria-label': t('note_' + kind) });
      const col = h('div', { class: 'notes-col ' + kind },
        h('h3', null, t('note_' + kind) + ' (' + items.length + ')'),
        h('p', { class: 'hint' }, t('note_hint_' + kind)),
        h('form', { onSubmit: async e => {
          e.preventDefault();
          if (text.value.trim() && await mutate('/notes', 'POST', { kind, text: text.value })) text.value = '';
        } }, text, h('div', { class: 'row section-gap' }, h('button', { type: 'submit', class: 'btn-ghost btn-mini primary' }, t('add')))));
      items.forEach(n => col.append(h('div', { class: 'note-item' }, n.text,
        h('div', { class: 'note-meta' },
          h('span', null, fmtTime(n.time)),
          NOTE_KINDS.filter(k => k !== kind).map(k => h('button', { type: 'button', class: 'icon-btn',
            onClick: () => mutate('/notes/' + n.id, 'PATCH', { kind: k }) }, '→ ' + t('note_' + k))),
          h('button', { type: 'button', class: 'icon-btn',
            onClick: () => mutate('/notes/' + n.id, 'DELETE', undefined, t('removed')) }, t('remove'))))));
      return col;
    });
    return h('section', { class: 'section' },
      h('h2', { class: 'h2' }, t('note_title'), h('span', { class: 'count' }, String(c.notes.length))),
      h('div', { class: 'notes' }, cols));
  }

  function evidence() {
    const fURL = h('input', { type: 'text', spellcheck: false, placeholder: t('ev_url_ph'), required: true });
    const fTitle = h('input', { type: 'text', placeholder: t('ev_title_ph'), maxLength: 120 });
    const sec = h('section', { class: 'section' },
      h('h2', { class: 'h2' }, t('ev_title'), h('span', { class: 'count' }, String(c.evidence.length))));
    if (c.evidence.length) {
      sec.append(h('div', { class: 'panel' }, c.evidence.map(ev => h('div', { class: 'list-item' },
        h('div', { class: 'grow' },
          h('div', { class: 'row tight' },
            h('span', { class: 'chip ' + (EVIDENCE_CLASS[ev.status] || '') },
              ev.status === 'pending' ? h('span', { class: 'spin' }) : null, t('ev_' + ev.status)),
            ev.title ? h('b', null, ev.title) : null),
          h('div', { class: 'addr small section-gap' }, ev.url),
          ev.detail ? h('div', { class: 'small dim' }, ev.detail) : null,
          h('div', { class: 'row tight section-gap' },
            ev.wayback ? ext(ev.wayback, 'Wayback' + (ev.captured ? ' - ' + ev.captured.replace('T', ' ').replace('Z', ' UTC') : ''), 'btn-ghost btn-mini primary') : null,
            ev.archive_today ? ext(ev.archive_today, 'Archive.today', 'btn-ghost btn-mini') : null,
            ext('https://archive.ph/?run=1&url=' + encodeURIComponent(ev.url), t('ins_submit_today'), 'btn-ghost btn-mini'))),
        h('div', { class: 'row tight' },
          ev.status !== 'pending' ? h('button', { type: 'button', class: 'btn-ghost btn-mini',
            onClick: () => mutate('/evidence/' + ev.id + '/recapture', 'POST', undefined, t('ev_started')) }, t('ev_recapture')) : null,
          h('button', { type: 'button', class: 'btn-ghost btn-mini danger',
            onClick: () => mutate('/evidence/' + ev.id, 'DELETE', undefined, t('removed')) }, t('remove')))))));
    } else {
      sec.append(empty(t('ev_empty')));
    }
    sec.append(h('form', { class: 'panel section-gap', onSubmit: async e => {
      e.preventDefault();
      if (await mutate('/evidence', 'POST', { url: fURL.value.trim(), title: fTitle.value }, t('ev_started'))) { fURL.value = ''; fTitle.value = ''; }
    } }, h('div', { class: 'row' }, h('div', { class: 'grow' }, field(t('ev_url'), fURL)), field(t('ev_name'), fTitle),
      h('button', { type: 'submit' }, t('ev_preserve'))),
      h('p', { class: 'small faint section-gap' }, t('ev_hint'))));
    return sec;
  }

  function paint() {
    // keep what the investigator is typing: repaint only swaps the tree when nothing in it has focus pending
    const savedMovements = movements();
    clear(body).append(header());
    if (focusMovement && !c.movements.some(m => m.id === focusMovement)) body.append(note('', t('movement_missing')));
    if (savedMovements) body.append(savedMovements);
    body.append(subjects(), relations(), notes(), evidence());
    const waiting = c.evidence.some(ev => ev.status === 'pending');
    if (waiting && !poll) {
      poll = setInterval(async () => {
        if (body.contains(document.activeElement) && /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.tagName)) return;
        try {
          const d = await api(base);
          if (!alive()) return;
          c = d.case;
          paint();
        } catch (e) { /* the next tick retries */ }
      }, 4000);
    } else if (!waiting && poll) {
      clearInterval(poll);
      poll = null;
    }
  }

  body.append(loading());
  try {
    c = (await api(base)).case;
  } catch (e) {
    clear(body).append(note('bad', e.message), h('p', { class: 'section-gap' }, h('a', { href: '#/cases' }, '← ' + t('case_all'))));
    return () => {};
  }
  if (!alive()) return () => {};
  paint();
  const openMovement = body.querySelector('.case-movement[open]');
  if (openMovement) {
    openMovement.scrollIntoView({block:'center'});
    openMovement.querySelector('summary').focus({preventScroll:true});
  }
  return () => { if (poll) clearInterval(poll); };
}

export async function mount(root, route, { meta, alive }) {
  if (!meta.cases) {
    root.append(
      h('div', { class: 'page-head' }, h('div', { class: 'page-title' }, t('nav_cases'))),
      note('bad', t('feature_off'), ' ', meta.data_note || ''));
    return;
  }
  if (route.parts[0]) return mountDetail(root, route.parts[0], alive, route.params.get('movement'), meta.chains);
  return mountList(root, route, alive);
}
