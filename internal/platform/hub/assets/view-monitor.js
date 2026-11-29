// Chainhound - monitor: the watchlist, the live alert feed and notification channels

import { h, clear, api, empty, note, loading, addrView, fmtAmount, ago, toast } from './core.js';
import { t, tOr } from './i18n.js';
function alertRow(a, fresh) {
  const out = a.direction === 'out';
  const label = a.counterparty_label ? { name: a.counterparty_label, category: a.counterparty_category } : null;
  return h('div', { class: 'alert' + (fresh ? ' fresh' : '') },
    h('span', { class: out ? 'dir-out' : 'dir-in' }, t(out ? 'direction_out_short' : 'direction_in_short')),
    h('div', { class: 'alert-main' },
      h('div', { class: 'row tight' },
        h('span', { class: 'amount' }, fmtAmount(a.amount) + ' ' + a.asset),
        h('span', { class: 'chip plain' }, a.chain_name || a.chain),
        a.label ? h('span', { class: 'dim small' }, a.label) : null),
      h('div', { class: 'small dim row tight' },
        addrView(a.address, { full: true }),
        h('span', { class: 'arrow' }, out ? '→' : '←'),
        addrView(a.counterparty, { full: true, label }))),
    h('div', { class: 'alert-when' },
      h('div', null, ago(a.time)),
      a.tx_url ? h('a', { href: a.tx_url, class: 'small' }, t('tx_link'), ' ↗')
               : h('a', { href: '#/inspect?q=' + encodeURIComponent(a.tx_id), class: 'small' }, t('tx_link'))));
}

const INTERVALS = [30, 60, 300, 900, 3600];

function intervalLabel(sec) {
  return sec < 60 ? t('sec', sec) : sec < 3600 ? t('min', Math.round(sec / 60)) : t('hour', Math.round(sec / 3600));
}

export async function mount(root, route, { meta, alive }) {
  root.append(h('div', { class: 'page-head' },
    h('div', null,
      h('div', { class: 'page-title' }, t('nav_monitor')),
      h('div', { class: 'page-sub' }, t('mon_sub')))));
  if (!meta.monitor) {
    root.append(note('bad', t('feature_off'), ' ', meta.data_note || ''));
    return;
  }

  const tiles = h('div', { class: 'tiles' });
  const listBox = h('div');
  const feed = h('div', { class: 'panel' });
  const live = h('span', { class: 'dot wait', title: t('mon_connecting') });
  const notifyBox = h('div', { class: 'panel' });
  let alerts = [];
  let historyRequest = 0;
  let stream = null;
  let timer = null;

  // ----- add form -----
  const fAddr = h('input', { type: 'text', spellcheck: false, placeholder: t('mon_addr_ph'), value: route.params.get('add') || '', required: true });
  const fLabel = h('input', { type: 'text', placeholder: t('mon_label_ph'), maxLength: 80 });
  const fDir = h('select', null,
    h('option', { value: 'any' }, t('dir_any')), h('option', { value: 'out' }, t('dir_out')), h('option', { value: 'in' }, t('dir_in')));
  const fMin = h('input', { type: 'number', min: '0', step: 'any', placeholder: '0' });
  const fInt = h('select', null, INTERVALS.map(s => h('option', { value: String(s), selected: s === 60 }, intervalLabel(s))));
  const fBtn = h('button', { type: 'submit' }, t('mon_watch'));
  const field = (label, control) => h('label', { class: 'field' }, h('span', null, label), control);

  const form = h('form', { class: 'panel', onSubmit: addWatch },
    h('div', { class: 'form-row' },
      field(t('address'), fAddr), field(t('mon_label'), fLabel), field(t('mon_direction'), fDir),
      field(t('mon_min'), fMin), field(t('mon_interval'), fInt), fBtn),
    h('p', { class: 'small faint section-gap' }, t('mon_hint')));

  async function addWatch(e) {
    e.preventDefault();
    fBtn.disabled = true;
    try {
      await api('/watch', { method: 'POST', body: {
        address: fAddr.value.trim(), label: fLabel.value.trim(), direction: fDir.value,
        min_amount: parseFloat(fMin.value) || 0, interval: parseInt(fInt.value, 10)
      } });
      fAddr.value = ''; fLabel.value = ''; fMin.value = '';
      toast(t('mon_added'));
      await refresh();
    } catch (err) {
      toast(err.message, true);
    } finally {
      fBtn.disabled = false;
    }
  }

  // ----- watchlist -----
  function paintStats(st) {
    const tile = (v, k) => h('div', { class: 'tile' }, h('div', { class: 'tile-v' }, String(v)), h('div', { class: 'tile-k' }, k));
    clear(tiles).append(tile(st.watches, t('mon_t_watches')), tile(st.active, t('mon_t_active')),
      tile(st.failing, t('mon_t_failing')), tile(st.alerts, t('mon_t_alerts')));
  }

  function statusCell(w) {
    if (w.paused) return h('span', { class: 'row tight' }, h('span', { class: 'dot' }), t('mon_paused'));
    if (w.last_error) return h('span', { class: 'row tight', title: w.last_error }, h('span', { class: 'dot bad' }), h('span', null, t('mon_failing'), h('div', { class: 'small faint break' }, w.last_error)));
    if (!w.primed) return h('span', { class: 'row tight' }, h('span', { class: 'dot wait' }), t('mon_priming'));
    // some sources stayed unread: the watch works, but silence there proves nothing
    if (w.last_gap) return h('span', { class: 'row tight', title: w.last_gap }, h('span', { class: 'dot wait' }), h('span', null, t('mon_gap', ago(w.last_check)), h('div', { class: 'small faint break' }, w.last_gap)));
    return h('span', { class: 'row tight' }, h('span', { class: 'dot live' }), ago(w.last_check));
  }

  async function act(fn, done) {
    try {
      await fn();
      if (done) toast(done);
      await refresh();
    } catch (err) {
      toast(err.message, true);
    }
  }

  function paintList(watches) {
    clear(listBox);
    if (!watches.length) {
      listBox.append(empty(h('b', null, t('mon_empty_title')), h('br'), t('mon_empty')));
      return;
    }
    listBox.append(h('div', { class: 'table-wrap' }, h('table', null,
      h('thead', null, h('tr', null,
        h('th', null, t('mon_subject')), h('th', null, t('network')), h('th', null, t('mon_direction')),
        h('th', { class: 'num' }, t('mon_min')), h('th', null, t('mon_interval')), h('th', null, t('status')),
        h('th', { class: 'num' }, t('mon_t_alerts')), h('th', null, ''))),
      h('tbody', null, watches.map(w => h('tr', null,
        h('td', null, w.label ? h('div', null, h('b', null, w.label)) : null, addrView(w.address)),
        h('td', null, h('span', { class: 'chip plain' }, tOr('family_' + w.chain, w.chain))),
        h('td', null, t('dir_' + w.direction)),
        h('td', { class: 'num' }, w.min_amount ? fmtAmount(w.min_amount) : '-'),
        h('td', { class: 'nowrap' }, intervalLabel(w.interval)),
        h('td', null, statusCell(w)),
        h('td', { class: 'num' }, String(w.alerts)),
        h('td', { class: 'nowrap right' },
          h('button', { type: 'button', class: 'btn-ghost btn-mini', onClick: e => {
            e.target.disabled = true;
            act(async () => {
              const d = await api('/watch/' + w.id + '/poll', { method: 'POST' });
              toast(t('mon_polled', d.raised.length));
            });
          } }, t('mon_check')), ' ',
          h('button', { type: 'button', class: 'btn-ghost btn-mini',
            onClick: () => act(() => api('/watch/' + w.id, { method: 'PATCH', body: { paused: !w.paused } })) },
            w.paused ? t('mon_resume') : t('mon_pause')), ' ',
          h('button', { type: 'button', class: 'btn-ghost btn-mini danger',
            onClick: () => { if (confirm(t('mon_confirm_remove'))) act(() => api('/watch/' + w.id, { method: 'DELETE' }), t('removed')); } },
            t('remove')))))))));
  }

  async function refresh() {
    const d = await api('/watch');
    if (!alive()) return;
    paintStats(d.stats);
    paintList(d.watches);
  }

  // ----- alert feed -----
  function paintFeed(freshId) {
    clear(feed);
    if (!alerts.length) {
      feed.append(empty(t('mon_no_alerts')));
      return;
    }
    alerts.slice(0, 200).forEach(a => feed.append(alertRow(a, a.id === freshId)));
    if (window.ChainhoundRail) window.ChainhoundRail.markSeen(alerts[0].id);
  }

  async function syncFeed() {
    const request = ++historyRequest;
    const latest = alerts[0]?.id;
    const history = await api('/alerts?limit=200');
    if (!alive() || request !== historyRequest) return;
    const newer = alerts.filter(a => !latest || a.id > latest);
    const rows = new Map([...history.alerts, ...newer].map(a => [a.id, a]));
    alerts = [...rows.values()].sort((a, b) => b.id.localeCompare(a.id)).slice(0, 200);
    paintFeed();
  }

  function connect() {
    stream = new EventSource('/api/v1/alerts/stream');
    stream.onopen = () => {
      live.className = 'dot live';
      live.title = t('mon_live');
      syncFeed().catch(err => { if (alive()) toast(err.message, true); });
    };
    stream.onerror = () => { live.className = 'dot bad'; live.title = t('mon_reconnecting'); };
    stream.addEventListener('alert', ev => {
      let a;
      try { a = JSON.parse(ev.data); } catch (e) { return; }
      if (alerts.some(x => x.id === a.id)) return;
      alerts.unshift(a);
      if (alerts.length > 200) alerts.pop();
      paintFeed(a.id);
      refresh().catch(() => {});
    });
  }

  // ----- notification channels -----
  function paintNotify(v) {
    clear(notifyBox);
    const secretChanges = {};
    const tgChat = h('input', { type: 'text', autocomplete: 'off', value: v.telegram_chat || '', placeholder: t('ntf_chat_ph') });

    // Mount credential inputs only while editing so login autofill cannot populate the idle form.
    function secretField(key, label, placeholder, mask, action) {
      const labelId = 'notify-' + key + '-label';
      const slot = h('div', { class: 'row tight' });
      const edit = h('button', { type: 'button', class: 'btn-ghost btn-mini', onClick: () => {
        const input = h('input', {
          type: 'password', autocomplete: 'new-password', spellcheck: false,
          'aria-labelledby': labelId, placeholder: t(placeholder),
          onInput: e => {
            const input = e.currentTarget;
            if (input.matches(':is(:autofill, :-webkit-autofill)')) input.value = '';
            const value = input.value.trim();
            if (value) secretChanges[key] = value;
            else delete secretChanges[key];
          }
        });
        const cancel = h('button', { type: 'button', class: 'btn-ghost btn-mini', onClick: () => {
          delete secretChanges[key];
          showEdit();
          edit.focus();
        } }, t('ntf_cancel'));
        slot.replaceChildren(input, cancel);
        input.focus();
      } }, t(action));
      function showEdit() {
        slot.replaceChildren(edit);
        if (mask) slot.append(h('small', { class: 'dim mono break' }, mask));
      }
      showEdit();
      return h('div', { class: 'field' }, h('span', { id: labelId }, t(label)), slot);
    }
    const state = (on, key) => {
      const err = (v.last_error || {})[key], ok = (v.last_ok || {})[key];
      if (!on) return h('span', { class: 'chip' }, t('ntf_off'));
      if (err) return h('span', { class: 'chip red plain', title: err }, t('ntf_failed'));
      return h('span', { class: 'chip green plain' }, ok ? t('ntf_ok', ago(ok)) : t('ntf_on'));
    };
    const save = h('button', { type: 'submit' }, t('save'));
    const test = h('button', { type: 'button', class: 'btn-ghost', onClick: async () => {
      test.disabled = true;
      try {
        const d = await api('/notify/test', { method: 'POST' });
        const bad = Object.entries(d.result).filter(([, r]) => r !== 'ok');
        if (bad.length) toast(bad.map(([c, r]) => c + ': ' + r).join('; '), true);
        else toast(t('ntf_test_ok', Object.keys(d.result).join(', ')));
        paintNotify(d.channels);
      } catch (err) { toast(err.message, true); } finally { test.disabled = false; }
    } }, t('ntf_test'));

    const clearBtn = key => h('button', { type: 'button', class: 'btn-ghost btn-mini danger', onClick: async () => {
      try { paintNotify(await api('/notify', { method: 'PUT', body: key })); toast(t('removed')); }
      catch (err) { toast(err.message, true); }
    } }, t('ntf_clear'));

    notifyBox.append(h('form', { autocomplete: 'off', onSubmit: async e => {
      e.preventDefault();
      if (save.disabled) return;
      const body = { ...secretChanges };
      if (tgChat.value.trim() !== (v.telegram_chat || '')) body.telegram_chat = tgChat.value.trim();
      if (!Object.keys(body).length) { toast(t('ntf_nothing')); return; }
      save.disabled = true;
      try { paintNotify(await api('/notify', { method: 'PUT', body })); toast(t('saved')); }
      catch (err) { toast(err.message, true); } finally { save.disabled = false; }
    } },
      h('div', { class: 'grid3' },
        h('div', null,
          h('div', { class: 'row tight section-gap-b' }, h('b', null, 'Telegram'), state(v.telegram, 'telegram'),
            v.telegram ? clearBtn({ telegram_token: '', telegram_chat: '' }) : null),
          secretField('telegram_token', 'ntf_token', 'ntf_token_ph', v.telegram_token, v.telegram_token ? 'ntf_replace_token' : 'ntf_add_token'),
          h('label', { class: 'field section-gap' }, h('span', null, t('ntf_chat')), tgChat)),
        h('div', null,
          h('div', { class: 'row tight section-gap-b' }, h('b', null, 'Discord'), state(v.discord, 'discord'),
            v.discord ? clearBtn({ discord_webhook: '' }) : null),
          secretField('discord_webhook', 'ntf_discord', 'ntf_discord_ph', v.discord_webhook, v.discord_webhook ? 'ntf_replace_url' : 'ntf_add_url')),
        h('div', null,
          h('div', { class: 'row tight section-gap-b' }, h('b', null, 'Webhook'), state(v.webhook, 'webhook'),
            v.webhook ? clearBtn({ webhook: '' }) : null),
          secretField('webhook', 'ntf_webhook', 'ntf_webhook_ph', v.webhook_url, v.webhook_url ? 'ntf_replace_url' : 'ntf_add_url'))),
      h('div', { class: 'row section-gap' }, save, test, h('span', { class: 'small faint grow' }, t('ntf_hint')))));
  }

  root.append(
    tiles,
    h('section', { class: 'section' }, h('h2', { class: 'h2' }, t('mon_add')), form),
    h('section', { class: 'section' }, h('h2', { class: 'h2' }, t('mon_list')), listBox),
    h('section', { class: 'section' },
      h('h2', { class: 'h2' }, t('mon_feed'), live, h('span', { class: 'spacer' }),
        h('button', { type: 'button', class: 'btn-ghost btn-mini danger', onClick: async () => {
          if (!confirm(t('mon_confirm_clear'))) return;
          try {
            await api('/alerts', { method: 'DELETE' });
            await Promise.all([syncFeed(), refresh()]);
          }
          catch (err) { toast(err.message, true); }
        } }, t('mon_clear'))),
      feed),
    h('section', { class: 'section' }, h('h2', { class: 'h2' }, t('ntf_title')), notifyBox));

  listBox.append(loading());
  try {
    const [, a, n] = await Promise.all([refresh(), api('/alerts?limit=200'), api('/notify')]);
    if (!alive()) return () => {};
    alerts = a.alerts;
    paintFeed();
    paintNotify(n);
  } catch (e) {
    clear(listBox).append(note('bad', e.message));
  }
  if (!alive()) return () => {};
  connect();
  timer = setInterval(() => refresh().catch(() => {}), 15000);
  if (fAddr.value) fLabel.focus();

  return () => {
    if (stream) stream.close();
    if (timer) clearInterval(timer);
  };
}
