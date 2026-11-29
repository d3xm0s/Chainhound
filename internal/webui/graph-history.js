// The archive reads bounded pages. Events and the cursor that follows them commit together.
const fullHistory = (() => {
  'use strict';
  const networks = ['ethereum', 'bsc', 'polygon', 'arbitrum', 'optimism', 'base'];
  const pageSize = 20;
  let dbPromise, renderProgress, session = null;
  const sessions = new Map();
  const runningKey = 'chainhound_history_running_v1';
  let inFlight = 0;
  const queue = [];
  // All open archives share the same two upstream request slots.
  async function fetchPage(params, signal) {
    if (inFlight === 2) await new Promise(resolve => queue.push(resolve));
    else inFlight++;
    try {
      const response = await fetch('/api/history?' + params, {signal, cache:'no-store'});
      if (response.status === 401) return {response, data:null};
      if (!response.ok) return {response, data:await response.json().catch(() => null)};
      return {response, data:await response.json()};
    } finally {
      if (queue.length) queue.shift()(); else inFlight--;
    }
  }
  function persistRunning() {
    if (window.ChainhoundRail?.signedOut) return;
    try {
      const active = [...sessions.values()].filter(s => s.run).map(s => [s.address, s.scope]);
      sessionStorage.setItem(runningKey, JSON.stringify(active));
    } catch (_) {}
  }
  async function restoreRunning() {
    let saved;
    try { saved = JSON.parse(sessionStorage.getItem(runningKey) || '[]'); } catch (_) { return; }
    if (!Array.isArray(saved)) return;
    for (const item of saved) {
      if (!Array.isArray(item)) continue;
      const [address, scope] = item;
      if (!/^0x[0-9a-f]{40}$/.test(address) || (scope !== '' && !networks.includes(scope))) continue;
      const s = getSession(address, scope);
      await s.ready;
      if (s.job && !s.job.tasks.every(task => task.complete)) start(s);
    }
  }
  const copy = (en, ru) => lang === 'ru' ? ru : en;
  const feedName = feed => ({
    native: copy('Native transfers', 'Нативные переводы'),
    erc20: 'ERC-20',
    internal: copy('Internal ETH', 'Внутренние ETH')
  })[feed];
  const request = req => new Promise((resolve, reject) => {
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
  function database() {
    if (window.ChainhoundRail?.signedOut) return Promise.reject(new Error('Signed out'));
    if (!dbPromise) {
      const req = indexedDB.open('chainhound-evm-history-v1', 1);
      req.onupgradeneeded = () => {
        req.result.createObjectStore('jobs', {keyPath: 'id'});
        const rows = req.result.createObjectStore('rows', {keyPath: ['job', 'chain', 'tx_id', 'event_id']});
        rows.createIndex('timeline', ['job', 'timestamp']);
      };
      dbPromise = request(req).then(db => {
        db.onversionchange = () => { db.close(); dbPromise = null; };
        if (window.ChainhoundRail?.signedOut) { db.close(); throw new Error('Signed out'); }
        return db;
      }).catch(error => { dbPromise = null; throw error; });
    }
    return dbPromise;
  }
  async function access(stores, mode, fn) {
    const tx = (await database()).transaction(stores, mode);
    const ended = new Promise((resolve, reject) => {
      tx.oncomplete = resolve;
      tx.onabort = () => reject(tx.error || new Error(copy('Storage write interrupted', 'Запись в хранилище прервана')));
    });
    try {
      const value = await fn(tx);
      await ended;
      return value;
    } catch (error) {
      try { tx.abort(); } catch (_) {}
      await ended.catch(() => {});
      throw error;
    }
  }
  const timeRange = id => IDBKeyRange.bound([id, 0], [id, Number.MAX_SAFE_INTEGER]);
  function initialJob(address, scope) {
    const tasks = [];
    for (const network of scope ? [scope] : networks) {
      for (const feed of network === 'ethereum' ? ['native', 'erc20', 'internal'] : ['native', 'erc20']) {
        tasks.push({network, feed, cursor: '', complete: false, pages: 0, rowsRead: 0});
      }
    }
    return {id: address + '/' + scope, address, scope, generation: Array.from(crypto.getRandomValues(new Uint32Array(4))).join('-'), tasks, total: 0, updated: 0};
  }
  function loadJob(address, scope, reset = false) {
    return access(['jobs','rows'], 'readwrite', async tx => {
      const jobs = tx.objectStore('jobs');
      const fresh = initialJob(address, scope);
      const old = await request(jobs.get(fresh.id));
      if (old && !reset) return old;
      if (old) tx.objectStore('rows').delete(IDBKeyRange.bound([fresh.id], [fresh.id, []]));
      jobs.put(fresh);
      return fresh;
    });
  }
  function savePage(job, index, before, data, error) {
    return access(['jobs','rows'], 'readwrite', async tx => {
      const jobs = tx.objectStore('jobs'), rows = tx.objectStore('rows');
      const current = await request(jobs.get(job.id));
      if (!current || current.generation !== job.generation) throw new Error(copy('Archive refreshed in another tab', 'История обновлена в другой вкладке'));
      const task = current.tasks[index];
      if (task.complete || task.cursor !== before) return current;
      if (!error) {
        for (const row of data.transfers) {
          if (row.chain !== task.network || !row.tx_id || !row.event_id ||
              (row.from?.toLowerCase() !== current.address && row.to?.toLowerCase() !== current.address)) {
            throw new Error(copy('Unexpected transfer in this page', 'Провайдер вернул несогласованные данные'));
          }
          rows.put({...row, timestamp: row.timestamp || 0, job: current.id});
        }
        task.complete = data.complete;
        task.pages++;
        task.rowsRead += data.rows_read || 0;
        current.total = await request(rows.index('timeline').count(timeRange(current.id)));
      }
      // A first-page error can still pin the snapshot. Later errors must keep the committed position.
      const firstSnapshot = !before && data?.address === current.address && data.network === task.network &&
        data.feed === task.feed && Number.isSafeInteger(data.head) && data.head > 0 &&
        (!task.head || task.head === data.head) && typeof data.next_cursor === 'string' && data.next_cursor !== '';
      if (!error || firstSnapshot) {
        task.cursor = data.next_cursor;
        if (data.head) task.head = data.head;
      }
      task.error = error || '';
      if (data?.provider) task.provider = data.provider;
      if (task.complete) delete task.oldest;
      else if (!error && data.oldest_block) task.oldest = data.oldest_block;
      current.updated = Date.now();
      jobs.put(current);
      return current;
    });
  }
  function listRows(id, start) {
    return access(['rows'], 'readonly', tx => new Promise((resolve, reject) => {
      const req = tx.objectStore('rows').index('timeline').openCursor(timeRange(id), 'prev');
      const result = [];
      req.onerror = () => reject(req.error);
      req.onsuccess = () => {
        const c = req.result;
        if (!c) { resolve(result); return; }
        if (start) { const skip = start; start = 0; c.advance(skip); return; }
        result.push(c.value);
        if (result.length === pageSize) { resolve(result); return; }
        c.continue();
      };
    }));
  }
  function pause(s) {
    if (s?.run) { s.run.abort(); s.run = null; s.busy = new Set(); s.retries = new Map(); persistRunning(); }
  }
  function navigation() {
    const box = document.getElementById('history-downloads');
    if (!box) return;
    const entries = [...sessions.values()].filter(s => s.started && s.job && !(visible(s) && !inspectedEdge) &&
      allNodes.some(n => n.id.toLowerCase() === s.address));
    const key = JSON.stringify([lang, ...entries.map(s => [s.job.id, s.job.tasks.filter(task => task.complete).length])]);
    if (box.dataset.key === key) return;
    box.dataset.key = key;
    box.replaceChildren();
    for (const s of entries) {
      const done = s.job.tasks.filter(task => task.complete).length;
      const button = document.createElement('button');
      button.type = 'button';
      button.textContent = [copy('Return to history', 'Вернуться к истории'), s.address, s.scope ? apiNetworkName(s.scope) : t('all_networks'), done + '/' + s.job.tasks.length].join(' · ');
      button.title = s.address;
      button.onclick = () => {
        const node = allNodes.find(n => n.id.toLowerCase() === s.address);
        if (!node) return;
        selected = node;
        currentNodeId = node.id;
        closeEdge();
        session = s;
        showTab('history');
        saveState();
      };
      box.append(button);
    }
    box.hidden = !box.childElementCount;
  }
  function visible(s) {
    return session === s && currentTab === 'history' && selected?.id?.toLowerCase() === s.address;
  }
  async function savedArchiveLinks(container, s) {
    const params = new URLSearchParams({address:s.address, network:s.scope});
    try {
      const response = await fetch('/api/history/snapshots?' + params, {cache:'no-store'});
      if (!response.ok) return;
      const heads = await response.json();
      if (!container.isConnected || !visible(s)) return;
      for (const [network, head] of Object.entries(heads)) {
        if (!networks.includes(network) || !Number.isSafeInteger(head) || head <= 0) continue;
        const link = document.createElement('a');
        link.href = '/history/snapshot?' + new URLSearchParams({address:s.address, network, head, order:'asc', lang});
        link.target = '_blank';
        link.rel = 'noopener';
        link.textContent = copy('Open saved history', 'Открыть сохранённую историю') + ' · ' + apiNetworkName(network) +
          ' · ' + copy('block ', 'блок ') + head;
        container.append(link);
      }
      container.hidden = !container.childElementCount;
    } catch (_) { /* Live history remains available when the local archive cannot be read. */ }
  }
  function panel(s) {
    if (!visible(s)) return;
    const viewKey = JSON.stringify([s.address, s.scope, lang]);
    if (nodeInfoEl.querySelector('[data-scope]')?.dataset.view === viewKey) return;
    nodeInfoEl.innerHTML = '<div class="addr"></div><div class="history-controls"><select data-scope></select><button type="button" data-work></button></div>' +
      '<div data-archives hidden></div><div class="hint" data-description></div><div class="history-status" role="status" aria-live="polite" aria-atomic="true" data-history-progress></div>' +
      '<small class="hint" data-reading></small><details class="history-stages"><summary></summary><ul></ul></details><div data-list></div><div class="history-controls" data-pager>' +
      '<button type="button" data-prev>◀</button><span></span><button type="button" data-next>▶</button></div>';
    const scope = nodeInfoEl.querySelector('[data-scope]');
    scope.dataset.view = viewKey;
    scope.setAttribute('aria-label', copy('History network', 'Сеть истории'));
    for (const key of ['', ...networks]) scope.add(new Option(key ? apiNetworkName(key) : t('all_networks'), key));
    scope.value = s.scope;
    savedArchiveLinks(nodeInfoEl.querySelector('[data-archives]'), s);
    scope.onchange = () => {
      try { localStorage.setItem('chainhound_history_scope/' + s.address, scope.value); } catch (_) {}
      activate(s.address, scope.value);
    };
    nodeInfoEl.querySelector('.addr').textContent = s.address;
    nodeInfoEl.querySelector('[data-description]').textContent = copy('Full native and ERC-20 transfer history, plus internal ETH on Ethereum. Progress is saved in this browser.',
      'Нативные переводы и ERC-20 с начала истории, а в Ethereum также внутренние ETH. Прогресс сохраняется в этом браузере.');
    nodeInfoEl.querySelector('.history-stages summary').textContent = copy('Progress by source', 'Этапы по источникам');
    const previous = nodeInfoEl.querySelector('[data-prev]'), next = nodeInfoEl.querySelector('[data-next]');
    previous.setAttribute('aria-label', copy('Previous page', 'Предыдущая страница'));
    next.setAttribute('aria-label', copy('Next page', 'Следующая страница'));
    previous.onclick = () => { if (s.page > 0) {s.page--; draw(s);} };
    next.onclick = () => { if ((s.page + 1) * pageSize < (s.job?.total || 0)) {s.page++; draw(s);} };
    nodeInfoEl.querySelector('[data-work]').onclick = async () => {
      if (s.run) { pause(s); draw(s); return; }
      try {
        if (!s.job || s.job.tasks.every(row => row.complete)) {
          s.job = await loadJob(s.address, s.scope, !!s.job);
          s.page = 0;
        }
        start(s);
      } catch (error) { s.error = error.message; draw(s); }
    };
  }
  const short = value => value.length > 19 ? value.slice(0, 10) + '…' + value.slice(-6) : value;
  async function draw(s) {
    navigation();
    if (!visible(s)) return;
    const job = s.job, button = nodeInfoEl.querySelector('[data-work]');
    if (!button) return;
    const status = nodeInfoEl.querySelector('[data-history-progress]');
    const tasks = job?.tasks || [], done = tasks.filter(row => row.complete).length;
    const failed = tasks.filter((row, i) => !row.complete && (s.run ? s.blocked.has(i) : row.error)).length;
    const pages = tasks.reduce((n, row) => n + row.pages, 0);
    button.disabled = !job && !s.error;
    const finished = tasks.length > 0 && done === tasks.length;
    button.textContent = s.run ? copy('Pause', 'Пауза') : finished ? copy('Refresh', 'Обновить') :
      pages || failed ? copy('Resume', 'Продолжить') : copy('Load full history', 'Загрузить всю историю');
    const label = s.error || (finished ? copy('History loaded', 'История загружена') :
      s.run ? copy('Loading history', 'Загружаем историю') : failed ? copy('Retry needed', 'Требуется повтор') :
      pages ? copy('Paused', 'Приостановлено') : job ? copy('Ready to load history', 'Готово к загрузке истории') :
      copy('Opening saved history', 'Открываем сохранённую историю'));
    const detail = [];
    if (job) {
      detail.push(copy('Pages saved ', 'Сохранено страниц ') + pages, copy('Transfers ', 'Переводов ') + job.total);
      if (!finished) detail.push(copy('Remaining page count unknown', 'Число оставшихся страниц неизвестно'));
      if (job.updated) detail.push(new Date(job.updated).toISOString().slice(0, 19).replace('T',' ') + ' UTC');
    }
    const model = {label, unit:copy('Sources', 'Источники'), detail:detail.join(' · '),
      completed:done, total:job ? tasks.length : null, failed,
      state:s.error ? 'error' : finished ? 'complete' : s.run ? 'active' : failed ? 'partial' : pages ? 'paused' : 'idle'};
    const progressKey = JSON.stringify(model);
    if (status.dataset.key !== progressKey) {
      status.dataset.key = progressKey;
      if (renderProgress) status.innerHTML = renderProgress(model);
      else status.textContent = [model.label, model.detail].filter(Boolean).join(' · ');
    }
    const activeFeeds = s.run ? [...s.busy].map(i => apiNetworkName(tasks[i].network) + ' / ' + feedName(tasks[i].feed)) : [];
    const waiting = s.run ? [...s.retries.keys()].filter(i => !s.busy.has(i)) : [];
    const retryText = waiting.length ? copy('Waiting to retry ', 'Повторим запросы: ') +
      waiting.map(i => apiNetworkName(tasks[i].network) + ' / ' + feedName(tasks[i].feed)).join(', ') : '';
    nodeInfoEl.querySelector('[data-reading]').textContent = [activeFeeds.length ? copy('Reading ', 'Сейчас загружаются ') + activeFeeds.join(', ') : '', retryText].filter(Boolean).join(' · ');
    const list = nodeInfoEl.querySelector('.history-stages ul');
    list.replaceChildren();
    for (let i = 0; i < tasks.length; i++) {
      const row = tasks[i], li = document.createElement('li');
      const phase = row.complete ? copy('done', 'готово') : s.busy.has(i) ? copy('reading', 'загрузка') :
        s.run && s.retries.has(i) ? copy('waiting to retry', 'ожидает повтора') :
        (!s.run || s.blocked.has(i)) && row.error ? row.error : copy('waiting', 'ожидает');
      li.textContent = [apiNetworkName(row.network), feedName(row.feed), phase, row.provider,
        row.pages ? copy('pages ', 'страниц ') + row.pages : '', row.rowsRead ? copy('rows checked ', 'проверено записей ') + row.rowsRead : '',
        row.head ? copy('through block ', 'до блока ') + row.head : '',
        row.complete ? copy('start of history reached', 'достигнуто начало истории') : row.oldest ? copy('read to block ', 'прочитано до блока ') + row.oldest : ''].filter(Boolean).join(' · ');
      list.append(li);
    }
    const max = Math.max(1, Math.ceil((job?.total || 0) / pageSize));
    const pager = nodeInfoEl.querySelector('[data-pager]');
    pager.hidden = !job?.total;
    pager.querySelector('span').textContent = (s.page + 1) + ' / ' + max;
    pager.querySelector('[data-prev]').disabled = s.page <= 0;
    pager.querySelector('[data-next]').disabled = s.page + 1 >= max;
    const target = nodeInfoEl.querySelector('[data-list]');
    const listKey = JSON.stringify([job?.generation, job?.total, s.page, lang, !!connection]);
    if (target.dataset.listKey === listKey) return;
    target.dataset.listKey = listKey;
    const render = ++s.render;
    if (!job?.total) { target.textContent = ''; return; }
    try {
      const rows = await listRows(job.id, s.page * pageSize);
      if (!visible(s) || s.render !== render) return;
      target.replaceChildren();
      for (const row of rows) {
        const item = document.createElement('div'), description = document.createElement('small');
        item.className = 'history-row';
        const out = row.from.toLowerCase() === s.address;
        const direction = out ? copy('OUT', 'Исх.') : copy('IN', 'Вх.');
        item.textContent = direction + ' · ' + (row.amount_exact || String(row.amount)) + ' ' + row.asset + ' · ' + apiNetworkName(row.chain);
        const stamp = row.timestamp ? new Date(row.timestamp * 1000).toISOString().slice(0,19).replace('T',' ') + ' UTC' : '';
        for (const [label, address] of [[t('flow_from'), row.from], [t('flow_to'), row.to]]) {
          const party = document.createElement('small');
          party.className = 'history-address';
          party.textContent = label + ' · ' + address;
          item.append(party);
        }
        description.textContent = stamp ? stamp + ' · ' : '';
        const link = document.createElement('a');
        const url = txExplorerURL(row.chain, row.tx_id);
        link.textContent = short(row.tx_id); link.title = row.tx_id;
        if (url) { link.href = url; link.rel = 'noopener noreferrer'; link.target = '_blank'; }
        description.append(link);
        if (!connection) {
          const graph = document.createElement('button');
          graph.type = 'button'; graph.textContent = copy('Show on graph', 'На граф');
          graph.onclick = () => showHistoryTransfer(row);
          description.append(graph);
        }
        item.append(description); target.append(item);
      }
    } catch (error) { if (visible(s) && s.render === render) target.textContent = error.message; }
  }
  async function start(s) {
    if (s.run || !s.job) return;
    const controller = new AbortController();
    s.run = controller; s.started = true; s.error = ''; persistRunning();
    const busy = new Set(), blocked = new Set();
    s.busy = busy;
    s.blocked = blocked;
    const retries = new Map();
    s.retries = retries;
    let turn = 0;
    function pick() {
      const tasks = s.job.tasks;
      for (let n = 0; n < tasks.length; n++) {
        const i = turn++ % tasks.length;
        if (!tasks[i].complete && !busy.has(i) && !blocked.has(i) && (retries.get(i)?.at || 0) <= Date.now()) return i;
      }
      return -1;
    }
    async function worker() {
      while (!controller.signal.aborted) {
        const i = pick();
        if (i < 0) {
          const pending = [...retries.entries()].filter(([key]) => !busy.has(key) && !blocked.has(key));
          if (!pending.length) return;
          const delay = Math.max(0, Math.min(...pending.map(([,r]) => r.at)) - Date.now());
          await new Promise(resolve => {
            function wake() { clearTimeout(timer); controller.signal.removeEventListener('abort', wake); resolve(); }
            const timer = setTimeout(wake, delay);
            controller.signal.addEventListener('abort', wake, {once:true});
          });
          continue;
        }
        busy.add(i);
        const row = s.job.tasks[i], before = row.cursor;
        draw(s);
        let data, error = '', retryable = true, timedOut = false;
        try {
          const params = new URLSearchParams({address:s.address, network:row.network, feed:row.feed});
          if (before) params.set('cursor', before);
          const page = await fetchPage(params, controller.signal);
          const response = page.response;
          timedOut = response.status === 408 || response.status === 504;
          retryable = timedOut || [429, 500, 502, 503, 529].includes(response.status);
          if (response.status === 401) throw new Error(copy('Sign in to continue', 'Войдите, чтобы продолжить'));
          data = page.data;
          if (!response.ok || data?.error) throw new Error(data?.error || 'HTTP ' + response.status);
          if (!Array.isArray(data.transfers) || data.address !== s.address || data.network !== row.network || data.feed !== row.feed ||
              (row.head && data.head !== row.head) || typeof data.complete !== 'boolean' || typeof data.next_cursor !== 'string' ||
              data.complete !== (data.next_cursor === '') || (!data.complete && data.next_cursor === before)) {
            data = null; throw new Error(copy('Invalid history page', 'Некорректная страница истории'));
          }
        } catch (e) {
          if (controller.signal.aborted) { busy.delete(i); return; }
          error = e.message;
          const delays = [2000, 6000, 14000, 30000, 60000];
          const n = retries.get(i)?.count || 0;
          if (retryable && (timedOut || n < delays.length)) {
            const count = Math.min(n + 1, delays.length);
            retries.set(i, {count, at:Date.now() + delays[count - 1]});
          }
          else { blocked.add(i); retries.delete(i); }
        }
        try {
          if (!controller.signal.aborted) {
            const stored = await savePage(s.job, i, before, data, error);
            if (s.run === controller) s.job = stored;
            if (!error) retries.delete(i);
          }
        } catch (e) {
          s.error = e.message; controller.abort();
        } finally { busy.delete(i); if (s.run === controller) draw(s); }
      }
    }
    await Promise.all([worker(),worker()]);
    if (s.run === controller) { s.run = null; persistRunning(); draw(s); }
  }
  function getSession(address, scope) {
    const key = address + '/' + scope;
    if (sessions.has(key)) return sessions.get(key);
    const s = {address, scope, job:null, page:0, render:0, run:null, busy:new Set(), retries:new Map(), error:'', started:false};
    sessions.set(key, s);
    s.ready = loadJob(address, scope).then(job => {
      s.job = job;
      s.started = job.tasks.some(task => task.pages || task.error);
    }, error => { s.error = error.message; });
    return s;
  }
  async function activate(address, scope) {
    session = getSession(address, scope);
    const s = session;
    panel(s); draw(s);
    await s.ready;
    draw(s);
  }
  function open(address, scope, options) {
    if (options?.progressHtml) renderProgress = options.progressHtml;
    if (!/^0x[0-9a-f]{40}$/i.test(address || '')) {
      nodeInfoEl.textContent = copy('Select an EVM address on the graph.', 'Выберите EVM-адрес на графе.');
      return;
    }
    address = address.toLowerCase();
    if (!session || session.address !== address) {
      let choice = networks.includes(scope) ? scope : '';
      try {
        const saved = localStorage.getItem('chainhound_history_scope/' + address);
        if (saved === '' || networks.includes(saved)) choice = saved;
      } catch (_) {}
      activate(address, choice);
      return;
    }
    panel(session); draw(session);
  }
  function fingerprintJobs(address) {
    const prefix = address.toLowerCase() + '/';
    return access(['jobs'], 'readonly', tx =>
      request(tx.objectStore('jobs').getAll(IDBKeyRange.bound(prefix, prefix + '\uffff'))));
  }
  const snapshotKey = job => JSON.stringify([job.id, job.generation, job.updated, job.total,
    job.tasks.map(task => [task.pages, task.complete, task.error])]);
  function archiveChanged() {
    return new Error(copy('The saved history changed. Recalculate the chart.', 'История обновилась. Пересчитайте диаграмму.'));
  }
  function forEachDatedTransaction(rows, id, visit) {
    return new Promise((resolve, reject) => {
      let lastChain, lastHash;
      const req = rows.openCursor(IDBKeyRange.bound([id], [id, []]));
      req.onerror = () => reject(req.error);
      req.onsuccess = () => {
        const cursor = req.result;
        if (!cursor) { resolve(); return; }
        const [, chain, hash] = cursor.key;
        const first = chain !== lastChain || hash !== lastHash;
        lastChain = chain; lastHash = hash;
        const timestamp = cursor.value.timestamp;
        visit(chain, hash, timestamp, first);
        // An event with a date fixes this transaction's UTC hour. Skip its remaining event keys.
        if (timestamp > 0) cursor.continue([id, chain, hash, []]);
        else cursor.continue();
      };
    });
  }
  let lastSummary, lastHour;
  async function fingerprintSummary(job) {
    const key = snapshotKey(job);
    if (lastSummary?.archive.key === key) return lastSummary;
    return access(['jobs', 'rows'], 'readonly', async tx => {
      const current = await request(tx.objectStore('jobs').get(job.id));
      if (!current || current.generation !== job.generation) throw archiveChanged();
      const summary = {hours: Array(24).fill(0), peak_hour_utc: null, dated_tx_count: 0, tx_count: 0,
        first: null, last: null, archive: {id: current.id, generation: current.generation, key: snapshotKey(current)}, job: current};
      await forEachDatedTransaction(tx.objectStore('rows'), current.id, (chain, hash, stamp, first) => {
        if (first) summary.tx_count++;
        if (!(stamp > 0)) return;
        summary.dated_tx_count++;
        summary.first = summary.first === null ? stamp : Math.min(summary.first, stamp);
        summary.last = summary.last === null ? stamp : Math.max(summary.last, stamp);
        summary.hours[new Date(stamp * 1000).getUTCHours()]++;
      });
      if (summary.dated_tx_count) summary.peak_hour_utc = summary.hours.indexOf(Math.max(...summary.hours));
      lastSummary = summary;
      return summary;
    });
  }
  async function fingerprintHour(archive, hour) {
    if (lastHour?.key === archive.key && lastHour.hour === hour) return lastHour.rows;
    return access(['jobs', 'rows'], 'readonly', async tx => {
      const current = await request(tx.objectStore('jobs').get(archive.id));
      if (!current || snapshotKey(current) !== archive.key) throw archiveChanged();
      const rows = [];
      await forEachDatedTransaction(tx.objectStore('rows'), archive.id, (chain, hash, stamp) => {
        if (stamp > 0 && new Date(stamp * 1000).getUTCHours() === hour) {
          rows.push({chain, tx_id: hash, timestamp: stamp, archive});
        }
      });
      lastHour = {key: archive.key, hour, rows};
      return rows;
    });
  }
  function fingerprintTransfers(archive, chain, hash) {
    return access(['jobs', 'rows'], 'readonly', async tx => {
      const current = await request(tx.objectStore('jobs').get(archive.id));
      if (!current || snapshotKey(current) !== archive.key) throw archiveChanged();
      const prefix = [archive.id, chain, hash];
      return request(tx.objectStore('rows').getAll(IDBKeyRange.bound(prefix, [...prefix, []])));
    });
  }
  // The public transfer feeds identify movements, not a transaction's signer.
  function localActivityNetwork(chain) {
    return {chain, incoming:null, source:null, first:null, last:null, feeds:[], undated:false, tied:false};
  }

  function observedTime(network, stamp) {
    if (!(stamp > 0)) return;
    network.first = network.first === null ? stamp : Math.min(network.first, stamp);
    network.last = network.last === null ? stamp : Math.max(network.last, stamp);
  }

  function movementIdentity(row) {
    return JSON.stringify([row.tx_id, row.event_id || [row.from, row.to, row.asset_id || row.asset, row.amount_exact || String(row.amount)]]);
  }

  function chooseIncoming(network, row, source, tied = false) {
    if (!row) return;
    if (!network.incoming || row.timestamp < network.incoming.timestamp) {
      network.incoming = row;
      network.source = source;
      network.tied = tied;
    } else if (row.timestamp === network.incoming.timestamp) {
      const existing = movementIdentity(network.incoming), candidate = movementIdentity(row);
      network.tied ||= tied || existing !== candidate;
      // A stable representative when the timestamp alone cannot order the movements.
      if (candidate < existing || (candidate === existing && source === 'archive')) {
        network.incoming = row;
        network.source = source;
      }
    }
  }

  function observeMovement(network, row, address, source) {
    const same = value => value === address || (/^0x[0-9a-f]{40}$/i.test(address) && value?.toLowerCase() === address.toLowerCase());
    if (!row.tx_id || (!same(row.from) && !same(row.to))) return;
    observedTime(network, row.timestamp);
    if (!same(row.to) || same(row.from)) return;
    // Compare exact decimal digits so that even a value rounded to zero by float64 counts.
    const positive = row.amount_exact ? /^\d+(?:\.\d+)?$/.test(row.amount_exact) && /[1-9]/.test(row.amount_exact) : row.amount > 0;
    if (!positive) return;
    if (!(row.timestamp > 0)) { network.undated = true; return; }
    const {job, ...transfer} = row;
    chooseIncoming(network, transfer, source);
  }

  function betterActivityFeed(next, old) {
    if (!old) return true;
    if (next.complete !== old.complete) return !!next.complete;
    if (next.complete) return (next.head || 0) > (old.head || 0);
    return (next.oldest || Infinity) < (old.oldest || Infinity) ||
      ((next.oldest || Infinity) === (old.oldest || Infinity) && next.pages > old.pages);
  }

  let activitySnapshot;
  async function activityFromArchives(address) {
    const prefix = address + '/';
    return access(['jobs','rows'], 'readonly', async tx => {
      const jobs = await request(tx.objectStore('jobs').getAll(IDBKeyRange.bound(prefix, prefix + '\uffff')));
      const active = jobs.filter(job => job.tasks.some(task => task.pages || task.complete || task.error));
      const key = JSON.stringify([address, active.map(snapshotKey)]);
      if (activitySnapshot?.key === key) return activitySnapshot.networks;
      const grouped = new Map();
      for (const job of active) {
        for (const task of job.tasks) {
          if (!grouped.has(task.network)) grouped.set(task.network, localActivityNetwork(task.network));
          const feeds = grouped.get(task.network).feeds;
          const index = feeds.findIndex(existing => existing.feed === task.feed);
          const {feed, complete, head, oldest, provider, error, pages} = task;
          if (betterActivityFeed(task, feeds[index])) {
            const best = {feed, complete, head, oldest, provider, error, pages};
            if (index < 0) feeds.push(best);
            else feeds[index] = best;
          }
        }
        // Bounded batches under one snapshot keep a large archive out of the JS heap.
        const rows = tx.objectStore('rows'), end = [job.id, []];
        let start = [job.id], exclusive = false;
        for (;;) {
          const batch = await request(rows.getAll(IDBKeyRange.bound(start, end, exclusive), 256));
          for (const row of batch) {
            const current = grouped.get(row.chain);
            if (current) observeMovement(current, row, address, 'archive');
          }
          if (batch.length < 256) break;
          const last = batch[batch.length - 1];
          start = [job.id, last.chain, last.tx_id, last.event_id];
          exclusive = true;
        }
      }
      activitySnapshot = {key, networks:[...grouped.values()]};
      return activitySnapshot.networks;
    });
  }

  async function firstActivity(address, fp) {
    const evm = /^0x[0-9a-f]{40}$/i.test(address);
    if (evm) address = address.toLowerCase();
    const grouped = new Map();
    function network(chain) {
      if (!grouped.has(chain)) grouped.set(chain, localActivityNetwork(chain));
      return grouped.get(chain);
    }
    if (evm) networks.forEach(network);
    else if (fp?.chain) network(fp.chain);
    const sampleUndated = !!fp && fp.dated_tx_count < fp.tx_count;
    if (sampleUndated && !evm && fp.chain) network(fp.chain).undated = true;
    for (const tx of fp?.dated_transactions || []) {
      if (!tx.chain) continue;
      const current = network(tx.chain);
      for (const row of tx.transfers || []) observeMovement(current, row, address, 'sample');
    }
    let archiveError = '';
    if (evm) {
      try {
        for (const archive of await activityFromArchives(address)) {
          const current = network(archive.chain);
          current.feeds = archive.feeds;
          current.undated ||= archive.undated;
          observedTime(current, archive.first);
          observedTime(current, archive.last);
          chooseIncoming(current, archive.incoming, 'archive', archive.tied);
        }
      } catch (error) {
        archiveError = error.message || String(error);
      }
    }
    return {networks:[...grouped.values()], sampleUndated, archiveError};
  }

  function fingerprintSourceHtml(unavailable) {
    return '<div class="fp-source' + (unavailable ? ' fp-source-unavailable' : '') + '"><div class="fp-source-dates"></div><div class="fp-source-count"></div>' +
      '<details class="fp-source-coverage"><summary></summary><ul></ul></details>' +
      '<div class="fp-source-controls" hidden><select class="fp-source-select" aria-label="' +
      copy('Chart data source', 'Источник диаграммы') + '"></select><button type="button" class="fp-source-refresh" hidden>' +
      copy('Recalculate', 'Пересчитать') + '</button></div><div class="fp-source-status" role="status"></div>' +
      (unavailable ? '<button type="button" class="fp-source-request">' + copy('Load quick sample', 'Загрузить быструю выборку') + '</button>' : '') + '</div>';
  }
  function sourceFacts(box, fp) {
    const available = !!fp && !fp.error;
    box.classList.toggle('fp-source-unavailable', !available);
    box.querySelector('.fp-source-coverage').hidden = !available;
    if (!available) {
      box.querySelector('.fp-source-count').textContent = '';
      box.querySelector('.fp-source-dates').textContent = fp?.error ? t('request_failed', fp.error) :
        copy('Quick sample has not been loaded.', 'Быстрая выборка ещё не загружена.');
      return;
    }
    const job = fp.job;
    let first = fp.first, last = fp.last;
    if (!job) {
      for (const row of fp.dated_transactions) {
        first = first == null ? row.timestamp : Math.min(first, row.timestamp);
        last = last == null ? row.timestamp : Math.max(last, row.timestamp);
      }
    }
    const format = stamp => new Date(stamp * 1000).toISOString().slice(0, 16).replace('T', ' ');
    box.querySelector('.fp-source-dates').textContent = first == null ? copy('No dated activity', 'Нет операций с датой') :
      (first === last ? format(first) : format(first) + ' - ' + format(last)) + ' UTC';
    box.querySelector('.fp-source-count').textContent = copy('Dated transactions', 'Транзакций с датой') + ' · ' +
      fp.dated_tx_count + ' / ' + fp.tx_count;
    const summary = box.querySelector('.fp-source-coverage summary'), list = box.querySelector('.fp-source-coverage ul');
    list.replaceChildren();
    function add(text) { const li = document.createElement('li'); li.textContent = text; list.append(li); }
    if (job) {
      const done = job.tasks.filter(task => task.complete).length;
      summary.textContent = (done === job.tasks.length ? copy('Archive sources complete', 'Источники архива прочитаны') :
        copy('Partial archive', 'Архив загружен частично')) + ' · ' + done + '/' + job.tasks.length;
      summary.className = done === job.tasks.length ? 'fp-source-ok' : 'fp-source-partial';
      for (const task of job.tasks) {
        add([apiNetworkName(task.network), feedName(task.feed), task.complete ? copy('complete', 'готово') :
          task.error || copy('incomplete', 'не завершено'), task.head && ('#' + task.head)].filter(Boolean).join(' · '));
      }
    } else {
      const coverage = fp.coverage;
      const {limits, samples, unresolved, incomplete} = coverageStatus(coverage);
      const known = coverage?.attempted > 0;
      summary.className = incomplete ? 'fp-source-partial' : '';
      summary.textContent = !known ? copy('Source coverage unavailable', 'Данные о покрытии недоступны') :
        incomplete ? copy('Sample has gaps', 'В выборке есть пропуски') : copy('Sample coverage', 'Охват выборки');
      add(copy('Quick sample requests up to 100 transfers.', 'Лимит запроса быстрой выборки - 100 переводов.'));
      const describe = (row, line) => [apiNetworkName(row.chain), row.source, line].filter(Boolean).join(' · ');
      for (const line of new Set([...limits, ...samples].map(row => describe(row, apiLimitText(row))).concat(
        unresolved.map(row => describe(row, row.error)), (coverage?.sources || []).map(row => [apiNetworkName(row.chain), row.provider,
          row.succeeded + '/' + (row.succeeded + row.failed)].join(' · '))))) add(line);
    }
  }
  async function bindFingerprintSource(chart, cache, selectSource) {
    const box = chart.previousElementSibling, quick = cache.fingerprint;
    const selector = box.querySelector('.fp-source-select'), refresh = box.querySelector('.fp-source-refresh');
    const status = box.querySelector('.fp-source-status'), controls = box.querySelector('.fp-source-controls');
    const address = chart.dataset.address;
    sourceFacts(box, quick);
    const request = box.querySelector('.fp-source-request');
    if (request) request.onclick = async () => {
      request.disabled = true;
      try { await fetchFingerprint(address); } finally { request.disabled = false; }
    };
    if (!/^0x[0-9a-f]{40}$/i.test(address)) return;
    let turn = 0, jobs = [];
    async function switchSource(id) {
      const ticket = ++turn;
      status.textContent = ''; refresh.hidden = !id;
      if (!id) {
        delete cache.fingerprintArchiveId;
        sourceFacts(box, quick); selectSource(quick); saveState(); return;
      }
      status.textContent = copy('Reading saved transactions…', 'Читаем сохранённые транзакции…');
      try {
        const job = jobs.find(candidate => candidate.id === id);
        const fp = await fingerprintSummary(job);
        if (!chart.isConnected || ticket !== turn) return;
        status.textContent = ''; cache.fingerprintArchiveId = id; selector.value = id;
        sourceFacts(box, fp); selectSource(fp); saveState();
      } catch (error) {
        if (!chart.isConnected || ticket !== turn) return;
        selector.value = cache.fingerprintArchiveId || '';
        refresh.hidden = !selector.value;
        status.textContent = error.message;
      }
    }
    async function loadJobs(recalculate) {
      const ticket = ++turn;
      try {
        jobs = (await fingerprintJobs(address)).filter(job => job.tasks.some(task => task.pages || task.error || task.complete));
        if (!chart.isConnected || ticket !== turn) return;
        if (!jobs.length && !cache.fingerprintArchiveId) return;
        controls.hidden = false;
        const quickOption = new Option(copy('Quick sample', 'Быстрая выборка'), '');
        quickOption.disabled = !quick || !!quick.error;
        selector.replaceChildren(quickOption);
        for (const job of jobs) selector.add(new Option(copy('History', 'История') + ' · ' +
          (job.scope ? apiNetworkName(job.scope) : t('all_networks')), job.id));
        selector.value = jobs.some(job => job.id === cache.fingerprintArchiveId) ? cache.fingerprintArchiveId :
          (quickOption.disabled && jobs.length ? jobs[0].id : '');
        if (selector.value || recalculate || cache.fingerprintArchiveId) await switchSource(selector.value);
      } catch (error) { if (chart.isConnected && ticket === turn) status.textContent = error.message; }
    }
    selector.onchange = () => switchSource(selector.value);
    refresh.onclick = () => loadJobs(true);
    await loadJobs(false);
  }
  return {firstActivity, open, navigation, restoreRunning, fingerprintHour, fingerprintTransfers, fingerprintSourceHtml, bindFingerprintSource};
})();
