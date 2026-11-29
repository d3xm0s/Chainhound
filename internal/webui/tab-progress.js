// The server owns the work plan. The browser only displays reported counts.
const analysisQueries = {info: '/api/scan', profile: '/api/profile', dossier: '/api/deanon',
  risk: '/api/risk', demix: '/api/demix', fingerprint: '/api/fingerprint', compare: '/api/fingerprint'};
const analysisErrors = new Map();
const analysisKey = (address, kind) => JSON.stringify([address, kind]);
const analysisField = kind => ({info: 'scan', compare: 'fpcmp'}[kind] || kind);
const workText = (en, ru) => lang === 'ru' ? ru : en;

function progressHtml({label, completed, total, failed = 0, unit, detail, state = 'active'}) {
  const known = Number.isSafeInteger(total) && total > 0 && Number.isSafeInteger(completed) &&
    completed >= 0 && Number.isSafeInteger(failed) && failed >= 0 && completed + failed <= total;
  const count = completed + failed;
  const statuses = {
    active: workText('In progress', 'В работе'), complete: workText('Ready', 'Готово'),
    partial: workText('Partial result', 'Есть пропуски'), paused: workText('Paused', 'Пауза'),
    error: workText('Interrupted', 'Прервано'), idle: workText('Ready to start', 'Можно начать')
  };
  const status = statuses[state] || statuses.active;
  const percent = known && !['error', 'partial'].includes(state) ? Math.floor(100 * count / total) + '%' : '';
  let html = '<section class="work-card" data-state="' + escapeHTML(state) + '"><div class="work-head"><strong>' +
    escapeHTML(label) + '</strong><span class="work-value">' + escapeHTML(percent || status) + '</span></div>';
  if (known) {
    html += '<progress aria-label="' + escapeHTML(label) + '" max="' + total + '" value="' + count + '"></progress>' +
      '<div class="work-counts"><span>' + escapeHTML(unit || workText('Processed', 'Обработано')) + ' ' + count + '/' + total +
      '</span><span>' + workText('Remaining', 'Осталось') + ' ' + (total - count) + '</span></div>';
  }
  if (!known && state === 'active') html += '<progress aria-label="' + escapeHTML(label) + '"></progress>';
  const notes = [percent && state !== 'active' && state !== 'idle' && status, failed > 0 && workText('Succeeded', 'Успешно') + ' ' + completed, failed > 0 && workText('Failed', 'С ошибкой') + ' ' + failed, detail].filter(Boolean);
  if (notes.length) html += '<div class="work-detail">' + escapeHTML(notes.join(' · ')) + '</div>';
  return html + '</section>';
}

function stageName(stage) {
  const stages = {
    balance: ['Balances', 'Балансы'], transfers: ['Transfer history', 'История переводов'],
    internal: ['Internal ETH transfers', 'Внутренние переводы ETH'], analysis: ['Activity analysis', 'Анализ активности'],
    ens: ['ENS lookup', 'Проверка ENS'], flows: ['Sources and destinations', 'Отправители и получатели'],
    funding: ['Funding history', 'История пополнений'], pivots: ['Public references', 'Публичные источники'],
    fingerprint: ['Activity fingerprint', 'Поведенческий отпечаток'], compare: ['Wallet comparison', 'Сравнение кошельков'],
    labels: ['Local attribution', 'Проверка локальной метки'], reading: ['Checking address history', 'Читаем историю адреса'],
    settled: ['Address history checked', 'Проверена история адреса'],
    attribution: ['Checking labels for the next hop', 'Проверяем метки следующего уровня']
  };
  return stages[stage] ? workText(...stages[stage]) : '';
}

function partialReport(report) {
  return !!report && (!!report.error || report.complete === false || report.level === 'INCOMPLETE' ||
    report.verdict === 'INCOMPLETE' || !!report.warnings?.length || coverageStatus(report.coverage).incomplete ||
    report.not_followed?.some(row => ['read-timeout', 'time-budget'].includes(row.reason)));
}

function workDetail(kind, p) {
  if (!p) return '';
  const parts = [];
  if (kind === 'demix') {
    if (p.stage) parts.push(t('demix_stage_' + p.stage));
    if (p.pages > 0) parts.push(t('demix_pages', p.pages));
    if (p.stage === 'candidates' && p.total_withdrawals > 0) {
      const settled = (p.completed_withdrawals || 0) + (p.failed_withdrawals || 0);
      parts.push(workText('Withdrawals checked', 'Выводы проверены') + ' ' + settled + '/' + p.total_withdrawals);
    }
  } else {
    parts.push(stageName(p.stage));
    if (Number.isInteger(p.hop) && (p.stage === 'funding' || kind === 'risk' && !p.finished)) {
      parts.push(t('hop') + ' ' + p.hop);
    }
    if (p.network) parts.push(apiNetworkName(p.network));
    if (p.address && !p.finished) parts.push(p.address);
  }
  return parts.filter(Boolean).join(' · ');
}

function analysisCard(address, kind) {
  const cache = tabCache[address] || {};
  const profile = kind === 'profile';
  let current = kind;
  if (profile && cache.profile && !pendingAnalysis.has(analysisKey(address, 'profile')) &&
      !analysisErrors.has(analysisKey(address, 'profile'))) current = 'fingerprint';
  const key = analysisKey(address, current);
  const pending = pendingAnalysis.get(key), error = analysisErrors.get(key);
  const report = cache[analysisField(current)];
  if (!pending && !error && !report && !(profile && cache.profile)) return '';
  const p = pending?.progress || error?.progress || (!pending && cache.work?.[current]);
  const partial = partialReport(report) || (profile && partialReport(cache.profile)) ||
    (kind === 'compare' && (partialReport(report?.a) || partialReport(report?.b))) || p?.failed > 0 ||
    (p?.finished && p.completed + (p.failed || 0) < p.total);
  const awaitingFingerprint = profile && current === 'fingerprint' && !report && !error;
  const state = pending || awaitingFingerprint ? 'active' : error ? 'error' : partial ? 'partial' : 'complete';
  let unit = workText('Operations', 'Операции');
  let label = kind === 'compare' ? stageName('compare') : t('tab_' + kind);
  let detail = workDetail(current, p);
  let completed = p?.completed, failed = p?.failed, total = p?.total;
  if (kind === 'risk') unit = p?.stage === 'labels' ? workText('Labels', 'Метки') : workText('Discovered checks', 'Проверки в очереди');
  if (pending && p?.stage === 'attribution') total = undefined;
  if (kind === 'demix') unit = workText('Stages', 'Этапы');
  if (profile) {
    const summary = current === 'profile' ? p : cache.work?.profile;
    if (summary?.total > 0 && summary.followup_total > 0 && !(current === 'fingerprint' && report && !p)) {
      total = summary.total + (current === 'fingerprint' && p?.total > 0 ? p.total : summary.followup_total);
      completed = summary.completed + (current === 'fingerprint' ? p?.completed || 0 : 0);
      failed = 0;
    } else {
      total = 2;
      completed = Number(!!cache.profile && current !== 'profile') + Number(!!report && !pending && !error && current === 'fingerprint');
      failed = 0;
      unit = workText('Reports', 'Отчёты');
    }
    const title = current === 'profile' ? workText('Wallet summary', 'Сводка кошелька') : stageName('fingerprint');
    detail = pending || error ? [title, detail !== title && detail].filter(Boolean).join(' · ') : '';
  }
  if (error) detail = [detail, error.message].filter(Boolean).join(' · ');
  else if (pending && !p) detail = workText('Waiting for the first update', 'Ожидаем первый ответ');
  else if (!pending && !p && !profile) detail = workText('Saved report', 'Сохранённый отчёт');
  if (pending && kind === 'risk' && p?.stage !== 'labels' && !p?.finished) {
    detail = [detail, workText('New addresses can add checks', 'При обнаружении адресов очередь может вырасти')].filter(Boolean).join(' · ');
  }
  const card = progressHtml({label, completed, total, failed, unit, detail, state});
  if (!error && (state !== 'partial' || ['demix', 'compare'].includes(kind))) return card;
  const retryKind = !error && profile && partialReport(cache.profile) ? 'profile' : current;
  return card + '<button type="button" data-work-retry="' + retryKind + '">' + workText('Retry', 'Повторить') + '</button>';
}

function refreshTabProgress() {
  const slot = document.getElementById('tab-work');
  let html = '';
  if (selected && currentNodeId && currentTab !== 'history') {
    html = analysisCard(currentNodeId, currentTab);
    if (currentTab === 'profile') html += analysisCard(currentNodeId, 'compare');
  }
  if (slot.innerHTML !== html) slot.innerHTML = html;
  slot.hidden = !html;
}

document.addEventListener('click', event => {
  const button = event.target.closest('#tab-work [data-work-retry]');
  if (!button || !currentNodeId) return;
  const kind = button.dataset.workRetry;
  runTabRead(currentNodeId, kind, analysisErrors.get(analysisKey(currentNodeId, kind))?.other);
});

async function runTabRead(address, kind, other) {
  const key = analysisKey(address, kind), previous = pendingAnalysis.get(key);
  if (previous) {
    if (kind !== 'compare' || previous.other === other) return;
    previous.controller.abort();
  }
  const request = {controller: new AbortController(), other};
  const tab = ['fingerprint', 'compare'].includes(kind) ? 'profile' : kind;
  const visible = () => currentNodeId === address && currentTab === tab;
  pendingAnalysis.set(key, request);
  analysisErrors.delete(key);
  if (visible()) refreshTabProgress();
  try {
    const params = new URLSearchParams({address});
    if (kind === 'risk') params.set('depth', '2');
    if (kind === 'compare') params.set('compare', other);
    const data = await readAnalysisStream(analysisQueries[kind] + '?' + params, request.controller.signal, progress => {
      if (pendingAnalysis.get(key) !== request) return;
      request.progress = progress;
      if (visible()) refreshTabProgress();
    });
    if (pendingAnalysis.get(key) !== request) return;
    const report = kind === 'profile' && data.profile ? {...data.profile, error: data.error} : data;
    const cache = tabCache[address] ||= {};
    cache[analysisField(kind)] = report;
    (cache.work ||= {})[kind] = request.progress || null;
    saveState();
  } catch (e) {
    if (pendingAnalysis.get(key) === request) analysisErrors.set(key, {message: e.message, progress: request.progress, other});
  } finally {
    if (pendingAnalysis.get(key) === request) {
      pendingAnalysis.delete(key);
      if (visible()) showTab(tab);
    }
  }
}
