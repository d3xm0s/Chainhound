// The local transfer history and the earliest verified transaction have separate coverage.
const firstActivityUI = (() => {
  const networks = ['ethereum', 'bsc', 'polygon', 'arbitrum', 'optimism', 'base'];
  const views = new WeakMap();
  const queue = [];
  let running = 0, inspector = null;
  const tr = (en, ru) => lang === 'ru' ? ru : en;
  const backLabel = () => tr('Back to first activity', 'К первой активности');
  const utc = stamp => new Date(stamp * 1000).toISOString().slice(0, 19).replace('T', ' ') + ' UTC';
  const node = (tag, cls, text) => {
    const el = document.createElement(tag);
    if (cls) el.className = cls;
    if (text != null) el.textContent = text;
    return el;
  };
  function button(cls, text, fn) {
    const el = node('button', cls, text);
    el.type = 'button'; el.onclick = fn;
    return el;
  }
  function link(text, url) {
    const href = safeExternalURL(url);
    const el = node(href ? 'a' : 'span', '', text);
    if (href) { el.href = href; el.target = '_blank'; el.rel = 'noopener noreferrer'; }
    return el;
  }
  function feedName(feed) {
    return {native:tr('Native transfers','Нативные переводы'), erc20:'ERC-20', internal:tr('Internal transfers','Внутренние переводы')}[feed] || feed;
  }
  function stateName(state) {
    return {found:tr('Earliest in the index','Первое в индексе'), empty:tr('No activity in range','В диапазоне операций нет'),
      partial:tr('Partial coverage','Неполное покрытие'), unavailable:tr('Source unavailable','Источник недоступен')}[state] ||
      tr('Index not checked','Индекс не проверен');
  }
  function roleName(role) {
    return {spent_input:tr('Spent input','Расход входа адреса'), fee_payer:tr('Signed as fee payer','Подписал как плательщик комиссии'),
      contract_owner:tr('Account in owner_address','Аккаунт в поле owner_address'), account:tr('Initiating account','Аккаунт-инициатор')}[role];
  }
  function reasonText(reason) {
    return {sample_only:tr('Checked sampled transactions','Проверены транзакции выборки'), no_match:tr('No matching initiator in checked hashes','Совпадений в проверенных хешах нет'),
      read_incomplete:tr('Some transaction records were unavailable','Часть записей транзакций недоступна'),
      empty_sample:tr('No dated hashes to check','Нет датированных хешей для проверки'),
      signer_unavailable:tr('The source does not identify the original signer','Источник не подтверждает исходного подписанта'),
      timestamp_tie:tr('Order within the block is uncertain','Порядок в пределах блока не установлен')}[reason] || reason;
  }
  function coverageText(search) {
    if (!search) return stateName();
    const range = search.state !== 'unavailable' && search.to_block > 0 ?
      ' · ' + tr('blocks ', 'блоки ') + (search.from_block || 0) + '-' + search.to_block : '';
    return stateName(search.state) + range;
  }
  function graphReturn(origin) {
    const row = [...document.querySelectorAll('#first-activity .fa-network')].find(el => el.dataset.chain === origin.chain);
    const target = origin.button?.isConnected ? origin.button :
      row?.querySelector('[data-kind="' + origin.kind + '"] .fa-graph') || row?.querySelector('summary');
    target?.focus({preventScroll:true});
    target?.scrollIntoView({block:'nearest'});
  }
  function closeInspector(restore = false) {
    if (!inspector) return;
    const {overlay, origin} = inspector;
    inspector = null;
    overlay.remove();
    if (restore) graphReturn(origin);
  }
  function eventSummary(event, kind) {
    if (kind === 'outgoing') {
      if (event.role && event.role !== 'sender') return roleName(event.role) || tr('Transaction','Транзакция');
      const label = event.contract_creation ? tr('Contract creation','Создание контракта') : tr('External transaction','Внешняя транзакция');
      return [label, event.status === 'failed' ? tr('Failed','Не исполнена') : '',
        event.amount_exact != null ? tr('Value ', 'Значение ') + event.amount_exact + ' ' + event.asset : ''].filter(Boolean).join(' · ');
    }
    return (event.amount_exact || String(event.amount)) + ' ' + event.asset +
      (event.kind || event.event_id?.startsWith('trace:') ? ' · ' + feedName(event.kind || 'internal') : '');
  }
  function viewOnGraph(event, kind, origin) {
    // Provider-specific accounting IDs cannot be merged into canonical trace IDs.
    const portable = !event.event_id?.startsWith('3xpl:');
    if (kind === 'incoming' && portable && event.from && event.to && showHistoryTransfer(event)) {
      fingerprintGraphOrigin = {...origin, first:true};
      document.getElementById('edge-close').textContent = backLabel();
      return;
    }
    // A route can show calls and unmergeable evidence without changing the monetary graph.
    closeInspector();
    const overlay = node('div');
    overlay.id = 'fa-overlay';
    const card = node('section'); card.id = 'fa-tx-card';
    const heading = node('h2', '', kind === 'incoming' ? tr('Incoming movement','Входящий перевод') :
      tr('Initiated transaction','Исходящая транзакция'));
    heading.tabIndex = -1;
    const route = node('div','fa-route');
    function endpoint(label, value) {
      const el = node('div','fa-endpoint');
      el.append(node('span','',label), document.createTextNode(value));
      return el;
    }
    const unknown = tr('Unknown','Неизвестно');
    route.append(endpoint(t('flow_from'), event.from || unknown), node('span','','→'),
      endpoint(t('flow_to'), event.to || event.created_contract || (event.contract_creation ? tr('Contract creation','Создание контракта') : tr('No single destination','Единый получатель не указан'))));
    const actions = node('div','fa-actions');
    actions.append(button('', backLabel(), () => closeInspector(true)));
    if (kind === 'incoming' && typeof window.chainhoundCaseButton === 'function') actions.append(window.chainhoundCaseButton(event, lang));
    card.append(heading, node('div','',apiNetworkName(event.chain) + ' · ' + utc(event.timestamp)),
      route, node('div','',eventSummary(event,kind)), link(event.tx_id,txExplorerURL(event.chain,event.tx_id)), actions);
    overlay.append(card);
    document.getElementById('canvas-wrap').append(overlay);
    inspector = {overlay, origin};
    heading.focus({preventScroll:true});
    overlay.scrollIntoView({block:'nearest'});
  }
  document.addEventListener('keydown', e => {
    if (e.key === 'Escape' && inspector) { e.preventDefault(); closeInspector(true); }
  });
  function schedule(task) {
    queue.push(task);
    function next() {
      if (running >= 2 || !queue.length) return;
      running++;
      queue.shift()().finally(() => { running--; next(); });
    }
    next();
  }
  // A temporary provider gap can hide a previously verified, older event.
  // Keep its evidence and timestamp separate from the current read's coverage.
  function retainEvidence(result, previous) {
    if (!previous) return;
    for (const kind of ['incoming','outgoing']) {
      const fresh = result[kind], old = previous[kind];
      if (!fresh || fresh.state === 'found' || fresh.state === 'empty') continue;
      const saved = previous.prior?.[kind] || (old?.event && {
        event:old.event, source:previous.source, checked_at:previous.checked_at,
        label:kind === 'incoming' ? previous.funding_label : null
      });
      if (saved && (!fresh.event || saved.event.timestamp < fresh.event.timestamp)) {
        result.prior ||= {};
        result.prior[kind] = saved;
      }
    }
  }
  function mount(host, address, cache) {
    const evm = /^0x[0-9a-f]{40}$/i.test(address);
    const state = views.get(cache) || {pending:new Set(), errors:new Map(), ticket:0};
    views.set(cache, state);
    const chains = evm ? networks : [cache.fingerprint?.chain || cache.profile?.chain || selected?.chain].filter(Boolean);
    host.dataset.address = address;
    const title = tr('First activity','Первая активность');
    const summary = node('summary','',title);
    const body = node('div');
    host.append(summary, body);
    host.open = !!cache.firstActivityOpen;
    let started = false;
    function current() { return host.isConnected && currentNodeId === address; }
    function redraw(chain) {
      if (!current() || !started) return;
      const old = [...body.querySelectorAll('.fa-network')].find(el => el.dataset.chain === chain);
      if (old) {
        const next = networkPanel(chain);
        next.open = old.open;
        const coverage = next.querySelector('.fa-coverage');
        coverage.open = old.querySelector('.fa-coverage').open;
        const focused = document.activeElement;
        old.replaceWith(next);
        if (focused === old.querySelector('summary')) next.querySelector('summary').focus({preventScroll:true});
      }
      const all = body.querySelector('.fa-check-all');
      if (all) {
        all.disabled = state.pending.size > 0;
        all.textContent = state.pending.size ? tr('Networks remaining','Осталось сетей') + ' · ' + state.pending.size : tr('Check all networks', 'Проверить все сети');
      }
      const error = body.querySelector('.fa-archive-error');
      error.textContent = state.local?.archiveError ? tr('Local history unavailable','Локальная история недоступна') + ' · ' + state.local.archiveError : '';
    }
    state.redraw = redraw;
    async function readLocal() {
      const ticket = ++state.ticket;
      try {
        const result = await fullHistory.firstActivity(address,cache.fingerprint);
        if (state.ticket !== ticket) return;
        state.local = result;
      } catch (err) {
        if (state.ticket !== ticket) return;
        state.local = {networks:[], archiveError:err.message};
      }
      chains.forEach(key => state.redraw(key));
    }
    function request(chain) {
      if (state.pending.has(chain)) return;
      const version = workspaceVersion, hashes = !evm ? sampleHashes(chain) : [];
      state.pending.add(chain); state.errors.delete(chain); redraw(chain);
      schedule(async () => {
        try {
          if (version !== workspaceVersion) return;
          const url = '/api/first-activity';
          const result = evm ? await fetchJSON(url + '?' + new URLSearchParams({address,chain})) :
            await fetchJSON(url + '/sample', {method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({address,chain,tx_ids:hashes})});
          if (version !== workspaceVersion) return;
          if (result.address !== address || result.chain !== chain) throw new Error(tr('Response address or network differs','Ответ для другого адреса или сети'));
          cache.firstActivityResults ||= {};
          retainEvidence(result,cache.firstActivityResults[chain]);
          cache.firstActivityResults[chain] = result;
          saveState();
        } catch (err) { state.errors.set(chain,err.message); }
        finally { state.pending.delete(chain); state.redraw(chain); }
      });
    }
    function sampleHashes(chain) {
      const rows = (cache.fingerprint?.dated_transactions || []).filter(tx => tx.chain === chain);
      return [...new Set(rows.sort((a,b) => a.timestamp-b.timestamp).map(tx => tx.tx_id))].slice(0,8);
    }
    function networkPanel(chain) {
      const remote = cache.firstActivityResults?.[chain];
      const local = state.local?.networks?.find(row => row.chain === chain);
      const pending = state.pending.has(chain);
      const panel = node('details','fa-network');
      panel.dataset.chain = chain;
      panel.open = cache.firstActivityExpanded?.[chain] ?? (chain === (graphFilters.chain || chains[0]));
      panel.ontoggle = () => {
        if (!panel.isConnected || cache.firstActivityExpanded?.[chain] === panel.open) return;
        cache.firstActivityExpanded ||= {};
        cache.firstActivityExpanded[chain] = panel.open;
        saveState();
      };
      const head = node('summary','',apiNetworkName(chain));
      const results = [remote?.incoming, remote?.outgoing].filter(Boolean);
      const indexed = remote?.prior?.incoming?.event || remote?.incoming?.event;
      const useLocal = !!local?.incoming && (!indexed || local.incoming.timestamp < indexed.timestamp);
      const contradictsIndex = useLocal && (remote?.incoming?.state === 'found' || remote?.incoming?.state === 'empty');
      const complete = !contradictsIndex && results.length === 2 && results.every(row => ['found','empty'].includes(row.state));
      const badge = pending ? tr('Checking...','Проверяем...') : state.errors.has(chain) ? tr('Check failed','Ошибка проверки') :
        !remote ? tr('Index not checked','Без проверки') :
        complete ? tr('Index checked','Индекс проверен') : tr('Limited coverage','Есть ограничения');
      head.append(node('span','fa-badge' + (!pending && remote ? (complete ? ' fa-good' : ' fa-warn') : ''),badge));
      panel.append(head);
      const incoming = useLocal ? local.incoming : indexed;
      for (const kind of ['incoming','outgoing']) {
        const search = remote?.[kind];
        const prior = kind === 'incoming' && useLocal ? null : remote?.prior?.[kind];
        const event = kind === 'incoming' ? incoming : prior?.event || search?.event;
        const source = kind === 'incoming' && useLocal ? (local.source === 'archive' ? tr('Local archive','Локальный архив') : tr('Quick sample','Быстрая выборка')) : prior?.source || (search && remote?.source);
        const box = node('section','fa-event'); box.dataset.kind = kind;
        box.append(node('h4','', kind === 'incoming' ? tr('Earliest funding found','Первое найденное пополнение') :
          evm ? tr('First transaction sent by the address','Первая транзакция с адреса') : tr('Earliest verified activity in the sample','Первое подтверждённое исходящее действие в выборке')));
        if (event) {
          const time = node('time','',utc(event.timestamp)); time.dateTime = new Date(event.timestamp*1000).toISOString();
          const peer = kind === 'incoming' ? event.from : event.to || event.created_contract;
          box.append(time,node('div','',eventSummary(event,kind)));
          if (peer) box.append(node('div','',t(kind === 'incoming' ? 'flow_from' : 'flow_to') + ' · ' + peer));
          const label = prior ? prior.label : remote?.funding_label;
          if (kind === 'incoming' && !useLocal && label) box.append(node('div','fa-note',tr('Address label','Метка адреса') + ' · ' + label.name));
          box.append(link(event.tx_id,txExplorerURL(chain,event.tx_id)));
          const actions = node('div','fa-actions');
          const graph = button('fa-graph',t('fp_to_graph'),() => viewOnGraph(event,kind,{button:graph,chain,kind,address,tx:event.tx_id}));
          actions.append(graph); box.append(actions);
          if (prior) box.append(node('div','fa-note',tr('Previously verified','Подтверждено ранее') + ' · ' + utc(prior.checked_at)));
          if (event.verification) box.append(node('small','fa-note',event.verification));
          if (kind === 'incoming' && !prior && !useLocal && search?.same_transaction?.length) {
            const related = node('details');
            related.append(node('summary','',tr('Other funding in this transaction','Другие пополнения в этой транзакции')));
            for (const movement of search.same_transaction) {
              const entry = node('div','fa-event');
              const open = button('fa-graph',t('fp_to_graph'),() => viewOnGraph(movement,kind,{button:open,chain,kind,address,tx:movement.tx_id}));
              entry.append(node('div','',eventSummary(movement,kind)),node('div','',movement.from || ''),open);
              related.append(entry);
            }
            box.append(related);
          }
          if (kind === 'incoming' && useLocal && indexed) box.append(node('p','fa-note',tr('The local history contains an earlier movement.','В локальной истории найден более ранний перевод.')));
        } else {
          const message = search?.state === 'empty' ? tr('No match in the checked range.','В проверенном диапазоне таких операций нет.') :
            kind === 'incoming' ? tr('No dated funding found yet.','Пока нет найденного пополнения с датой.') :
            search ? tr('No confirmed transaction available.','Подтверждённая транзакция пока не найдена.') : tr('Verification required.','Требуется проверка.');
          box.append(node('div','fa-note', message));
        }
        if (source) box.append(node('div','fa-note',source));
        if (search && !(kind === 'incoming' && useLocal)) box.append(node('div','fa-note',coverageText(search)));
        if (kind === 'incoming' && useLocal && local.tied) box.append(node('div','fa-note',tr('Tied timestamps. Order is uncertain.','Несколько переводов в одну секунду. Порядок не установлен.')));
        panel.append(box);
      }
      const scope = node('details','fa-coverage');
      scope.append(node('summary','',tr('Sources and history depth','Источники и глубина истории')));
      const facts = node('ul');
      const fact = text => facts.append(node('li','',text));
      if (evm) {
        fact(tr('The index checks native, internal and ERC-20 movements. Outgoing uses the sender of the top-level transaction.',
          'Индекс проверяет нативные, внутренние и ERC-20 переводы. Исходящую определяем по полю from внешней транзакции.'));
        fact(tr('For several funding movements in the same transaction, one matching movement is shown.',
          'Если внутри самой ранней транзакции несколько пополнений, показано одно из них.'));
      } else {
        fact(tr('Sender checks cover up to eight of the oldest dated transaction hashes in the available sample.',
          'Для проверки исходящих берём до восьми самых ранних датированных хешей доступной выборки.'));
      }
      if (local?.first) fact(tr('Local observations','Локальные наблюдения') + ' · ' + utc(local.first) + ' - ' + utc(local.last));
      if (local?.undated || state.local?.sampleUndated) fact(tr('Some sample records have no date.','В выборке есть операции без даты.'));
      for (const feed of local?.feeds || []) {
        fact([tr('Archive','Архив'),feedName(feed.feed), feed.complete ? tr('source complete','источник прочитан') : tr('partial','частично'),
          feed.oldest ? tr('oldest block ','старейший блок ') + feed.oldest : '', feed.head ? tr('head ','верхний блок ') + feed.head : ''].filter(Boolean).join(' · '));
      }
      if (remote?.checked_at) fact(tr('Checked','Проверено') + ' · ' + utc(remote.checked_at));
      if (remote?.head) fact(tr('Finalized head','Финализированный блок') + ' · ' + remote.head);
      if (remote?.examined != null) fact(tr('Checked sample hashes','Проверено хешей выборки') + ' · ' + remote.examined + '/' + remote.submitted);
      for (const [feed, search] of Object.entries(remote?.feeds || {})) fact([feedName(feed),coverageText(search),search.reason].filter(Boolean).join(' · '));
      if (remote?.outgoing?.reason) fact(reasonText(remote.outgoing.reason));
      if (remote?.source_url) {
        const li = node('li'); li.append(link(tr('Address in explorer','Адрес в обозревателе'), remote.source_url)); facts.append(li);
      }
      scope.append(facts); panel.append(scope);
      const verify = button('fa-check', pending ? tr('Checking...','Проверяем...') : tr('Check network','Проверить сеть'),() => { readLocal(); request(chain); });
      verify.disabled = pending;
      panel.append(verify);
      if (state.errors.has(chain)) panel.append(node('p','fa-note fa-warn',state.errors.get(chain)));
      return panel;
    }
    function open() {
      if (started || !current()) return;
      started = true;
      body.replaceChildren(node('p','fa-note',tr('Dates refer to on-chain activity. The wallet application is not recorded.','Даты относятся к операциям в сети. Название приложения кошелька в блокчейне не записывается.')));
      if (evm) body.append(button('fa-check-all',tr('Check all networks','Проверить все сети'),() => { readLocal(); chains.forEach(request); }));
      body.append(node('p','fa-archive-error fa-note'));
      chains.forEach(chain => body.append(networkPanel(chain)));
      readLocal();
    }
    host.ontoggle = () => {
      if (!current()) return;
      cache.firstActivityOpen = host.open; saveState();
      if (host.open) { if (started) readLocal(); else open(); }
    };
    if (host.open) open();
  }
  return {mount,closeInspector,returnToRow:graphReturn,backLabel};
})();
