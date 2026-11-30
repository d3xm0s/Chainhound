// Chainhound - keys: personal credentials and private endpoints of the investigator

import { h, clear, api, note, toast } from './core.js';
import { t } from './i18n.js';

// row - one credential: masked value, origin badge, edit slot
function row(item, onSave, onClear) {
  const box = h('div', { class: 'panel key-row' });
  const badge = item.source === 'env' ? t('keys_env') : item.set ? t('keys_file') : '';
  const head = h('div', { class: 'row tight key-head' },
    h('span', { class: 'chip plain' }, t('keys_' + item.name.replace(':', '_'))),
    h('span', { class: 'key-value dim small' }, item.set ? item.masked : t('keys_none')),
    badge ? h('span', { class: 'chip ' + (item.source === 'env' ? 'violet' : 'plain') }, badge) : null,
    h('button', { class: 'btn-ghost btn-mini' }, t('keys_edit')));
  const slot = h('div', { class: 'key-slot' });
  box.append(head, slot);
  head.lastChild.onclick = () => {
    clear(slot);
    const input = h('input', {
      type: 'password', autocomplete: 'new-password', spellcheck: false,
      placeholder: t('keys_ph'), class: 'key-input'
    });
    const save = h('button', { class: 'btn-mini' }, t('keys_save'));
    const cancel = h('button', { class: 'btn-ghost btn-mini' }, t('keys_cancel'));
    const del = item.source === 'env' ? null : h('button', { class: 'btn-ghost danger btn-mini' }, t('keys_clear'));
    save.onclick = async () => {
      const value = input.value.trim();
      if (!value) return;
      try {
        await onSave(value);
        toast(t('keys_saved'));
      } catch (e) {
        toast(e.message, true);
      }
    };
    cancel.onclick = () => clear(slot);
    if (del) del.onclick = () => onClear();
    slot.append(input, save, cancel);
    if (del) slot.append(del);
    input.focus();
  };
  return box;
}

export async function mount(root, route, { meta, alive }) {
  root.append(h('div', { class: 'page-head' },
    h('div', null,
      h('div', { class: 'page-title' }, t('nav_keys')),
      h('div', { class: 'page-sub' }, t('keys_sub')))));

  const box = h('div');
  root.append(box);

  async function render() {
    let view;
    try {
      view = await api('/keys');
    } catch (e) {
      clear(box).append(note('bad', t('err_view'), ' ', e.message));
      return;
    }
    if (!alive()) return;
    clear(box);

    const save = patch => api('/keys', { method: 'PUT', body: patch }).then(render);

    box.append(h('div', { class: 'panel key-note small dim' }, t('keys_note')));

    box.append(row(view.envio_token, v => save({ envio_token: v }), async () => {
      await save({ envio_token: '' });
    }));
    box.append(row(view.solana_rpc, v => save({ solana_rpc: v }), async () => {
      await save({ solana_rpc: '' });
    }));

    // blockbook - one row per network, add and remove freely
    const book = h('div', { class: 'panel' });
    book.append(h('div', { class: 'panel-title' }, t('keys_blockbook')));
    for (const it of view.blockbook || []) {
      const badge = it.source === 'env' ? t('keys_env') : it.set ? t('keys_file') : '';
      const line = h('div', { class: 'row tight key-head' },
        h('span', { class: 'chip plain' }, it.name),
        h('span', { class: 'key-value dim small' }, it.masked),
        badge ? h('span', { class: 'chip ' + (it.source === 'env' ? 'violet' : 'plain') }, badge) : null,
        it.source === 'env' ? null : h('button', { class: 'btn-ghost danger btn-mini' }, t('keys_remove')));
      if (it.source !== 'env') {
        line.lastChild.onclick = () => {
          const patch = { blockbook: {} };
          patch.blockbook[it.name] = '';
          save(patch);
        };
      }
      book.append(line);
    }
    const netInput = h('input', { type: 'text', spellcheck: false, placeholder: t('keys_net_ph'), class: 'key-input short' });
    const urlInput = h('input', { type: 'text', spellcheck: false, placeholder: t('keys_url_ph'), class: 'key-input' });
    const add = h('button', { class: 'btn-mini' }, t('keys_add'));
    add.onclick = async () => {
      const patch = { blockbook: {} };
      patch.blockbook[netInput.value.trim()] = urlInput.value.trim();
      try {
        await save(patch);
        toast(t('keys_saved'));
      } catch (e) {
        toast(e.message, true);
      }
    };
    book.append(h('div', { class: 'key-slot' }, netInput, urlInput, add));
    box.append(book);
  }

  render();
}
