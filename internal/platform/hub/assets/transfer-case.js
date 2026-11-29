// Case controls are shared by the hourly transaction list and the graph edge inspector.
(() => {
  const saved = new Map();

  function rowKey(row) {
    const parts = [row.chain, row.tx_id, row.event_id || ''];
    if (!row.event_id) parts.push(row.from, row.to, row.asset_id || row.asset, row.amount_exact || String(row.amount), row.occurrence || 1);
    return JSON.stringify(parts);
  }

  window.chainhoundCaseButton = function (row, lang) {
    const label = (en, ru) => lang === 'ru' ? ru : en;
    const wrap = document.createElement('div');
    wrap.className = 'movement-case';
    wrap.setAttribute('aria-live', 'polite');
    const button = document.createElement('button');
    button.type = 'button';
    button.textContent = label('Add to case', 'В кейс');
    button.setAttribute('aria-haspopup', 'dialog');
    const key = rowKey(row);
    wrap.dataset.movementKey = key;
    wrap.append(button);

    function displaySaved(host, result) {
      let link = host.querySelector('a');
      if (!link) {
        link = document.createElement('a');
        link.target = '_blank';
        link.rel = 'noopener noreferrer';
        host.append(link);
      }
      link.href = '/hub#/cases/' + encodeURIComponent(result.case_id) + '?movement=' + encodeURIComponent(result.movement_id);
      link.textContent = label('Open in case', 'Открыть в кейсе');
      link.setAttribute('aria-label', link.textContent + ' · ' + result.case_title);
    }
    if (saved.has(key)) displaySaved(wrap, saved.get(key));

    button.onclick = async () => {
      button.disabled = true;
      try {
        const { h, api } = await import('./core.js');
        if (document.querySelector('.movement-case-dialog')) return;
        const select = h('select', { name: 'case', disabled: true });
        const title = h('input', { name: 'title', maxLength: 160, required: true, autocomplete: 'off' });
        const titleLabel = h('label', {hidden: true}, label('Case title', 'Название кейса'), title);
        const status = h('p', { class: 'movement-case-status', role: 'status' }, label('Loading cases...', 'Загрузка кейсов...'));
        const save = h('button', { type: 'submit', disabled: true }, label('Save transfer', 'Сохранить перевод'));
        const cancel = h('button', { type: 'button', class: 'movement-case-cancel' }, label('Cancel', 'Отмена'));
        const sync = () => {
          const creating = select.value === '';
          titleLabel.hidden = !creating;
          title.disabled = !creating;
        };
        select.addEventListener('change', () => { sync(); if (!title.disabled) title.focus(); });
        const requestKey = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('');
        const form = h('form', null,
          h('h2', {id:'movement-case-title'}, label('Save transfer', 'Сохранить перевод')),
          h('p', {class:'movement-case-summary'}, (row.amount_exact || String(row.amount)) + ' ' + row.asset + ' · ' + row.chain),
          h('label', null, label('Case', 'Кейс'), select), titleLabel, status,
          h('div', {class:'movement-case-actions'}, cancel, save));
        const dialog = h('dialog', {class:'movement-case-dialog', 'aria-labelledby':'movement-case-title'}, form);
        let saving = false;
        cancel.onclick = () => dialog.close();
        dialog.addEventListener('cancel', event => { if (saving) event.preventDefault(); });
        dialog.addEventListener('close', () => { dialog.remove(); if (button.isConnected) button.focus({preventScroll:true}); }, {once:true});
        form.onsubmit = async event => {
          event.preventDefault();
          if (save.disabled) return;
          const caseID = select.value;
          saving = true;
          select.disabled = title.disabled = cancel.disabled = save.disabled = true;
          status.textContent = label('Saving...', 'Сохранение...');
          try {
            const result = await api(caseID ? '/cases/' + encodeURIComponent(caseID) + '/movements' : '/cases', {
              method: 'POST', body: caseID ? row : {title:title.value.trim(), request_key:requestKey, movement:row}
            });
            saved.set(key, result);
            if (saved.size > 300) saved.delete(saved.keys().next().value);
            for (const host of document.querySelectorAll('.movement-case')) {
              if (host.dataset.movementKey === key) displaySaved(host, result);
            }
            dialog.close();
          } catch (err) {
            status.textContent = err.message;
            save.disabled = select.disabled = cancel.disabled = false;
            sync();
          } finally { saving = false; }
        };
        document.body.append(dialog);
        dialog.showModal();
        try {
          const {cases} = await api('/cases');
          if (!dialog.open) return;
          for (const c of cases) select.append(h('option', {value:c.id}, c.title));
          select.append(h('option', {value:''}, label('New case', 'Новый кейс')));
          select.disabled = save.disabled = false;
          status.textContent = '';
          sync();
          (title.disabled ? select : title).focus();
        } catch (err) {
          status.textContent = err.message;
        }
      } catch (err) {
        let error = wrap.querySelector('[role=alert]');
        if (!error) {
          error = document.createElement('span');
          error.setAttribute('role', 'alert');
          wrap.append(error);
        }
        error.textContent = err.message;
      } finally {
        button.disabled = false;
      }
    };
    return wrap;
  };
})();
