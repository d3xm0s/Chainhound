// Browse finalized receipt logs independently of the wallet timing analysis.
window.ChainhoundDemixPool = (() => {
  const width = 601;
  const views = new Map();

  function eth(wei) {
    const digits = wei.padStart(19, '0');
    const tail = digits.slice(-18).replace(/0+$/, '');
    return digits.slice(0, -18) + (tail ? '.' + tail : '') + ' ETH';
  }

  function mount(container, {address, block, lang}) {
    if (!container || !Number.isSafeInteger(block) || block < 0) return;
    const copy = (en, ru) => lang === 'ru' ? ru : en;
    const make = (tag, text) => {
      const el = document.createElement(tag);
      if (text !== undefined) el.textContent = text;
      return el;
    };
    let state = views.get(address);
    if (!state || state.to > block) {
      state = {from: Math.max(0, block - width + 1), to: block, open: false, page: null};
      views.set(address, state);
    }
    state.controller?.abort();
    const journal = make('details');
    journal.className = 'pool-journal';
    const title = make('summary', copy('Pool events', 'События пула'));
    const form = make('form');
    form.className = 'history-controls';
    const start = make('input');
    start.type = 'number';
    start.min = '0'; start.max = String(block); start.step = '1'; start.required = true;
    const label = make('label', copy('First block', 'Первый блок'));
    label.append(start);
    const apply = make('button', copy('Show', 'Показать'));
    apply.type = 'submit';
    const nav = make('div');
    nav.className = 'history-controls';
    const action = (label, onClick) => {
      const button = make('button', label);
      button.type = 'button';
      button.onclick = onClick;
      return button;
    };
    const older = action(copy('Earlier blocks', 'Раньше'), () => select(Math.max(0, state.from - width), state.from - 1));
    const newer = action(copy('Later blocks', 'Позже'), () => select(state.to + 1, Math.min(block, state.to + width)));
    const retry = action(copy('Retry', 'Повторить'), () => load());
    const status = make('p');
    status.setAttribute('role', 'status');
    const source = make('small');
    const diagnostic = make('details');
    const reason = make('p');
    diagnostic.append(make('summary', copy('Source error', 'Ошибка источника')), reason);
    diagnostic.hidden = true;
    const list = make('div');
    list.className = 'pool-events';
    const range = () => copy('Blocks ', 'Блоки ') + state.from + '-' + state.to;
    const setup = () => {
      start.value = String(state.from);
      older.disabled = state.from === 0;
      newer.disabled = state.to === block;
      retry.hidden = true;
    };

    function render(page) {
      source.textContent = page.source ? copy('Source: ', 'Источник: ') + page.source : '';
      const deposits = page.events.filter(e => e.kind === 'deposit').length;
      status.textContent = range() + ' · ' + copy('Deposits', 'Депозиты') + ' ' + deposits + ' · ' +
        copy('Withdrawals', 'Выводы') + ' ' + (page.events.length - deposits);
      const fragment = document.createDocumentFragment();
      for (const e of page.events) {
        const row = make('article');
        row.className = 'history-row';
        const withdrawal = e.kind === 'withdrawal';
        row.append(make('strong', (withdrawal ? copy('Withdrawal', 'Вывод') : copy('Deposit', 'Депозит')) + ' · ' + eth(e.amount_wei)));
        row.append(make('small', copy('Block ', 'Блок ') + e.block + ' · ' + copy('Log ', 'Лог ') + e.log_index));
        if (withdrawal) {
          row.append(make('div', copy('Recipient ', 'Получатель ') + e.recipient));
          row.append(make('small', copy('Relayer ', 'Ретранслятор ') + e.relayer + ' · ' + copy('Fee ', 'Комиссия ') + eth(e.fee_wei)));
        } else {
          row.append(make('small', copy('Deposit index ', 'Индекс депозита ') + e.leaf_index));
        }
        const link = make('a', e.tx);
        link.href = 'https://eth.blockscout.com/tx/' + e.tx + '?tab=logs';
        link.target = '_blank'; link.rel = 'noopener noreferrer';
        row.append(link);
        fragment.append(row);
      }
      list.replaceChildren(fragment);
    }

    async function load() {
      state.controller?.abort();
      const request = new AbortController();
      state.controller = request;
      setup();
      source.textContent = '';
      diagnostic.hidden = true;
      list.replaceChildren();
      status.textContent = range() + ' · ' + copy('Reading Ethereum events...', 'Читаем события Ethereum...');
      try {
        const params = new URLSearchParams({address, from_block: state.from, to_block: state.to});
        const response = await fetch('/api/demix/pool-events?' + params, {signal: request.signal});
        if (!response.ok) {
          const failure = await response.json().catch(() => null);
          throw Error(failure?.error || 'HTTP ' + response.status);
        }
        const page = await response.json();
        if (request.signal.aborted || !container.isConnected) return;
        if (page.from_block !== state.from || page.to_block !== state.to || !Array.isArray(page.events)) throw Error('invalid range');
        state.page = page;
        render(page);
      } catch (e) {
        if (request.signal.aborted || !container.isConnected) return;
        status.textContent = range() + ' · ' + copy('Could not verify the events in this range.', 'Не удалось проверить события в этом диапазоне.');
        reason.textContent = e.message;
        diagnostic.hidden = false;
        retry.hidden = false;
      }
    }

    function select(from, to) {
      state.from = from; state.to = to; state.page = null;
      load();
    }
    form.onsubmit = event => {
      event.preventDefault();
      if (form.reportValidity()) select(start.valueAsNumber, Math.min(block, start.valueAsNumber + width - 1));
    };
    form.append(label, apply);
    nav.append(older, newer, retry);
    journal.append(title, form, nav, status, source, diagnostic, list);
    container.replaceChildren(journal);
    setup();
    journal.ontoggle = () => {
      state.open = journal.open;
      if (!journal.open) { state.controller?.abort(); return; }
      if (state.page) render(state.page);
      else load();
    };
    journal.open = state.open;
  }
  return {mount};
})();
