const canvas = document.getElementById('graph');
const ctx = canvas.getContext('2d');
const statusEl = document.getElementById('status');
const findingsEl = document.getElementById('findings');
const nodeInfoEl = document.getElementById('node-info');
const coverageEl = document.getElementById('coverage');
const nodeTools = document.getElementById('node-tools');
const edgeCard = document.getElementById('edge-card');
const edgeSelect = document.getElementById('edge-select');
const explorerTemplates = JSON.parse(document.getElementById('tx-explorers').textContent);
let inspectedEdge = null, inspectedTransfer = null, fingerprintGraphOrigin = null;
const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)');
let nodes = [], edges = [], selected = null, view = { x: 0, y: 0, scale: 1 };
let unattributedCount = 0, legacyUnattributed = 0;
let graphRoot = '', allNodes = [], allEdges = [], allUnattributed = [], visibleUnattributed = [];
let graphFilters = {chain: '', asset: '', from: '', to: ''};
let tick = 0, loading = false;
let workspaceVersion = 0, traceRequest = null, traceCoverage = null;
// tab state - every node keeps its own cached data across tab switches
let connection = null;
const connectionForm = document.getElementById('connection-form');
const pathSelect = document.getElementById('connection-path');
let currentTab = 'info', currentNodeId = null;
const tabCache = {};
const analysisCacheVersion = 5;
const pendingAnalysis = new Map();

const COLORS = {
  default: '#c8c8d0', mixer: '#ff8c1a', sanctioned: '#ff2e2e',
  exploit: '#ff2e2e', exchange: '#35d0ff', service: '#9dff35'
};
// generation palette - each expansion wave gets its own color so growth stays readable
const GEN_COLORS = ['#c8c8d0', '#b48cff', '#4dd0a6', '#ffd32e', '#ff7ab8', '#6ea8ff', '#ff9f5a', '#7ef0e8'];
let genCounter = 0;

// i18n - interface strings in english and russian
const I18N = {
  en: {
    page_title: 'Chainhound - Investigation Dashboard', app_subtitle: 'investigation engine - d3xm0s',
    ethereum_mainnet: 'Ethereum Mainnet', export_csv: 'EXPORT CSV', trace_depth: 'Trace depth',
    addr_ph: 'Address - BTC · EVM · Solana · Tron · TON · XRP · LTC · DOGE · BCH',
    address: 'Wallet address',
    pair_title: 'Find a connection', pair_first: 'First address', pair_second: 'Second address', pair_max: 'Intermediaries',
    pair_direct: 'Direct only', pair_one: 'Up to 1', pair_two: 'Up to 2', pair_search: 'Find path',
    pair_exclude: 'Exclude common services', pair_include: 'Services included', pair_excluded: 'Excluded addresses',
    pair_range: 'Block range', pair_from_block: 'First block', pair_to_block: 'Last block', pair_latest: 'Latest finalized',
    pair_asset_scope: 'Same asset in both directions', pair_services_off: 'Common services excluded',
    pair_result: 'Connection search', pair_path: 'Path on graph', pair_details: 'Coverage and exclusions',
    pair_searching: 'Searching both directions…', pair_found: 'Path found', pair_none: 'No path found in the checked range',
    pair_partial: 'Insufficient data', pair_gaps: 'Data gaps', pair_complete: 'Indexed search complete in this range', pair_unfinished: 'Search partially complete',
    pair_blocks: 'Blocks', pair_checked: 'Addresses checked', pair_token: 'Token ID', pair_block: 'Block',
    pair_diff: 'Enter two different nonzero Ethereum addresses.', pair_bad_range: 'The last block precedes the first block.',
    pair_retry: 'Submit again to resume the search.',
    graph_filters: 'Graph filters', filter_network: 'Network', filter_asset: 'Asset',
    all_networks: 'All networks', all_assets: 'All assets', filter_from: 'From (UTC)', filter_to: 'Through (UTC)', filter_reset: 'Reset filters',
    filter_count: n => 'Transfers shown: ' + n, empty_filter: 'No transfers match these filters.',
    bad_period: 'The end date precedes the start date.',
    missing_times: n => 'Excluded without dated details: ' + n + '.',
    legacy_outputs: n => 'Older saved outputs without filter details: ' + n + '.',
    findings_scope: 'Findings from the full trace',
    trace_btn: 'TRACE',
    api_title: 'Graph data sources', api_details: 'Source details', api_unknown: 'Source status unavailable for this trace.',
    api_unnamed: 'Unnamed source', api_ok: 'Data received', api_all_ok: 'All queried sources responded.',
    api_rate_limited: 'Requests rate limited', api_timeout: 'Request timed out', api_server_error: 'Server error', api_overloaded: 'Provider overloaded',
    api_read_error: 'Read failed', api_partial: 'Some reads failed', api_checked: 'Checked', api_received: 'Last data received',
    api_recovered_ranges: 'Finalized blocks read by backup APIs', api_remaining: 'Some finalized blocks are still unread.', api_complete: 'Data received in full', api_sample_complete: 'Requested sample loaded in full', api_recovered_read: 'Recovered by backup API', api_uncertain: 'Data completeness could not be confirmed.',
    api_limits: 'Remaining gaps and limits', api_scope: 'Requested sample', api_latest_sample: n => 'Requested the latest ' + n + ' transfers.', api_count_missing: 'The native balance is available. The transaction count is unknown.', api_counts: (s, a) => s + '/' + a + ' successful reads',
    api_backup_for: p => 'fallback for ' + p,
    api_read_failures: 'Failed requests', api_missing_sources: 'Some reads have no source information.',
    api_unread_blocks: (a, b) => 'Could not read finalized blocks ' + a + '-' + b + '.',
    api_skipped_blocks: (a, b) => 'The read stopped before blocks ' + a + '-' + b + ' could be queried.',
    api_lookback: (a, b) => 'Queried finalized blocks ' + a + '-' + b + '. Earlier history is outside this search.',
    risk_stage: (hop, n) => 'Hop ' + hop + ' · Sources checked ' + n,
    api_eth_sample: n => 'Requested the latest ' + n + ' internal ETH transfers.',
    api_rpc_native_blocks: (n, a, b) => 'Read ' + n + ' blocks in ' + a + '-' + b + ' for successful direct native transfers.',
    api_rpc_token_blocks: (a, b, n, limit, tokens) => 'Blocks ' + a + '-' + b + ' · directions queried ' + n + '/2 · up to ' + limit + ' ERC-20 transfers · ' + tokens,
    findings: 'Findings',
    selected: 'Selected Node',
    entity_nodes: 'Nodes on graph', legend: 'Legend',
    click_node: 'Choose an address or a transfer line to inspect it.',
    inspect_flow: 'Inspect a transfer', flow_details: 'Transfer details', close_flow: 'Close',
    flow_network: 'Network', flow_from: 'From', flow_to: 'To', flow_asset: 'Asset ID', flow_total: 'Total',
    flow_events: 'Events', time_unknown: 'Time unavailable', tx_unknown: 'Transaction hash unavailable',
    internal_eth_transfer: 'Internal ETH transfer', direct_eth_transfer: 'Direct ETH transfer',
    legacy_events: 'This saved graph contains totals only. Trace the address again to load individual events.',
    lg_addr: 'address', lg_mixer: 'mixer', lg_sanct: 'sanctioned', lg_exch: 'exchange', lg_svc: 'service',
    lg_origin: 'Initial trace', lg_gen: n => 'Expansion ' + n,
    idle: 'Enter an address and hit TRACE',
    tracing: a => 'Loading transfers for ' + a + '…',
    input_only: 'Entered address. No confirmed transfers in the returned sample.',
    input_unverified: 'Entered address. Incomplete history, activity unknown.',
    balance_unknown: 'Unavailable',
    done: (n, e) => n + ' nodes - ' + e + ' flows - select a node for details',
    no_patterns: 'No automated patterns detected.',
    no_trace: 'No trace yet.',
    incomplete_trace: 'Some data could not be loaded. Findings reflect the available results.',
    limited_coverage: 'Findings reflect the available sample and its limits.',
    incomplete_risk: 'Incomplete coverage. Treat the available results as provisional.',
    incomplete_analysis: 'Some data could not be loaded. The results are partial.',
    coverage_summary: (succeeded, attempted, failed) => succeeded + '/' + attempted + ' lookups succeeded, ' + failed + ' failed.',
    request_failed: e => 'Request failed: ' + e,
    invalid_wallet: 'Check the wallet address, including its length, characters and capitalization.',
    previous_trace: addr => 'The graph still shows ' + addr + '.',
    pair_invalid: 'Check both Ethereum addresses and their capitalization.',
    copied: a => 'Copied ' + a,
    expanding: a => 'Expanding ' + a + '...',
    expanded: (n, e, a) => n + ' nodes - ' + e + ' flows - expanded ' + a,
    expand_failed: e => 'Expand failed: ' + e,
    canvas_head: 'canvas',
    fit: 'Fit graph', reset: 'Reset zoom',
    graph_controls: 'Graph controls', zoom_in: 'Zoom in', zoom_out: 'Zoom out', node_actions: 'Node actions',
    m_expand: 'Expand 1 hop', m_profile: 'Holder profile', m_deanon: 'Full dossier',
    m_root: 'Set as root', m_copy: 'Copy address', m_explorer: 'Open in explorer',
    ethereum_explorer: 'Open in Ethereum explorer', no_explorer: 'No explorer configured for this network', explorer: 'explorer',
    copied_failed: 'Could not copy the address',
    m_mark_red: 'Mark suspicious', m_mark_yellow: 'Mark for review', m_unmark: 'Clear mark',
    k_red: 'red flag', k_yellow: 'yellow flag', k_clear: 'unflag',
    marked: a => 'Marked ' + a + ' - flag ring visible on canvas',
    unmarked: a => 'Mark removed from ' + a,
    k_deeper: 'trace deeper', k_who: 'view profile', k_deanon: 'deanon',
    k_root: 'new trace', k_copy: 'ctrl+c', k_explorer: 'new tab',
    k_fit: 'recenter', k_reset: '100%',
    building_profile: 'building profile...',
    building_dossier: 'building full dossier...',
    profile_failed: e => 'Could not load the profile: ' + e,
    dossier_failed: e => 'Could not load the dossier: ' + e,
    entity: 'entity', age: 'time since first sampled activity', days: 'days', region: 'quiet window (UTC)', funder: 'observed funding source',
    balance: 'balance',
    attribution: 'attribution',
    txs: 'transactions',
    worth: 'USD estimate', worth_partial: 'partial USD estimate',
    connections: 'RELATED TRANSFERS',
    spam_token: 'spam token - imitates a known brand or uses bait text, a phishing or dusting asset',
    unknown_wallet: 'unknown wallet - no attribution yet',
    open_explorer: 'open in explorer',
    assessment: 'assessment',
    cls_collector: 'only incoming flows in this graph',
    cls_spender: 'only outgoing flows in this graph',
    cls_active: 'incoming and outgoing flows in this graph',
    cls_unknown: 'no attributed flows in this graph',
    unattributed_inbound: 'Inbound outputs with unknown sender',
    restored: (n, e) => n + ' nodes - ' + e + ' flows - restored from last session',
    touchpoints: 'TOUCHPOINTS', signals: 'IDENTITY SIGNALS',
    origin: 'MONEY ORIGIN', destination: 'MONEY DESTINATION',
    unassigned_origin: 'INBOUND WITHOUT ATTRIBUTION', unassigned_destination: 'OUTBOUND WITHOUT ATTRIBUTION',
    unknown_counterparty: 'counterparty undetermined',
    laundering: 'MIXER ACTIVITY', fundchain: 'FUNDING CHAIN',
    pivots: 'OSINT PIVOTS', chain: 'chain', depth: 'depth',
    pivots_hint: 'Links for checking public mentions of this address.',
    tab_info: 'INFO', tab_history: 'HISTORY', history_shown: network => 'Selected transfer on graph · ' + network, history_filter_adjusted: 'Graph filters updated', tab_profile: 'PROFILE', tab_dossier: 'DOSSIER', tab_risk: 'RISK', tab_demix: 'DEMIX',
    clear: 'CLEAR',
    hint_profile: 'Select a node to load its profile.',
    hint_dossier: 'Select a node to load its dossier.',
    hint_risk: 'Select a node to load its risk assessment.',
    hint_demix: 'Select an Ethereum address to inspect mixer flows.',
    demix_scope: 'Mixer analysis is available for Ethereum mainnet addresses.',
    m_risk: 'Risk score', m_demix: 'Demix analysis',
    k_risk: '0-100', k_demix: 'tornado',
    building_risk: 'measuring illicit exposure...',
    building_demix: 'Checking Tornado Cash activity',
    demix_stage_withdrawals: 'Reading withdrawals', demix_stage_deposits: 'Checking deposits',
    demix_stage_candidates: 'Comparing earlier deposits', demix_stage_pool: 'Reading the pool contract',
    demix_pages: n => 'Pages read: ' + n, demix_item: (i,n) => 'Withdrawal ' + i + ' of ' + n,
    demix_partial: 'Some reads could not be verified. The results below are partial.',
    demix_retry: 'Retry analysis', demix_diagnostics: 'Read details', demix_tx: 'Transaction receipt',
    demix_denomination: 'Deposit size', demix_balance: 'Pool balance', demix_deposit_count: 'Deposits recorded',
    demix_snapshot: 'Finalized block',
    demix_refresh: 'Refresh analysis', demix_ranked: (n,total) => 'Showing ' + n + ' of ' + total + ' observed senders',
    risk_failed: e => 'Could not assess risk: ' + e,
    demix_failed: e => 'Could not analyse mixer activity: ' + e,
    risk_score: 'risk score', sources_scanned: 'addresses checked',
    risk_local_label: 'Score based on the locally stored address label.', local_label: 'Local label',
    exposures: 'EXPOSURES', exposure_cats: 'EXPOSURE BY CATEGORY',
    risk_not_examined: 'SOURCES NOT EXAMINED', held_title: 'not followed',
    held_service: 'shared service, funds of many users mix here', held_timeout: 'history did not arrive in time',
    held_budget: 'not read within the time limit',
    anon_set: 'observed candidates', candidates: 'CANDIDATE DEPOSITORS',
    timing_weight: 'timing weight', incomplete_candidates: 'Candidate lookup incomplete',
    own_deposits: 'OWN MIXER DEPOSITS', withdrawals: 'MIXER WITHDRAWALS',
    no_mixer_flows: 'No Tornado Cash flows matched in the retrieved data.',
    fp_title: 'BEHAVIORAL FINGERPRINT', fp_hours: 'Transaction activity by UTC hour',
    fp_hour_count: (range, n) => range + ' · Sample transactions - ' + n,
    fp_hour_help: 'Select an hour to see its transactions. Use Enter on the keyboard.',
    fp_to_graph: 'Show on graph', fp_back_hour: 'Back to hour', fp_outside_path: 'Outside this path',
    fp_dir_in: 'IN', fp_dir_out: 'OUT', fp_dir_self: 'SELF', fp_more_rows: n => 'Show more (' + n + ')',
    fp_move_count: n => 'Movements (' + n + ')', fp_load_movements: 'View movements',
    fp_loading_moves: 'Loading movements...', fp_no_moves: 'No movement details available in this source.',
    fp_moves_retry: 'Could not read the archive. Close and reopen the row to retry.', fp_unknown_endpoint: 'Unknown',
    fp_occurrence: n => 'Occurrence ' + n + ' in this sample', fp_saved_move: 'Saved movement',
    fp_missing_saved: 'This movement is unavailable in the case.',
    fp_hour_list: (range, n) => 'Transactions for ' + range + ' (' + n + ')',
    fp_hour_empty: 'No transactions in the sample for this hour.',
    fp_compare_ph: 'compare with address...', fp_compare: 'COMPARE',
    fp_peak: 'peak hour', fp_peers: 'unique peers', fp_ratio: 'in/out ratio',
    fp_burst: 'max tx per day', fp_days_active: 'active days',
    fp_similarity: 'similarity',
    nothing_export: 'Nothing to export - run a trace first',
    exported: 'CSV exported',
    cleared: 'Workspace cleared',
    inbound: 'inbound', outbound: 'outbound',
    none_window: 'none in window',
    no_data: 'No public data found for this address in the fetched window. Try Open in explorer for the raw records.',
    hop1: '1 hop', hop2: '2 hops', hop3: '3 hops',
    hop: 'hop',
    loading: 'TRACING...'
  },
  ru: {
    page_title: 'Chainhound - Граф переводов', app_subtitle: 'граф переводов - d3xm0s',
    ethereum_mainnet: 'Основная сеть Ethereum', export_csv: 'ЭКСПОРТ CSV', trace_depth: 'Глубина трассировки',
    addr_ph: 'Адрес - BTC · EVM · Solana · Tron · TON · XRP · LTC · DOGE · BCH',
    address: 'Адрес кошелька',
    pair_title: 'Найти связь', pair_first: 'Первый адрес', pair_second: 'Второй адрес', pair_max: 'Посредники',
    pair_direct: 'Только напрямую', pair_one: 'До 1', pair_two: 'До 2', pair_search: 'Найти путь',
    pair_exclude: 'Исключить общие сервисы', pair_include: 'Сервисы включены', pair_excluded: 'Исключённые адреса',
    pair_range: 'Диапазон блоков', pair_from_block: 'Первый блок', pair_to_block: 'Последний блок', pair_latest: 'Финализированный',
    pair_asset_scope: 'Один актив, оба направления', pair_services_off: 'Общие сервисы исключены',
    pair_result: 'Связь между адресами', pair_path: 'Путь на графе', pair_details: 'Полнота и исключения',
    pair_searching: 'Проверяем оба направления…', pair_found: 'Путь найден', pair_none: 'Путь не найден в проверенном диапазоне',
    pair_partial: 'Недостаточно данных', pair_gaps: 'Пропуски данных', pair_complete: 'Индекс проверен в заданном диапазоне', pair_unfinished: 'Данные получены частично',
    pair_blocks: 'Блоки', pair_checked: 'Проверено адресов', pair_token: 'ID токена', pair_block: 'Блок',
    pair_diff: 'Введите два разных ненулевых адреса Ethereum.', pair_bad_range: 'Последний блок предшествует первому.',
    pair_retry: 'Запустите поиск повторно.',
    graph_filters: 'Фильтры графа', filter_network: 'Сеть', filter_asset: 'Актив',
    all_networks: 'Все сети', all_assets: 'Все активы', filter_from: 'С (UTC)', filter_to: 'По (UTC)', filter_reset: 'Сбросить фильтры',
    filter_count: n => 'Показано переводов: ' + n, empty_filter: 'Переводов по выбранным фильтрам нет.',
    bad_period: 'Конец периода раньше его начала.',
    missing_times: n => 'Исключено без данных о дате: ' + n + '.',
    legacy_outputs: n => 'Выходов из старой сессии без данных для фильтрации: ' + n + '.',
    findings_scope: 'Находки по полному графу',
    trace_btn: 'ПОСТРОИТЬ ГРАФ',
    api_title: 'Источники данных графа', api_details: 'Подробности по источникам', api_unknown: 'Статус источников для этой трассировки неизвестен.',
    api_unnamed: 'Источник без названия', api_ok: 'Данные получены', api_all_ok: 'Все опрошенные источники ответили.',
    api_rate_limited: 'Достигнут лимит запросов', api_timeout: 'Время ожидания истекло', api_server_error: 'Ошибка сервера', api_overloaded: 'Провайдер перегружен',
    api_read_error: 'Ошибка чтения', api_partial: 'Часть данных недоступна', api_checked: 'Проверено', api_received: 'Последнее получение данных',
    api_recovered_ranges: 'Финализированные блоки, проверенные резервным API', api_remaining: 'Остались непрочитанные финализированные блоки.', api_complete: 'Данные получены полностью', api_sample_complete: 'Запрошенная выборка загружена полностью', api_recovered_read: 'Данные получены через резервный API', api_uncertain: 'Полнота данных не подтверждена.',
    api_limits: 'Пробелы и ограничения', api_scope: 'Запрошенная выборка', api_latest_sample: n => 'Запрошены последние ' + n + ' переводов.', api_count_missing: 'Баланс получен. Число транзакций определить не удалось.', api_counts: (s, a) => 'Успешных запросов ' + s + '/' + a,
    api_backup_for: p => 'резерв для ' + p,
    api_read_failures: 'Запросы с ошибками', api_missing_sources: 'Для части запросов источник неизвестен.',
    api_unread_blocks: (a, b) => 'Не удалось прочитать финализированные блоки ' + a + '-' + b + '.',
    api_skipped_blocks: (a, b) => 'Чтение остановилось до запроса блоков ' + a + '-' + b + '.',
    api_lookback: (a, b) => 'Проверены финализированные блоки ' + a + '-' + b + '. Более ранние блоки за пределами поиска.',
    risk_stage: (hop, n) => 'Шаг ' + hop + ' · Проверено источников ' + n,
    api_eth_sample: n => 'Число запрошенных внутренних переводов ETH - ' + n + '.',
    api_rpc_native_blocks: (n, a, b) => 'Прочитано блоков для поиска успешных прямых переводов нативной монеты - ' + n + ' (' + a + '-' + b + ').',
    api_rpc_token_blocks: (a, b, n, limit, tokens) => 'Блоки ' + a + '-' + b + ' · проверено направлений ' + n + '/2 · до ' + limit + ' переводов ERC-20 · ' + tokens,
    findings: 'Находки',
    selected: 'Выбранный узел',
    entity_nodes: 'Узлы графа', legend: 'Легенда',
    click_node: 'Выберите адрес или линию перевода для просмотра.',
    inspect_flow: 'Выбрать перевод', flow_details: 'Карточка перевода', close_flow: 'Закрыть',
    flow_network: 'Сеть', flow_from: 'Откуда', flow_to: 'Куда', flow_asset: 'ID актива', flow_total: 'Всего',
    flow_events: 'События', time_unknown: 'Время неизвестно', tx_unknown: 'Хеш транзакции недоступен',
    internal_eth_transfer: 'Внутренний перевод ETH', direct_eth_transfer: 'Прямой перевод ETH',
    legacy_events: 'В сохранённом графе есть только итоговые суммы. Повторите поиск по адресу, чтобы загрузить события.',
    lg_addr: 'адрес', lg_mixer: 'миксер', lg_sanct: 'санкции', lg_exch: 'биржа', lg_svc: 'сервис',
    lg_origin: 'Исходная трассировка', lg_gen: n => 'Расширение ' + n,
    idle: 'Введите адрес, чтобы построить граф.',
    tracing: a => 'Загружаем переводы для ' + a + '…',
    input_only: 'Введённый адрес. В полученной выборке нет подтверждённых переводов.',
    input_unverified: 'Введённый адрес. История проверена не полностью, активность неизвестна.',
    balance_unknown: 'Нет данных',
    done: (n, e) => 'Узлов: ' + n + ' · Связей: ' + e + '. Выберите узел для просмотра.',
    no_patterns: 'В выборке не выявлено закономерностей.',
    no_trace: 'Граф ещё не построен.',
    incomplete_trace: 'Часть данных не загрузилась. Находки основаны на доступных результатах.',
    limited_coverage: 'Находки учитывают доступную выборку и её ограничения.',
    incomplete_risk: 'Данные неполные. Доступные результаты предварительные.',
    incomplete_analysis: 'Часть данных не загрузилась. Результаты неполные.',
    coverage_summary: (succeeded, attempted, failed) => 'Успешные запросы: ' + succeeded + '/' + attempted + ', ошибки: ' + failed + '.',
    request_failed: e => 'Запрос не удался: ' + e,
    invalid_wallet: 'Проверьте длину адреса кошелька, символы и регистр букв.',
    previous_trace: addr => 'На графе по-прежнему показан адрес ' + addr + '.',
    pair_invalid: 'Проверьте оба адреса Ethereum и регистр букв.',
    copied: a => 'Скопировано ' + a,
    expanding: a => 'Расширяем ' + a + '...',
    expanded: (n, e, a) => 'Раскрыт адрес ' + a + ' · Узлов: ' + n + ' · Связей: ' + e,
    expand_failed: e => 'Расширение не удалось: ' + e,
    canvas_head: 'область графа',
    fit: 'Вписать граф', reset: 'Сбросить масштаб',
    graph_controls: 'Управление графом', zoom_in: 'Приблизить', zoom_out: 'Отдалить', node_actions: 'Действия с узлом',
    m_expand: 'Расширить на 1 шаг', m_profile: 'Профиль держателя', m_deanon: 'Полное досье',
    m_root: 'Сделать корнем', m_copy: 'Копировать адрес', m_explorer: 'Открыть в обозревателе',
    ethereum_explorer: 'Открыть в обозревателе Ethereum', no_explorer: 'Для этой сети обозреватель не настроен', explorer: 'обозреватель',
    copied_failed: 'Не удалось скопировать адрес',
    m_mark_red: 'Пометить как подозрительный', m_mark_yellow: 'Отметить для проверки', m_unmark: 'Снять метку',
    k_red: 'красный флаг', k_yellow: 'жёлтый флаг', k_clear: 'убрать флаг',
    marked: a => 'Помечен ' + a + ' - метка видна на графе',
    unmarked: a => 'Метка снята с ' + a,
    k_deeper: 'ещё один шаг', k_who: 'профиль', k_deanon: 'атрибуция',
    k_root: 'новая трассировка', k_copy: 'ctrl+c', k_explorer: 'новая вкладка',
    k_fit: 'по центру', k_reset: '100%',
    building_profile: 'строим профиль...',
    building_dossier: 'строим полное досье...',
    profile_failed: e => 'Не удалось загрузить профиль: ' + e,
    dossier_failed: e => 'Не удалось загрузить досье: ' + e,
    entity: 'тип адреса', age: 'с первой операции в выборке', days: 'дней', region: 'тихое окно (UTC)', funder: 'наблюдаемый источник средств',
    balance: 'баланс',
    attribution: 'атрибуция',
    txs: 'транзакций',
    worth: 'оценка в USD', worth_partial: 'частичная оценка в USD',
    connections: 'СВЯЗАННЫЕ ПЕРЕВОДЫ',
    spam_token: 'спам-токен - имитация известного бренда или текст-приманка, фишинг и дастинг',
    unknown_wallet: 'неизвестный кошелёк - атрибуции пока нет',
    open_explorer: 'открыть в обозревателе',
    assessment: 'оценка',
    cls_collector: 'в графе только входящие потоки',
    cls_spender: 'в графе только исходящие потоки',
    cls_active: 'в графе входящие и исходящие потоки',
    cls_unknown: 'в графе нет потоков с известным отправителем',
    unattributed_inbound: 'Входящие UTXO без установленного отправителя',
    restored: (n, e) => 'Граф восстановлен. Узлов: ' + n + ' · Связей: ' + e,
    touchpoints: 'ТОЧКИ КАСАНИЯ', signals: 'СИГНАЛЫ ЛИЧНОСТИ',
    origin: 'ОТКУДА ДЕНЬГИ', destination: 'КУДА УШЛИ ДЕНЬГИ',
    unassigned_origin: 'ВХОДЯЩИЕ БЕЗ АТРИБУЦИИ', unassigned_destination: 'ИСХОДЯЩИЕ БЕЗ АТРИБУЦИИ',
    unknown_counterparty: 'контрагент не установлен',
    laundering: 'СВЯЗИ С МИКСЕРАМИ', fundchain: 'ЦЕПОЧКА ФИНАНСИРОВАНИЯ',
    pivots: 'ПОИСК ПО ОТКРЫТЫМ ИСТОЧНИКАМ', chain: 'сеть', depth: 'глубина',
    pivots_hint: 'Ссылки для поиска публичных упоминаний адреса.',
    tab_info: 'ИНФО', tab_history: 'ИСТОРИЯ', history_shown: network => 'Выбранный перевод на графе · ' + network, history_filter_adjusted: 'Фильтры графа обновлены', tab_profile: 'ПРОФИЛЬ', tab_dossier: 'ДОСЬЕ', tab_risk: 'РИСК', tab_demix: 'ДЕМИКС',
    clear: 'ОЧИСТИТЬ',
    hint_profile: 'Выберите узел, чтобы загрузить профиль.',
    hint_dossier: 'Выберите узел, чтобы загрузить досье.',
    hint_risk: 'Выберите узел, чтобы загрузить оценку риска.',
    hint_demix: 'Выберите адрес Ethereum, чтобы проверить потоки миксера.',
    demix_scope: 'Анализ миксера доступен для адресов основной сети Ethereum.',
    m_risk: 'Оценка риска', m_demix: 'Демиксинг',
    k_risk: '0-100', k_demix: 'tornado',
    building_risk: 'оцениваем связи с адресами риска…',
    building_demix: 'Проверяем операции Tornado Cash',
    demix_stage_withdrawals: 'Читаем выводы', demix_stage_deposits: 'Проверяем депозиты',
    demix_stage_candidates: 'Сопоставляем предшествующие депозиты', demix_stage_pool: 'Читаем контракт пула',
    demix_pages: n => 'Прочитано страниц: ' + n, demix_item: (i,n) => 'Вывод ' + i + ' из ' + n,
    demix_partial: 'Часть данных проверить не удалось. Ниже показан промежуточный результат.',
    demix_retry: 'Повторить проверку', demix_diagnostics: 'Подробности запросов', demix_tx: 'Квитанция транзакции',
    demix_denomination: 'Размер депозита', demix_balance: 'Баланс пула', demix_deposit_count: 'Число депозитов',
    demix_snapshot: 'Финализированный блок',
    demix_refresh: 'Обновить анализ', demix_ranked: (n,total) => 'Показаны отправители: ' + n + ' из ' + total,
    risk_failed: e => 'Не удалось оценить риск: ' + e,
    demix_failed: e => 'Не удалось проверить переводы миксера: ' + e,
    risk_score: 'оценка риска', sources_scanned: 'адресов проверено',
    risk_local_label: 'Оценка по локальной метке адреса.', local_label: 'Локальная метка',
    exposures: 'СВЯЗИ С АДРЕСАМИ РИСКА', exposure_cats: 'РИСК ПО КАТЕГОРИЯМ',
    risk_not_examined: 'ИСТОЧНИКИ БЕЗ ПРОВЕРКИ', held_title: 'дальше не шли',
    held_service: 'общий сервис, здесь смешиваются средства многих пользователей', held_timeout: 'история не пришла вовремя',
    held_budget: 'не хватило времени на чтение',
    anon_set: 'кандидатов в выборке', candidates: 'КАНДИДАТЫ-ДЕПОЗИТОРЫ',
    timing_weight: 'вес по времени', incomplete_candidates: 'Выборка кандидатов неполная',
    own_deposits: 'СОБСТВЕННЫЕ ДЕПОЗИТЫ В МИКСЕР', withdrawals: 'ВЫВОДЫ ИЗ МИКСЕРА',
    no_mixer_flows: 'В загруженной выборке совпадений с потоками Tornado Cash нет.',
    fp_title: 'ПОВЕДЕНЧЕСКИЙ ОТПЕЧАТОК', fp_hours: 'Активность по часам UTC',
    fp_hour_count: (range, n) => range + ' · Транзакций в выборке - ' + n,
    fp_hour_help: 'Нажмите на час, чтобы открыть транзакции. С клавиатуры - Enter.',
    fp_to_graph: 'На граф', fp_back_hour: 'К выбранному часу', fp_outside_path: 'Вне выбранного пути',
    fp_dir_in: 'Вх.', fp_dir_out: 'Исх.', fp_dir_self: 'Себе', fp_more_rows: n => 'Показать ещё (' + n + ')',
    fp_move_count: n => 'Переводы (' + n + ')', fp_load_movements: 'Показать переводы',
    fp_loading_moves: 'Читаем переводы...', fp_no_moves: 'В этом источнике нет подробностей перевода.',
    fp_moves_retry: 'Не удалось прочитать архив. Закройте и снова откройте строку.', fp_unknown_endpoint: 'Неизвестно',
    fp_occurrence: n => 'Совпадающий перевод №' + n + ' в выборке', fp_saved_move: 'Перевод из кейса',
    fp_missing_saved: 'Этот перевод недоступен в кейсе.',
    fp_hour_list: (range, n) => 'Транзакции за ' + range + ' (' + n + ')',
    fp_hour_empty: 'В выборке за этот час нет транзакций.',
    fp_compare_ph: 'сравнить с адресом...', fp_compare: 'СРАВНИТЬ',
    fp_peak: 'пиковый час', fp_peers: 'уникальных контрагентов', fp_ratio: 'вход/выход',
    fp_burst: 'макс. транзакций в день', fp_days_active: 'активных дней',
    fp_similarity: 'схожесть',
    nothing_export: 'Для экспорта сначала постройте граф.',
    exported: 'CSV экспортирован',
    cleared: 'Рабочее пространство очищено',
    inbound: 'вход', outbound: 'выход',
    none_window: 'нет в окне данных',
    no_data: 'В выборке нет данных по этому адресу. Исходные записи можно проверить в обозревателе.',
    hop1: '1 шаг', hop2: '2 шага', hop3: '3 шага',
    hop: 'шаг',
    loading: 'СТРОИМ ГРАФ…'
  }
};
let currentStatus = () => t('idle');
function showStatusMessage(render) {
  currentStatus = render;
  statusEl.textContent = render();
}
function showStatus(key, ...args) {
  showStatusMessage(() => t(key, ...args));
}
function showTraceStatus(key, ...args) {
  if (document.getElementById('filter-from').getAttribute('aria-invalid') === 'true') {
    showStatus('bad_period');
    return;
  }
  if (graphRoot && allNodes.length === 1 && !allEdges.length && !allUnattributed.length && !legacyUnattributed) {
    const incomplete = !traceCoverage?.succeeded || coverageStatus(traceCoverage).incomplete;
    showStatus(incomplete ? 'input_unverified' : 'input_only');
    return;
  }
  showFilteredStatus(key, nodes.length, edges.length, ...args);
}
function showFilteredStatus(key, ...args) {
  if (filtersActive()) showStatusMessage(() => document.getElementById('filter-summary').textContent);
  else showStatus(key, ...args);
}

let lang = 'en';
try { if (localStorage.getItem('ch_lang') === 'ru') lang = 'ru'; } catch (error) {}

const HTML_ENTITIES = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
function escapeHTML(value) {
  return String(value ?? '').replace(/[&<>"']/g, char => HTML_ENTITIES[char]);
}

function safeExternalURL(value) {
  try {
    const url = new URL(value);
    return url.protocol === 'https:' && !url.username && !url.password ? url.href : '';
  } catch (error) {
    return '';
  }
}

async function fetchJSON(url, options) {
  const response = await fetch(url, options);
  const data = await response.json();
  if (!response.ok) throw new Error(data?.error || 'HTTP ' + response.status);
  return data;
}

function t(k, ...a) {
  const v = I18N[lang][k];
  return typeof v === 'function' ? v(...a) : (v !== undefined ? v : k);
}
function applyLang() {
  document.documentElement.lang = lang;
  document.querySelectorAll('[data-i18n]').forEach(el => { el.textContent = t(el.dataset.i18n); });
  document.querySelectorAll('[data-i18n-ph]').forEach(el => { el.placeholder = t(el.dataset.i18nPh); });
  document.querySelectorAll('[data-i18n-label]').forEach(el => { el.setAttribute('aria-label', t(el.dataset.i18nLabel)); });
  document.getElementById('go').textContent = t('trace_btn');
  document.getElementById('lang-en').classList.toggle('on', lang === 'en');
  document.getElementById('lang-ru').classList.toggle('on', lang === 'ru');
  document.getElementById('lang-en').setAttribute('aria-pressed', String(lang === 'en'));
  document.getElementById('lang-ru').setAttribute('aria-pressed', String(lang === 'ru'));
  try { localStorage.setItem('ch_lang', lang); } catch (error) {}
  syncFilterControls();
  projectGraph();
  renderGenLegend();
  refreshEdgeInspector();
  renderFindings(lastFindings);
  renderCoverage();
  statusEl.textContent = currentStatus();
  showTab(currentTab);
  renderConnection();
}
document.getElementById('lang-en').onclick = () => { lang = 'en'; applyLang(); };
document.getElementById('lang-ru').onclick = () => { lang = 'ru'; applyLang(); };

function resize() {
  const wrap = document.getElementById('canvas-wrap');
  canvas.width = wrap.clientWidth * devicePixelRatio;
  canvas.height = wrap.clientHeight * devicePixelRatio;
  ctx.setTransform(devicePixelRatio, 0, 0, devicePixelRatio, 0, 0);
  draw();
}
addEventListener('resize', resize);
resize();

// render loop - only animates edge flow and the loader, layout stays static
function loop() {
  if (!reducedMotion.matches) tick++;
  draw();
  requestAnimationFrame(loop);
}
// persistence - the whole workspace survives a page refresh
const caseParams = new URLSearchParams(location.search);
const caseView = caseParams.has('movement') && caseParams.has('case');
const STATE_KEY = 'chainhound_state_v1';
let lastFindings = [];

function saveState() {
  if (caseView || window.ChainhoundRail?.signedOut) return;
  try {
    localStorage.setItem(STATE_KEY, JSON.stringify({
      nodes: allNodes, edges: allEdges, graphRoot, graphFilters, connection,
      unattributed: allUnattributed, legacyUnattributed,
      findings: lastFindings,
      coverage: traceCoverage,
      tabCacheVersion: analysisCacheVersion, tabCache,
      selectedId: selected ? selected.id : null,
      currentNodeId, currentTab, view, genCounter,
      addr: document.getElementById('addr').value,
      depth: document.getElementById('depth').value
    }));
  } catch (e) {}
}

function loadState() {
  try {
    const raw = localStorage.getItem(STATE_KEY);
    if (!raw) return;
    const s = JSON.parse(raw);
    if (s.connection?.query) {
      connection = s.connection;
      const query = connection.query;
      for (const field of ['from','to','from_block','to_block','max_intermediaries']) {
        connectionForm.elements.namedItem(field).value = query[field] ?? '';
      }
      document.getElementById('connection-services').checked = query.exclude_services === 'true';
      document.getElementById('connection-tools').open = true;
    }
    nodes = s.nodes || [];
    edges = s.edges || [];
    allNodes = nodes;
    allEdges = edges;
    const canonical = address => typeof address === 'string' && /^0x[0-9a-f]{40}$/i.test(address) ? address.toLowerCase() : address;
    graphRoot = canonical(s.graphRoot || nodes.find(node => node.depth === 0)?.id) || '';
    allUnattributed = s.unattributed || [];
    legacyUnattributed = s.legacyUnattributed || s.unattributedCount || 0;
    graphFilters = { ...graphFilters, ...(s.graphFilters || {}) };
    traceCoverage = s.coverage || null;
    // heal sessions saved with mixed-case evm ids - edges use lowercase keys
    for (const n of nodes) n.id = canonical(n.id);
    for (const edge of allEdges) {
      edge.from = canonical(edge.from); edge.to = canonical(edge.to);
      for (const row of edge.transfers || []) {
        row.from = canonical(row.from); row.to = canonical(row.to);
      }
    }
    for (const row of allUnattributed) row.to = canonical(row.to);
    if (s.tabCacheVersion === analysisCacheVersion) {
      for (const [key, value] of Object.entries(s.tabCache || {})) tabCache[canonical(key)] = value;
      for (const cached of Object.values(tabCache)) {
        if (!cached || typeof cached !== 'object') continue;
        if (cached.demix?.complete !== true) delete cached.demix;
        const dated = cached.fingerprint?.dated_transactions;
        if (cached.fingerprint && (!Array.isArray(dated) || dated.some(tx => !Array.isArray(tx.transfers)))) delete cached.fingerprint;
      }
    }
    currentNodeId = canonical(s.currentNodeId) || null;
    currentTab = s.currentTab || 'info';
    view = s.view || { x: 0, y: 0, scale: 1 };
    if (s.addr) document.getElementById('addr').value = s.addr;
    if (s.depth) document.getElementById('depth').value = s.depth;
    genCounter = s.genCounter || 0;
    // sessions saved before layered layout get layers computed on the fly
    if (nodes.some(n => n.lx === undefined)) {
      assignLayers();
      relayout();
      fitView();
    }
    if (s.selectedId) selected = nodes.find(n => n.id === canonical(s.selectedId)) || null;
    syncFilterControls();
    projectGraph();
    renderFindings(graphEntities.restoreFindings(s.findings || [], allNodes, allEdges, allUnattributed, graphRoot));
    renderCoverage();
    renderGenLegend();
    document.dispatchEvent(new Event('chainhound:graph-view'));
    if (allNodes.length) {
      showTraceStatus('restored');
      if (['profile', 'dossier', 'risk', 'demix'].includes(currentTab) && selected && !tabCache[selected.id]?.[currentTab]) showAnalysis(selected, currentTab);
      else showTab(currentTab);
    }
    renderConnection();
  } catch (e) {}
}

function dropState() {
  try { if (!caseView) localStorage.removeItem(STATE_KEY); } catch (error) {}
}

function coverageStatus(coverage, chain = '') {
  const scoped = items => (items || []).filter(entry => !chain || entry.chain === chain);
  const failures = scoped(coverage?.failures);
  const backfilled = scoped(coverage?.backfilled);
  const entries = scoped(coverage?.limits);
  const oldSample = entry => entry.source === 'internal-transactions' && /^Only the latest \d+ internal ETH transfers were requested\.?$/.test(entry.detail);
  const samples = [...scoped(coverage?.samples), ...entries.filter(oldSample)];
  const limits = remainingReadLimits(entries.filter(entry => !oldSample(entry)), backfilled);
  const unresolved = failures.filter(failure => {
    if (typeof failure.recovered === 'boolean') return !failure.recovered;
    // Old saved graphs have no recovery flag. Use only a matching SQD backfill.
    return failure.source !== 'SQD' || !backfilled.some(r => r.chain === failure.chain && r.address === failure.address) ||
      limits.some(l => l.chain === failure.chain && l.address === failure.address);
  });
  const failedCount = chain ? scoped(coverage?.sources).reduce((sum, row) => sum + row.failed, 0) : coverage?.failed || 0;
  return { failures, backfilled, samples, limits, unresolved,
    incomplete: limits.length > 0 || unresolved.length > 0 || failedCount > failures.length };
}

function mergeTraceCoverage(previous, next) {
  const sources = new Map();
  for (const item of [...(previous?.sources || []), ...(next.sources || [])]) {
    const key = JSON.stringify([item.chain, item.provider, item.fallback_for]);
    const old = sources.get(key);
    if (!old) { sources.set(key, {...item}); continue; }
    old.succeeded += item.succeeded;
    old.failed += item.failed;
    if (Date.parse(item.checked_at) >= Date.parse(old.checked_at)) old.checked_at = item.checked_at;
    if (Date.parse(item.last_success_at) >= (Date.parse(old.last_success_at) || 0)) old.last_success_at = item.last_success_at;
    if (Date.parse(item.last_failure_at) >= (Date.parse(old.last_failure_at) || 0)) {
      old.last_failure_at = item.last_failure_at;
      old.issue = item.issue;
    }
  }
  const distinct = name => Array.from(new Map([...(previous?.[name] || []), ...(next[name] || [])].map(row => [JSON.stringify(row), row])).values());
  return {
    attempted: (previous?.attempted || 0) + next.attempted, succeeded: (previous?.succeeded || 0) + next.succeeded,
    failed: (previous?.failed || 0) + next.failed, sources: [...sources.values()], limits: distinct('limits'), failures: [...(previous?.failures || []), ...(next.failures || [])], backfilled: distinct('backfilled'), samples: distinct('samples')
  };
}

function sourceTime(value) {
  const timestamp = Date.parse(value);
  if (!Number.isFinite(timestamp)) return '';
  const iso = new Date(timestamp).toISOString();
  return '<time datetime="' + iso + '">' + iso.slice(0, 19).replace('T', ' ') + ' UTC</time>';
}

function apiStatus(row) {
  if (row.failed && row.succeeded) return 'partial';
  if (row.failed) return row.issue || 'read_error';
  return row.succeeded ? 'ok' : 'unknown';
}

function apiNetworkName(chain) {
  return ({evm: lang === 'ru' ? 'Все EVM-сети' : 'All EVM networks', ethereum: 'Ethereum', bsc: 'BNB Smart Chain', polygon: 'Polygon', arbitrum: 'Arbitrum',
    optimism: 'Optimism', base: 'Base'})[chain] || chain;
}

// Older saved graphs only have the text form of a missing range.
function unreadBlockRange(limit) {
  if (limit.unread_blocks) return limit.unread_blocks;
  const match = /^(?:partial history: finalized blocks (\d+)-(\d+) were not read|blocks (\d+)-(\d+) were not queried before the read stopped)$/.exec(limit.detail);
  return match ? {from: Number(match[1] ?? match[3]), to: Number(match[2] ?? match[4])} : null;
}

// Expansion may append a confirmed backfill for a previously reported gap.
function remainingReadLimits(limits, backfilled) {
  return limits.flatMap(limit => {
    const gap = unreadBlockRange(limit);
    if (!gap) return [limit];
    const ranges = backfilled.filter(r => r.chain === limit.chain && r.address === limit.address &&
      r.from <= gap.to && r.to >= gap.from).sort((a, b) => a.from - b.from);
    const remaining = [];
    let cursor = gap.from;
    for (const range of ranges) {
      if (cursor < range.from) remaining.push({...limit, unread_blocks: {from: cursor, to: range.from - 1}});
      cursor = Math.max(cursor, range.to + 1);
    }
    if (cursor <= gap.to) remaining.push({...limit, unread_blocks: {from: cursor, to: gap.to}});
    return remaining;
  });
}

function apiLimitText(limit) {
  if (limit.unread_blocks) {
    const key = limit.detail?.startsWith('blocks ') ? 'api_skipped_blocks' : 'api_unread_blocks';
    return t(key, limit.unread_blocks.from, limit.unread_blocks.to);
  }
  if (limit.detail === 'Current native balance only. Address transaction count is unavailable') return t('api_count_missing');
  const requested = /^Requested the latest (\d+) transfers$/.exec(limit.detail);
  if (requested) return t('api_latest_sample', requested[1]);
  const verified = /^(native|erc20) history verified to finalized block (\d+)$/.exec(limit.detail);
  if (verified && lang === 'ru') return (verified[1] === 'native' ? 'Нативные переводы' : 'ERC-20') + ' проверены до финализированного блока ' + verified[2] + '.';
  let m = /^finalized blocks (\d+)-(\d+) searched; earlier history outside lookback$/.exec(limit.detail);
  if (m) return t('api_lookback', m[1], m[2]);
  m = /^Only the latest (\d+) internal ETH transfers were requested$/.exec(limit.detail);
  if (m) return t('api_eth_sample', m[1]);
  m = /^(\d+) blocks read in (\d+)-(\d+), direct successful native transfers only$/.exec(limit.detail);
  if (m) return t('api_rpc_native_blocks', m[1], m[2], m[3]);
  m = /^blocks (\d+)-(\d+), (\d+) of 2 direction queries, up to (\d+) events from configured ERC-20 contracts: (.+)$/.exec(limit.detail);
  return m ? t('api_rpc_token_blocks', m[1], m[2], m[3], m[4], m[5]) : limit.detail;
}

function apiHttpCode(failure) {
  const m = /\b(?:HTTP\s+|returned\s+)([45]\d{2})\b/i.exec(failure.error);
  return m ? 'HTTP ' + m[1] : '';
}

function renderCoverage() {
  coverageEl.hidden = !!connection || (!traceCoverage && !nodes.length);
  if (coverageEl.hidden) return;
  const chain = graphFilters.chain;
  const inScope = row => !chain || row.chain === chain;
  const { failures, backfilled, samples, limits, incomplete } = coverageStatus(traceCoverage, chain);
  const unread = limits.some(l => l.unread_blocks);
  // Older workspaces classified SQD 529 as a generic server error.
  const rows = (traceCoverage?.sources || []).filter(inScope).map(row => {
    if (row.provider !== 'SQD' || row.issue !== 'server_error' || !row.failed) return row;
    const matching = failures.filter(f => f.chain === row.chain && f.source === 'SQD');
    if (matching.length === row.failed && matching.every(f => apiHttpCode(f) === 'HTTP 529')) {
      return {...row, issue: 'overloaded'};
    }
    return row;
  });
  const checked = rows.reduce((last, row) => Date.parse(row.checked_at) > (Date.parse(last) || 0) ? row.checked_at : last, '');
  const sourceNames = [...new Set(rows.map(row => row.provider).filter(Boolean))];
  const attributedReads = rows.reduce((count, row) => count + row.succeeded + row.failed, 0);
  const missingSources = !chain && attributedReads < (traceCoverage?.attempted || 0);
  let status, state = 'ok';
  if (incomplete) {
    state = 'warning';
    status = t(unread ? 'api_remaining' : limits.length ? 'limited_coverage' : 'api_partial');
  } else if (missingSources || !rows.some(row => row.succeeded)) {
    state = 'unknown';
    status = t(attributedReads || missingSources ? 'api_uncertain' : 'api_unknown');
  } else if (failures.length || backfilled.length || samples.length) {
    status = t(samples.length ? 'api_sample_complete' : 'api_complete');
  } else {
    status = [apiNetworkName(chain), sourceNames.length === 1 ? sourceNames[0] : '', t(sourceNames.length === 1 ? 'api_ok' : 'api_all_ok')].filter(Boolean).join(' · ');
  }
  const summaryEl = document.getElementById('api-status-summary');
  summaryEl.textContent = status;
  summaryEl.dataset.state = state;
  document.getElementById('api-last-check').innerHTML = checked ? escapeHTML(t('api_checked')) + ' ' + sourceTime(checked) : '';
  const details = document.getElementById('api-source-details');
  details.hidden = !rows.length && !samples.length && !limits.length && !failures.length && !backfilled.length && (Boolean(chain) || !traceCoverage?.attempted);
  document.getElementById('api-source-list').innerHTML = rows.map(row => {
    const provider = row.provider || t('api_unnamed');
    const state = apiStatus(row);
    let outcome = t('api_' + state);
    if (state === 'partial' && row.issue) outcome += ' · ' + t('api_' + row.issue);
    const stamp = row.last_success_at ? sourceTime(row.last_success_at) : sourceTime(row.checked_at);
    const backup = row.fallback_for ? ' · ' + escapeHTML(t('api_backup_for', row.fallback_for)) : '';
    return '<li class="api-source-row" data-chain="' + escapeHTML(row.chain) + '" data-provider="' + escapeHTML(provider) +
      '" data-state="' + escapeHTML(state) + '"><span>' + escapeHTML(apiNetworkName(row.chain) + ' / ' + provider) + backup +
      '</span><span>' + escapeHTML(outcome) + ' · ' + escapeHTML(t('api_counts', row.succeeded, row.succeeded + row.failed)) +
      '</span><small>' + (stamp ? escapeHTML(t(row.last_success_at ? 'api_received' : 'api_checked')) + ' ' + stamp : '') + '</small></li>';
  }).join('');
  const summary = document.getElementById('api-sample');
  const showAddress = new Set([...limits, ...samples, ...failures, ...backfilled].map(r => r.address).filter(Boolean)).size > 1;
  const describe = (row, text) => [apiNetworkName(row.chain), row.source, showAddress && row.address, text].filter(Boolean).join(' · ');
  const section = (label, items) => items.length ? '<strong>' + escapeHTML(t(label)) + '</strong><ul><li>' +
    [...new Set(items)].map(escapeHTML).join('</li><li>') + '</li></ul>' : '';
  summary.innerHTML = section('api_read_failures', failures.map(f => {
    const code = apiHttpCode(f);
    const reason = f.source === 'SQD' && code === 'HTTP 529' ? t('api_overloaded') + ' · ' + code : code;
    const detail = reason || (f.error || '').replace(/https?:\/\/[^\s"'<>]+/gi, '…');
    return describe(f, [detail, f.recovered && t('api_recovered_read')].filter(Boolean).join(' · '));
  })) +
    section('api_recovered_ranges', backfilled.map(r => describe({...r, source: r.provider}, r.from + '-' + r.to))) +
    section('api_limits', limits.map(l => describe(l, apiLimitText(l)))) +
    section('api_scope', samples.map(l => describe(l, apiLimitText(l))));
  if (missingSources) summary.append(document.createTextNode(t('api_missing_sources') + ' '));
  if (!chain && !rows.length && traceCoverage?.attempted) summary.append(document.createTextNode(t('coverage_summary', traceCoverage.succeeded, traceCoverage.attempted, traceCoverage.failed)));
}

function analysisCoverageHtml(coverage, message = 'incomplete_analysis', force = false) {
  const { incomplete, failures, samples, limits } = coverageStatus(coverage);
  if (!incomplete && !force && !failures.length && !samples.length) return '';
  const warning = incomplete || force;
  const summary = warning ? t(limits.length && !coverage?.failed ? 'limited_coverage' : message) : t(samples.length ? 'api_sample_complete' : 'api_complete');
  const detail = [...limits, ...samples].map(l => apiNetworkName(l.chain) + ' / ' + l.source + ' · ' + apiLimitText(l));
  for (const f of failures) detail.push(apiNetworkName(f.chain) + ' / ' + f.source + ' · ' + [apiHttpCode(f) || t('api_read_error'), f.recovered && t('api_recovered_read')].filter(Boolean).join(' · '));
  const counts = coverage ? t('coverage_summary', coverage.succeeded, coverage.attempted, coverage.failed) : '';
  return '<details class="hint"><summary style="color:var(--' + (warning ? 'amber' : 'green') + ')">' + escapeHTML(summary) + '</summary>' +
    escapeHTML(counts) + '<ul>' + [...new Set(detail)].map(line => '<li>' + escapeHTML(line) + '</li>').join('') + '</ul></details>';
}

// usd rates - how much the crypto is worth in money
const PRICE_REFRESH_MS = 5 * 60 * 1000;
const PRICE_TTL_MS = 15 * 60 * 1000;
let prices = {};
let pricesAsOf = '';
let pricesExpireAt = 0;
let pricesExpiryTimer;
let priceRequestInFlight = false;

function renderPricePanel() {
  if (!selected || !['info', 'profile', 'dossier'].includes(currentTab)) return;
  const summary = document.getElementById('profile-summary');
  if (currentTab === 'profile' && summary && tabCache[currentNodeId]?.profile) {
    summary.innerHTML = profileHtml(tabCache[currentNodeId].profile);
    return;
  }
  showTab(currentTab);
}

function expirePrices() {
  if (!pricesExpireAt || Date.now() < pricesExpireAt) return;
  prices = {};
  pricesAsOf = '';
  pricesExpireAt = 0;
  renderPricePanel();
}

async function loadPrices() {
  expirePrices();
  if (priceRequestInFlight) return;
  priceRequestInFlight = true;
  try {
    const r = await fetch('/api/prices');
    if (!r.ok) return;
    prices = await r.json();
    pricesAsOf = r.headers.get('X-Prices-As-Of') || '';
    pricesExpireAt = Date.now() + PRICE_TTL_MS;
    clearTimeout(pricesExpiryTimer);
    pricesExpiryTimer = setTimeout(expirePrices, PRICE_TTL_MS);
    renderPricePanel();
  } catch (e) {
    // A failed refresh leaves unexpired prices in place.
  } finally {
    priceRequestInFlight = false;
  }
}
function usd(asset, amount, assetID) {
  const text = usdText(asset, amount, assetID);
  return text ? ' <span style="color:#9dff35">' + text.trimStart() + '</span>' : '';
}

// fmtAmt - adaptive precision so dust flows stay visible
function fmtAmt(v) {
  if (!Number.isFinite(v)) return '-';
  if (v !== 0 && Math.abs(v) < 1e-8) return String(v);
  if (v >= 1000) return v.toLocaleString('en-US', { maximumFractionDigits: 0 });
  if (v >= 1) return v.toFixed(3);
  return v.toFixed(v >= 0.0001 ? 6 : 8).replace(/\.?0+$/, '');
}

function assetName(symbol, assetID) {
  if (!assetID || assetID === 'native') return symbol;
  const id = assetID.length > 12 ? assetID.slice(0, 6) + '...' + assetID.slice(-4) : assetID;
  return symbol + ' [' + id + ']';
}

// spamToken - token names built to bait: brand impersonation and lure keywords
// real issuers never mint these, they are dusting and phishing material
function spamToken(symbol) {
  if (!symbol) return null;
  const s = symbol.toLowerCase();
  const brands = ['binance', '币安', '市安', 'coinbase', 'kraken', 'okx', 'bybit', 'kucoin', 'gate', 'huobi'];
  for (const b of brands) if (s.includes(b)) return 'brand';
  const bait = ['解冻', '空投', '奖励', '电报', 'unfreeze', 'airdrop', 'claim', 'reward', ' tg', 'telegram'];
  for (const k of bait) if (s.includes(k)) return 'bait';
  return null;
}

// spamFlag - red marker chip next to a bait token name
function spamFlag(symbol) {
  if (!spamToken(symbol)) return '';
  return ' <span style="color:#ff2e2e;font-weight:700" title="' + escapeHTML(t('spam_token')) + '">[spam]</span>';
}

// usdText - plain dollar value for canvas labels
function usdText(asset, amount, assetID) {
  if (assetID && assetID !== 'native') return '';
  const p = prices[asset];
  if (!Number.isFinite(p) || p <= 0) return '';
  const v = p * amount;
  if (!Number.isFinite(v) || v < 0.01) return '';
  return ' ($' + v.toLocaleString('en-US', { maximumFractionDigits: 2 }) + ')';
}

applyLang();
loadPrices();
setInterval(() => { if (!document.hidden) loadPrices(); }, PRICE_REFRESH_MS);
document.addEventListener('visibilitychange', () => { if (!document.hidden) loadPrices(); });
requestAnimationFrame(loop);

document.getElementById('go').onclick = () => runTrace();
document.getElementById('addr').addEventListener('keydown', e => {
  if (e.key === 'Enter') runTrace();
});

async function runTrace(network = '') {
  const addr = document.getElementById('addr').value.trim();
  const depth = document.getElementById('depth').value;
  if (!addr) return;
  if (connection) {
    connection = null;
    renderConnection();
    buildGraph({root: '', nodes: {}, edges: []});
  }
  const request = new AbortController();
  traceRequest?.abort();
  traceRequest = request;
  advanceWorkspace();
  hideMenu();
  document.getElementById('go').disabled = true;
  loading = true;
  showStatus('tracing', addr.slice(0, 14));
  try {
    const data = await fetchJSON('/api/trace?address=' + encodeURIComponent(addr) + '&depth=' + depth + '&max=60&lang=' + lang + (typeof network === 'string' && network ? '&chain=' + encodeURIComponent(network) : ''), { signal: request.signal });
    if (traceRequest !== request) return;
    if (data.error) throw new Error(data.error);
    buildGraph(data.graph);
    renderFindings(data.findings || []);
    renderCoverage();
    saveState();
    showTraceStatus('done');
  } catch (e) {
    if (traceRequest === request) {
      const shown = graphRoot;
      showStatusMessage(() => {
        const reason = e.message === 'unrecognized address format' ? t('invalid_wallet') : t('request_failed', e.message);
        return shown ? reason + ' ' + t('previous_trace', shown) : reason;
      });
    }
  } finally {
    if (traceRequest === request) {
      traceRequest = null;
      loading = false;
      document.getElementById('go').disabled = false;
    }
  }
}

function buildGraph(g) {
  firstActivityUI.closeInspector();
  traceCoverage = g.coverage || null;
  nodes = [];
  edges = g.edges || [];
  graphRoot = g.root;
  allNodes = nodes;
  allEdges = edges;
  allUnattributed = g.unattributed || [];
  legacyUnattributed = 0;
  graphFilters = {chain: '', asset: '', from: '', to: ''};
  selected = null;
  genCounter = 0;
  for (const id in g.nodes) {
    const n = g.nodes[id];
    // the map key is canonical (lowercase for evm) - edges reference it, so it must be the id
    nodes.push({
      id: id, label: n.label, category: n.category, attributions: n.attributions,
      not_followed: n.not_followed, not_followed_why: n.not_followed_why,
      depth: n.depth, outbound: n.outbound, inbound: n.inbound, chain: n.chain,
      gen: 0, lx: undefined, x: 0, y: 0,
      r: n.address === g.root ? 13 : 5 + Math.min(7, Math.log10(1 + n.inbound + n.outbound) * 2)
    });
  }
  syncFilterControls();
  projectGraph();
  assignLayers();
  relayout();
  view = { x: 0, y: 0, scale: 1 };
  fitView();
  // fresh trace invalidates the old panel selection
  selected = null;
  currentNodeId = null;
  showTab(currentTab);
  document.dispatchEvent(new Event('chainhound:graph-view'));
  renderGenLegend();
  saveState();
}

// Each path on the canvas contains only the events used as evidence for that path.
function showConnectionPath(index) {
  const steps = connection?.result?.paths?.[index] || [];
  const graph = {root: steps[0]?.from || '', nodes: {}, edges: []};
  for (const [i, event] of steps.entries()) {
    const row = {...event, chain: 'ethereum', amount: Number(event.amount_exact)};
    for (const [address, depth] of [[row.from, i], [row.to, i + 1]]) {
      graph.nodes[address] ??= {address, depth, chain: 'ethereum', inbound: 0, outbound: 0};
    }
    graph.nodes[row.from].outbound += row.amount;
    graph.nodes[row.to].inbound += row.amount;
    graph.edges.push(aggregateEdge(row, [row]));
  }
  connection.selected = index;
  closeEdge();
  buildGraph(graph);
  renderConnection();
}

function renderConnection() {
  const panel = document.getElementById('connection-result');
  panel.hidden = !connection;
  document.body.classList.toggle('connection-view', !!connection);
  if (!connection) return;
  const {query, result, error, selected: index} = connection;
  const paths = result?.paths || [];
  const number = n => Number(n).toLocaleString(lang);
  const short = addr => addr.slice(0, 6) + '…' + addr.slice(-5);
  const depth = [t('pair_direct'), t('pair_one'), t('pair_two')][Number(query.max_intermediaries)];
  const scope = document.getElementById('connection-scope');
  scope.textContent = short(query.from) + ' ↔ ' + short(query.to) + ' · ' + t('pair_max') + ' · ' + depth + ' · ' +
    t(query.exclude_services === 'true' ? 'pair_services_off' : 'pair_include') + ' · ' + t('pair_asset_scope');
  scope.title = query.from + ' ↔ ' + query.to;
  const invalidPair = error === 'enter two distinct nonzero Ethereum addresses';
  const state = invalidPair ? 'pair_invalid' : paths.length ? 'pair_found' : result?.complete && result.status === 'not_found' ? 'pair_none' :
    (result || error || !traceRequest) ? 'pair_partial' : 'pair_searching';
  const outcome = document.getElementById('connection-outcome');
  outcome.textContent = t(state);
  outcome.dataset.partial = String(state === 'pair_partial' || result?.complete === false);
  showStatus(state);
  document.getElementById('connection-coverage').textContent = result ?
    [result.source, (result.complete || result.to_block > 0) ? t('pair_blocks') + ' ' + number(result.from_block) + ' - ' + number(result.to_block) : '',
     t('pair_checked') + ' ' + number(result.checked), t(result.complete ? 'pair_complete' : 'pair_unfinished')].filter(Boolean).join(' · ') :
    invalidPair ? '' : error ? t('request_failed', error.replace(/^(?:Request failed|Запрос не удался): /, '')) : (traceRequest ? '' : t('pair_retry'));
  const field = document.getElementById('connection-path-field');
  field.hidden = paths.length < 2;
  pathSelect.replaceChildren(...paths.map((steps, i) => {
    const e = steps[0], end = steps[steps.length - 1];
    const asset = e.token_id != null && e.token_id !== '' ? e.asset + ' #' + e.token_id : e.asset;
    return new Option((i + 1) + '. ' + short(e.from) + ' → ' + short(end.to) + ' · ' + asset + ' · ' + e.block + '-' + end.block, i);
  }));
  pathSelect.value = String(index);
  const list = document.getElementById('connection-steps');
  list.replaceChildren();
  for (const [i, event] of (paths[index] || []).entries()) {
    const li = document.createElement('li');
    const button = document.createElement('button');
    button.type = 'button';
    const id = event.token_id != null && event.token_id !== '' ? ' #' + event.token_id : '';
    button.textContent = short(event.from) + ' → ' + short(event.to) + ' · ' + event.amount_exact + ' ' + event.asset + id;
    button.setAttribute('aria-controls','edge-card');
    button.onclick = () => { if (edges[i]) openEdge(edges[i]); };
    li.append(button);
    list.append(li);
  }
  const excluded = Object.entries(result?.excluded || {});
  const gaps = result?.gaps || [];
  const details = document.getElementById('connection-evidence');
  details.hidden = !excluded.length && !gaps.length;
  const rows = document.getElementById('connection-details');
  rows.replaceChildren();
  for (const [key, items] of [['pair_gaps', gaps.map(g => [g])], ['pair_excluded', excluded.map(([address, label]) =>
    [address + ' · ' + label, safeExternalURL(result.excluded_sources?.[address])])]]) {
    if (!items.length) continue;
    const heading = document.createElement('strong'), ul = document.createElement('ul');
    heading.textContent = t(key);
    for (const [value, source] of items) {
      const li = document.createElement('li');
      if (source) {
        const link = document.createElement('a');
        link.href = source; link.target = '_blank'; link.rel = 'noopener noreferrer';
        link.textContent = value; li.append(link);
      } else li.textContent = value;
      ul.append(li);
    }
    rows.append(heading, ul);
  }
}

pathSelect.addEventListener('change', () => showConnectionPath(Number(pathSelect.value)));
connectionForm.addEventListener('input', () => {
  for (const field of connectionForm.elements) field.setCustomValidity?.('');
});
connectionForm.addEventListener('submit', async event => {
  event.preventDefault();
  const query = Object.fromEntries(new FormData(connectionForm));
  query.from = query.from.trim();
  query.to = query.to.trim();
  query.exclude_services = String(document.getElementById('connection-services').checked);
  for (const key of ['from','to']) {
    if (query[key].toLowerCase() === '0x' + '0'.repeat(40) || (key === 'to' && query.from.toLowerCase() === query.to.toLowerCase())) {
      connectionForm.elements.namedItem(key).setCustomValidity(t('pair_diff'));
      connectionForm.reportValidity(); return;
    }
  }
  for (const key of ['from_block','to_block']) if (!query[key]) delete query[key];
  if (query.from_block && query.to_block && Number(query.to_block) < Number(query.from_block)) {
    document.getElementById('connection-blocks').open = true;
    connectionForm.elements.to_block.setCustomValidity(t('pair_bad_range'));
    connectionForm.reportValidity(); return;
  }
  traceRequest?.abort();
  const request = new AbortController();
  traceRequest = request;
  advanceWorkspace();
  hideMenu();
  loading = true;
  document.getElementById('go').disabled = false;
  connection = {query, selected: 0};
  traceCoverage = null;
  renderFindings([]);
  renderCoverage();
  showConnectionPath(0);
  try {
    const result = await fetchJSON('/api/connection?' + new URLSearchParams(query), {signal: request.signal});
    if (request !== traceRequest) return;
    connection.result = result;
    showConnectionPath(0);
  } catch (error) {
    if (request === traceRequest) connection.error = error.message;
  } finally {
    if (request === traceRequest) {
      traceRequest = null; loading = false;
      renderConnection(); saveState();
    }
  }
});

// A saved trace retains its full sample. The canvas, node panel and CSV read
// the projected arrays, so changing the window never destroys evidence.
function filterAssetKey(row) {
  return JSON.stringify([row.chain, row.asset_id || row.asset]);
}

function filtersActive() {
  return Object.values(graphFilters).some(Boolean);
}

function setFilterOptions(select, entries, firstLabel, value) {
  const options = [new Option(firstLabel, '')];
  for (const [key, label] of entries) options.push(new Option(label, key));
  select.replaceChildren(...options);
  select.value = value;
  if (select.selectedIndex < 0) select.selectedIndex = 0;
  return select.value;
}

function syncFilterControls() {
  const scope = document.getElementById('graph-filters');
  scope.hidden = !!connection || !allNodes.length;
  if (scope.hidden) return;
  const rows = [...allEdges, ...allUnattributed];
  const queried = [...(traceCoverage?.sources || []), ...(traceCoverage?.limits || []), ...(traceCoverage?.failures || [])].filter(row => row.chain !== 'evm');
  const networks = [...new Set([...rows, ...queried].map(row => row.chain).filter(Boolean))].sort();
  graphFilters.chain = setFilterOptions(document.getElementById('filter-chain'),
    networks.map(chain => [chain, chain]), t('all_networks'), graphFilters.chain);
  const assets = new Map();
  for (const row of rows) {
    if (!row.asset || graphFilters.chain && row.chain !== graphFilters.chain) continue;
    const contract = row.asset_id && row.asset_id !== 'native' ? ' · ' + row.asset_id : '';
    assets.set(filterAssetKey(row), row.asset + ' (' + row.chain + ')' + contract);
  }
  const ordered = [...assets].sort((a, b) => a[1].localeCompare(b[1]) || a[0].localeCompare(b[0]));
  graphFilters.asset = setFilterOptions(document.getElementById('filter-asset'), ordered, t('all_assets'), graphFilters.asset);
  for (const field of ['from', 'to']) document.getElementById('filter-' + field).value = graphFilters[field];
}

function sumTransferAmounts(rows) {
  let approximate = 0, exact = 0n, places = 0, complete = true;
  for (const row of rows) {
    approximate += row.amount;
    const value = row.amount_exact;
    if (!value || !/^\d+(?:\.\d+)?$/.test(value)) { complete = false; continue; }
    const [whole, fraction = ''] = value.split('.');
    if (fraction.length > places) {
      exact *= 10n ** BigInt(fraction.length - places);
      places = fraction.length;
    }
    exact += BigInt(whole + fraction) * 10n ** BigInt(places - fraction.length);
  }
  if (!complete) return { amount: approximate, amount_exact: undefined };
  const digits = exact.toString().padStart(places + 1, '0');
  const decimal = places ? (digits.slice(0, -places) + '.' + digits.slice(-places)).replace(/\.?0+$/, '') : digits;
  return { amount: Number(decimal), amount_exact: decimal };
}

function aggregateEdge(edge, transfers) {
  const dates = transfers.map(row => row.timestamp).filter(stamp => stamp > 0);
  return { ...edge, ...sumTransferAmounts(transfers), transfers, count: transfers.length,
    first_seen: dates.length ? Math.min(...dates) : 0, last_seen: dates.length ? Math.max(...dates) : 0,
    tx_ids: [...new Set(transfers.map(row => row.tx_id).filter(Boolean))] };
}

function transferSampleKey(row) {
  if (row.tx_id && row.event_id) return JSON.stringify([row.chain, row.tx_id, row.event_id]);
  return JSON.stringify([row.chain, row.tx_id || row.timestamp, row.from, row.to, row.asset_id || row.asset, row.amount_exact || String(row.amount)]);
}

function mergeTransferSamples(saved, incoming) {
  // Unindexed, otherwise identical movements can occur multiple times in one
  // transaction. Preserve their largest observed multiplicity across samples.

  const counts = new Map();
  for (const row of saved) { const k = transferSampleKey(row); counts.set(k, (counts.get(k) || 0) + 1); }
  const result = saved.slice();
  for (const row of incoming) {
    const k = transferSampleKey(row), remaining = counts.get(k) || 0;
    if (remaining) counts.set(k, remaining - 1);
    else result.push(row);
  }
  return result;
}

function projectGraph() {
  const active = filtersActive();
  const {chain, asset, from, to} = graphFilters;
  const start = from ? Date.parse(from + 'T00:00:00Z') / 1000 : -Infinity;
  const end = to ? Date.parse(to + 'T00:00:00Z') / 1000 + 86400 : Infinity;
  const dated = Boolean(from || to);
  const invalid = start >= end;
  const assetMatches = row => (!chain || row.chain === chain) && (!asset || filterAssetKey(row) === asset);
  let missingTime = 0;
  const timeMatches = row => {
    if (!dated) return true;
    if (!(row.timestamp > 0)) { missingTime++; return false; }
    return row.timestamp >= start && row.timestamp < end;
  };
  edges = allEdges;
  visibleUnattributed = allUnattributed;
  nodes = allNodes;
  if (active) {
    edges = [];
    if (!invalid) {
      for (const edge of allEdges) {
        if (!assetMatches(edge)) continue;
        if (!dated) { edges.push(edge); continue; }
        const datedRows = edge.transfers || edge.known_transfers || [];
        if (!Array.isArray(edge.transfers)) missingTime += Math.max(0, (edge.count || 1) - datedRows.length);
        const matches = datedRows.filter(timeMatches);
        if (matches.length) edges.push(aggregateEdge(edge, matches));
      }
    }
    visibleUnattributed = invalid ? [] : allUnattributed.filter(row => assetMatches(row) && timeMatches(row));
    const ids = new Set(visibleUnattributed.map(row => row.to));
    for (const edge of edges) { ids.add(edge.from); ids.add(edge.to); }
    nodes = allNodes.filter(node => ids.has(node.id));
  }
  unattributedCount = visibleUnattributed.filter(row => row.to === graphRoot).length + (active ? 0 : legacyUnattributed);
  if (selected && !nodes.includes(selected)) { selected = null; currentNodeId = null; }
  const count = edges.reduce((sum, e) => sum + (e.count || 0), 0) + visibleUnattributed.length;
  const summary = document.getElementById('filter-summary');
  summary.textContent = !active ? '' : invalid ? t('bad_period') : count ? t('filter_count', count) : t('empty_filter');
  if (active && !invalid && missingTime) summary.textContent += ' ' + t('missing_times', missingTime);
  if (active && legacyUnattributed) summary.textContent += ' ' + t('legacy_outputs', legacyUnattributed);
  document.getElementById('filter-reset').disabled = !active;
  document.getElementById('filter-from').setAttribute('aria-invalid', String(invalid));
  document.getElementById('filter-to').setAttribute('aria-invalid', String(invalid));
  graphEntities.refresh();
  return summary.textContent;
}

function changeGraphFilters() {
  firstActivityUI.closeInspector();
  hideMenu();
  syncFilterControls();
  projectGraph();
  if (nodes.length) fitView();
  showTraceStatus('done');
  showTab(currentTab);
  renderGenLegend();
  renderFindings(lastFindings);
  renderCoverage();
  document.dispatchEvent(new Event('chainhound:graph-view'));
  saveState();
}

for (const field of ['chain', 'asset', 'from', 'to']) {
  document.getElementById('filter-' + field).onchange = event => {
    graphFilters[field] = event.target.value;
    changeGraphFilters();
  };
}
document.getElementById('filter-reset').onclick = () => {
  graphFilters = {chain: '', asset: '', from: '', to: ''};
  changeGraphFilters();
};
new ResizeObserver(resize).observe(document.getElementById('canvas-wrap'));

// assignLayers - flow-directed layers: money moves left to right, funders sit left
function assignLayers() {
  const idx = {};
  nodes.forEach((n, i) => idx[n.id] = i);
  const root = nodes.find(n => n.depth === 0) || nodes[0];
  if (!root) return;
  if (root.lx === undefined) root.lx = 0;
  let changed = true, guard = 0;
  while (changed && guard++ < nodes.length + 5) {
    changed = false;
    for (const e of edges) {
      const a = nodes[idx[e.from]], b = nodes[idx[e.to]];
      if (!a || !b) continue;
      if (a.lx !== undefined && b.lx === undefined) { b.lx = a.lx + 1; changed = true; }
      else if (b.lx !== undefined && a.lx === undefined) { a.lx = b.lx - 1; changed = true; }
    }
  }
  nodes.forEach(n => {
    if (n.lx === undefined) n.lx = 0;
    if (n.gen === undefined) n.gen = 0;
  });
}

// relayout - layered left-to-right placement with barycenter ordering
// tall layers wrap into sub-columns, crossings drop, expansions stay readable
function relayout() {
  const COL_W = 150, ROW_H = 88, MAX_ROWS = 14, LAYER_GAP = 90;
  const layers = {};
  for (const n of nodes) (layers[n.lx] = layers[n.lx] || []).push(n);
  const keys = Object.keys(layers).map(Number).sort((a, b) => a - b);
  const idx = {};
  nodes.forEach((n, i) => idx[n.id] = i);
  const preds = {}, succs = {};
  nodes.forEach(n => { preds[n.id] = []; succs[n.id] = []; });
  for (const e of edges) {
    if (idx[e.from] === undefined || idx[e.to] === undefined) continue;
    succs[e.from].push(e.to);
    preds[e.to].push(e.from);
  }
  // cumulative x per layer - wide layers take more horizontal room
  const layerX = {};
  let cursor = 0;
  for (const k of keys) {
    layerX[k] = cursor;
    cursor += Math.ceil(layers[k].length / MAX_ROWS) * COL_W + LAYER_GAP;
  }
  const spread = L => {
    L.forEach((n, i) => {
      const col = Math.floor(i / MAX_ROWS);
      const row = i % MAX_ROWS;
      const rowsHere = Math.min(MAX_ROWS, L.length - col * MAX_ROWS);
      n.x = layerX[n.lx] + col * COL_W;
      n.y = (row - (rowsHere - 1) / 2) * ROW_H;
    });
  };
  // initial spread, then a few barycenter passes to untangle edges
  for (const k of keys) spread(layers[k]);
  for (let pass = 0; pass < 4; pass++) {
    for (const k of keys) {
      const L = layers[k];
      L.forEach(n => {
        const ps = preds[n.id].filter(p => nodes[idx[p]].lx < k);
        const ss = succs[n.id].filter(s => nodes[idx[s]].lx > k);
        const refs = ps.concat(ss);
        n._b = refs.length ? refs.reduce((s, r) => s + nodes[idx[r]].y, 0) / refs.length : n.y;
      });
      L.sort((a, b) => a._b - b._b);
      spread(L);
    }
  }
}

// fitView - frame the whole graph on load
function fitView(focusNodes = nodes) {
  if (!focusNodes.length) return;
  let minX = 1e9, maxX = -1e9, minY = 1e9, maxY = -1e9;
  for (const n of focusNodes) {
    minX = Math.min(minX, n.x); maxX = Math.max(maxX, n.x);
    minY = Math.min(minY, n.y); maxY = Math.max(maxY, n.y);
  }
  const w = canvas.clientWidth, h = canvas.clientHeight;
  const gw = Math.max(1, maxX - minX), gh = Math.max(1, maxY - minY);
  view.scale = focusNodes === nodes ? Math.min(w / (gw + 200), h / (gh + 200), 1.4) :
    Math.min(Math.max(w * .3, w - 168) / gw, Math.max(h * .3, h - 120) / gh, 1.4);
  view.x = w / 2 - (minX + maxX) / 2 * view.scale;
  view.y = h / 2 - (minY + maxY) / 2 * view.scale;
}

function wts(x, y) { return [x * view.scale + view.x, y * view.scale + view.y]; }
function stw(x, y) { return [(x - view.x) / view.scale, (y - view.y) / view.scale]; }

function zoomAt(x, y, factor) {
  const [wx, wy] = stw(x, y);
  view.scale = Math.max(0.08, Math.min(6, view.scale * factor));
  view.x = x - wx * view.scale;
  view.y = y - wy * view.scale;
}

document.getElementById('zoom-out').onclick = () => zoomAt(canvas.clientWidth / 2, canvas.clientHeight / 2, 1 / 1.2);
document.getElementById('zoom-in').onclick = () => zoomAt(canvas.clientWidth / 2, canvas.clientHeight / 2, 1.2);
document.getElementById('fit-graph').onclick = () => {
  if (!nodes.length) return;
  fitView();
  saveState();
};

let dragging = false, dragStart = null, moved = false, dragNode = null;

canvas.addEventListener('pointermove', e => {
  if (e.pointerType !== 'mouse' || dragging || dragNode) return;
  const rect = canvas.getBoundingClientRect();
  graphEntities.hover(nodeAt(e.clientX - rect.left, e.clientY - rect.top));
});
canvas.addEventListener('pointerleave', () => graphEntities.hover(null));
canvas.addEventListener('mousedown', e => {
  const rect = canvas.getBoundingClientRect();
  const mx = e.clientX - rect.left, my = e.clientY - rect.top;
  moved = false;
  // grab a node to move it, otherwise pan the canvas
  dragNode = nodeAt(mx, my);
  if (!dragNode) {
    dragging = true;
    dragStart = { x: e.clientX - view.x, y: e.clientY - view.y };
  }
});
addEventListener('mousemove', e => {
  const rect = canvas.getBoundingClientRect();
  const mx = e.clientX - rect.left, my = e.clientY - rect.top;
  if (dragNode) {
    const [wx, wy] = stw(mx, my);
    if (Math.abs(dragNode.x - wx) + Math.abs(dragNode.y - wy) > 2) moved = true;
    dragNode.x = wx;
    dragNode.y = wy;
    return;
  }
  if (!dragging) return;
  const nx = e.clientX - dragStart.x, ny = e.clientY - dragStart.y;
  if (Math.abs(nx - view.x) + Math.abs(ny - view.y) > 2) moved = true;
  view.x = nx; view.y = ny;
});
addEventListener('mouseup', () => { dragging = false; dragNode = null; if (moved) saveState(); });
canvas.addEventListener('wheel', e => {
  e.preventDefault();
  const rect = canvas.getBoundingClientRect();
  const mx = e.clientX - rect.left, my = e.clientY - rect.top;
  zoomAt(mx, my, e.deltaY < 0 ? 1.12 : 1 / 1.12);
}, { passive: false });

function drawBackground(w, h) {
  ctx.fillStyle = '#070708';
  ctx.fillRect(0, 0, w, h);
  // dot grid
  ctx.fillStyle = 'rgba(255,46,46,0.035)';
  const step = 42;
  for (let x = step / 2; x < w; x += step) {
    for (let y = step / 2; y < h; y += step) {
      ctx.fillRect(x, y, 1.5, 1.5);
    }
  }
  // soft red vignette in the center
  const grad = ctx.createRadialGradient(w / 2, h / 2, 60, w / 2, h / 2, Math.max(w, h) * 0.7);
  grad.addColorStop(0, 'rgba(255,46,46,0.04)');
  grad.addColorStop(1, 'rgba(0,0,0,0)');
  ctx.fillStyle = grad;
  ctx.fillRect(0, 0, w, h);
}

function drawLoader(w, h) {
  const cx = w / 2, cy = h / 2;
  const r = 26;
  ctx.strokeStyle = 'rgba(255,46,46,0.18)';
  ctx.lineWidth = 3;
  ctx.beginPath();
  ctx.arc(cx, cy, r, 0, Math.PI * 2);
  ctx.stroke();
  ctx.strokeStyle = '#ff2e2e';
  ctx.lineCap = 'butt';
  ctx.beginPath();
  const a0 = (tick / 18) % (Math.PI * 2);
  ctx.arc(cx, cy, r, a0, a0 + Math.PI * 0.9);
  ctx.stroke();
  ctx.font = '11px "JetBrains Mono", monospace';
  ctx.fillStyle = '#7a7a80';
  ctx.textAlign = 'center';
  ctx.fillText(t(connection ? 'pair_searching' : 'loading'), cx, cy + r + 22);
  ctx.textAlign = 'start';
}

// Paint and hit-test the same screen-space curves. Opposite directions share lanes.
function edgeCurves() {
  const byID = new Map(nodes.map(n => [n.id, n]));
  const groups = new Map();
  for (const e of edges) {
    const key = e.from < e.to ? e.from + '>' + e.to : e.to + '>' + e.from;
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(e);
  }
  const paths = [];
  for (const group of groups.values()) {
    for (const [i, e] of group.entries()) {
      const a = byID.get(e.from), b = byID.get(e.to);
      if (!a || !b) continue;
      const [ax, ay] = wts(a.x, a.y), [bx, by] = wts(b.x, b.y);
      if (a === b) {
        const r = graphEntities.nodeRadius(a), extent = 6*r + i*22;
        paths.push({e, b, ax:ax-r, ay:ay-r/2, bx:bx+r, by:by-r/2, cxp:ax, cyp:ay-extent});
        continue;
      }
      const dx = bx - ax, dy = by - ay, length = Math.hypot(dx, dy) || 1;
      const spacing = Math.max(28, 30 * view.scale);
      const offset = (i - (group.length - 1) / 2) * spacing * (e.from < e.to ? 1 : -1);
      paths.push({ e, b, ax, ay, bx, by, cxp: (ax + bx) / 2 - dy / length * offset,
        cyp: (ay + by) / 2 + dx / length * offset });
    }
  }
  return paths;
}

function edgeAt(x, y, radius) {
  let closest = null, best = radius * radius;
  for (const { e, ax, ay, bx, by, cxp, cyp } of edgeCurves()) {
    if (x < Math.min(ax, bx, cxp) - radius || x > Math.max(ax, bx, cxp) + radius ||
        y < Math.min(ay, by, cyp) - radius || y > Math.max(ay, by, cyp) + radius) continue;
    // Subdivide until the curve departs from each segment by less than half a CSS pixel.
    const steps = Math.max(1, Math.ceil(Math.sqrt(Math.hypot(ax - 2 * cxp + bx, ay - 2 * cyp + by) / 2)));
    let px = ax, py = ay;
    for (let i = 1; i <= steps; i++) {
      const t = i / steps, u = 1 - t;
      const qx = u*u*ax + 2*u*t*cxp + t*t*bx, qy = u*u*ay + 2*u*t*cyp + t*t*by;
      const dx = qx - px, dy = qy - py;
      const ratio = Math.max(0, Math.min(1, ((x - px) * dx + (y - py) * dy) / (dx*dx + dy*dy || 1)));
      const distance = (x - px - ratio * dx)**2 + (y - py - ratio * dy)**2;
      if (distance <= best) { best = distance; closest = e; }
      px = qx; py = qy;
    }
  }
  return closest;
}

function draw() {
  const w = canvas.clientWidth, h = canvas.clientHeight;
  drawBackground(w, h);
  if (loading) { drawLoader(w, h); return; }
  const zoom = view.scale;
  for (const path of edgeCurves()) {
    const { e, b, ax, ay, bx, by, cxp, cyp } = path;
    ctx.globalAlpha = inspectedEdge && e !== inspectedEdge ? 0.28 : 1;
    // gradient edge fading into the target node color
    const targetColor = graphEntities.color(b);
    const grad = ctx.createLinearGradient(ax, ay, bx, by);
    grad.addColorStop(0, 'rgba(147,162,181,0.48)');
    grad.addColorStop(1, targetColor + 'b0');
    ctx.strokeStyle = e === inspectedEdge ? '#73dfff' : grad;
    ctx.lineWidth = (e === inspectedEdge ? 1.8 : 0) + Math.max(1.2, (1 + Math.min(3, Math.log10(1 + e.amount))) * view.scale * 0.7);
    // animated dashes show the direction of money
    ctx.setLineDash(e === inspectedEdge ? [] : [6, 8]);
    ctx.lineDashOffset = -tick / 2.5;
    ctx.beginPath();
    ctx.moveTo(ax, ay);
    ctx.quadraticCurveTo(cxp, cyp, bx, by);
    ctx.stroke();
    ctx.setLineDash([]);
    // arrowhead at the curve end
    const t = 0.92;
    const px = (1 - t) * (1 - t) * ax + 2 * (1 - t) * t * cxp + t * t * bx;
    const py = (1 - t) * (1 - t) * ay + 2 * (1 - t) * t * cyp + t * t * by;
    const aang = Math.atan2(by - py, bx - px);
    const ar = graphEntities.nodeRadius(b) + 3;
    const axh = bx - Math.cos(aang) * ar, ayh = by - Math.sin(aang) * ar;
    ctx.fillStyle = e === inspectedEdge ? '#73dfff' : targetColor + 'aa';
    ctx.beginPath();
    ctx.moveTo(axh, ayh);
    ctx.lineTo(axh - 8 * Math.cos(aang - 0.42), ayh - 8 * Math.sin(aang - 0.42));
    ctx.lineTo(axh - 8 * Math.cos(aang + 0.42), ayh - 8 * Math.sin(aang + 0.42));
    ctx.fill();
    // edge amounts fade in once the zoom makes them readable
    if (e === inspectedEdge || !inspectedEdge && zoom > 0.5 && (edges.length <= 30 || (selected && (e.from === selected.id || e.to === selected.id)))) {
      const lx = 0.25 * ax + 0.5 * cxp + 0.25 * bx;
      const ly = 0.25 * ay + 0.5 * cyp + 0.25 * by;
      const shown = inspectedEdge === e && inspectedTransfer ? inspectedTransfer : e;
      const value = inspectedTransfer === shown ? shown.amount_exact || String(shown.amount) : fmtAmt(shown.amount);
      const selectedFlow = e === inspectedEdge;
      const nearEndpoints = Math.abs(ay - by) < 90;
      const labelY = selectedFlow && nearEndpoints ? Math.min(ly, ay, by) - 17 : ly;
      const spam = spamToken(shown.asset) && !selectedFlow;
      pill(lx, labelY, value + ' ' + shown.asset + usdText(shown.asset, shown.amount, shown.asset_id), spam ? '#ff2e2e' : selectedFlow ? '#73dfff' : '#8a929d');
    }
  }
  for (const n of nodes) {
    const [sx, sy] = wts(n.x, n.y);
    const onFlow = inspectedEdge && (n.id === inspectedEdge.from || n.id === inspectedEdge.to);
    ctx.globalAlpha = inspectedEdge && !onFlow ? 0.28 : 1;
    graphEntities.drawNode(n, sx, sy, graphEntities.nodeRadius(n), onFlow);
  }
  ctx.globalAlpha = 1;
  if (nodes.length) graphEntities.drawLabels();
}

// pill - rounded label chip with background for readability
function pill(x, y, text, color) {
  ctx.font = '10px "JetBrains Mono", monospace';
  const w = ctx.measureText(text).width;
  const left = x - w / 2;
  ctx.fillStyle = 'rgba(10,12,16,0.82)';
  ctx.strokeStyle = 'rgba(120,130,145,0.25)';
  ctx.lineWidth = 1;
  roundRect(left - 4, y - 9, w + 10, 15, 7);
  ctx.fill();
  ctx.stroke();
  ctx.fillStyle = color;
  ctx.fillText(text, left + 1, y + 2.5);
}

function roundRect(x, y, w, h, r) {
  ctx.beginPath();
  ctx.moveTo(x + r, y);
  ctx.arcTo(x + w, y, x + w, y + h, r);
  ctx.arcTo(x + w, y + h, x, y + h, r);
  ctx.arcTo(x, y + h, x, y, r);
  ctx.arcTo(x, y, x + w, y, r);
  ctx.closePath();
}

canvas.onclick = e => {
  if (moved || loading) return;
  const rect = canvas.getBoundingClientRect();
  const mx = e.clientX - rect.left, my = e.clientY - rect.top;
  const hit = nodeAt(mx, my);
  if (!hit) {
    const edge = edgeAt(mx, my, e.pointerType === 'touch' ? 18 : 9);
    if (edge) { openEdge(edge); return; }
    if (inspectedEdge) { dismissEdge(); return; }
    if (!selected || currentTab === 'history') return;
    selected = null;
    currentNodeId = null;
    showTab('info');
    saveState();
    return;
  }
  selected = hit;
  renderNodeInfo(selected);
};

function txExplorerURL(chain, hash) {
  if (!hash || !Object.hasOwn(explorerTemplates, chain)) return '';
  // Toncenter returns a 32-byte hash as base64. Tonviewer transaction paths use hex.
  if (chain === 'ton' && /^[A-Za-z0-9+/_-]{43}=?$/.test(hash)) {
    const bytes = atob(hash.replace(/-/g, '+').replace(/_/g, '/'));
    hash = Array.from(bytes, char => char.charCodeAt(0).toString(16).padStart(2, '0')).join('');
  }
  return safeExternalURL(explorerTemplates[chain].replace('%s', encodeURIComponent(hash)));
}

function renderEdgeDetails(edge) {
  const hashHTML = (hash, internalETH = false) => {
    if (!hash) return escapeHTML(t('tx_unknown'));
    const url = txExplorerURL(edge.chain, hash);
    if (!url) return escapeHTML(hash);
    const href = internalETH ? url + '#internal' : url;
    return '<a class="tx-link" target="_blank" rel="noopener noreferrer" href="' + escapeHTML(href) + '">' + escapeHTML(hash) + '</a>';
  };
  const field = (key, value) => '<dt>' + escapeHTML(t(key)) + '</dt><dd>' + escapeHTML(value) + '</dd>';
  let body = '<div class="edge-summary"><p class="edge-total"><span>' + escapeHTML(t('flow_total')) + '</span><strong>' +
    escapeHTML((edge.amount_exact || edge.amount) + ' ' + edge.asset) + '</strong></p>';
  body += '<dl class="edge-route">' + field('flow_network', apiNetworkName(edge.chain)) + field('flow_from', edge.from) + field('flow_to', edge.to);
  if (edge.asset_id && edge.asset_id !== 'native') body += field('flow_asset', edge.asset_id);
  body += '</dl></div>';
  if (Array.isArray(edge.transfers) && edge.transfers.length) {
    body += '<div class="edge-events"><h3 class="edge-events-heading">' + escapeHTML(t('flow_events') + ' (' + edge.transfers.length + ')') + '</h3>';
    for (const tx of edge.transfers) {
      const date = tx.timestamp > 0 ? new Date(tx.timestamp * 1000) : null;
      const time = date && Number.isFinite(date.valueOf()) ? date.toISOString().replace('T', ' ').replace(/\.\d{3}Z$/, ' UTC') : t('time_unknown');
      const nativeETH = tx.chain === 'ethereum' && tx.asset_id === 'native';
      let eventLabel = tx.event_id || '';
      const internalETH = nativeETH && (tx.kind === 'internal' || eventLabel.startsWith('trace:'));
      if (internalETH) eventLabel = t('internal_eth_transfer') + ' · ' + eventLabel;
      else if (nativeETH && eventLabel === 'native') eventLabel = t('direct_eth_transfer');
      const metadata = [eventLabel];
      if (tx.occurrence > 1) metadata.push(t('fp_occurrence', tx.occurrence));
      if (tx.token_id != null && tx.token_id !== '') metadata.push(t('pair_token') + ' ' + tx.token_id);
      if (tx.block != null) metadata.push(t('pair_block') + ' ' + tx.block);
      body += '<article class="transfer-event"><strong>' + escapeHTML((tx.amount_exact || tx.amount) + ' ' + tx.asset) +
        '</strong><div class="event-meta"><span>' + escapeHTML(time) + '</span>' +
        metadata.filter(Boolean).map(value => '<span>' + escapeHTML(value) + '</span>').join('') +
        '</div>' + hashHTML(tx.tx_id, internalETH) + '</article>';
    }
    body += '</div>';
  } else {
    body += '<p>' + escapeHTML(t('legacy_events')) + '</p>';
    for (const id of (edge.tx_ids || [])) body += '<div class="transfer-event">' + hashHTML(id) + '</div>';
  }
  const details = document.getElementById('edge-details');
  details.innerHTML = body;
  if (typeof window.chainhoundCaseButton === 'function') {
    if (inspectedTransfer) {
      (details.querySelector('.transfer-event') || details).append(window.chainhoundCaseButton(inspectedTransfer, lang));
    } else if (edge.transfers?.length) {
      const cards = details.querySelectorAll('.transfer-event');
      numberedMovements(edge.transfers).forEach((tx, i) => {
        if (tx.tx_id && (tx.from || tx.to)) cards[i].append(window.chainhoundCaseButton(tx, lang));
      });
    }
  }
}

function closeEdge() {
  fingerprintGraphOrigin = null;
  inspectedEdge = null;
  inspectedTransfer = null;
  edgeCard.hidden = true;
  edgeSelect.value = '';
  document.getElementById('sidebar').classList.remove('inspecting-edge');
  fullHistory.navigation();
}

function openEdge(edge, focus = true, transfer = null) {
  if (fingerprintGraphOrigin && (!transfer || transferSampleKey(transfer) !== transferSampleKey(inspectedTransfer))) fingerprintGraphOrigin = null;
  document.getElementById('edge-close').textContent = (fingerprintGraphOrigin?.first ? firstActivityUI.backLabel() : t(fingerprintGraphOrigin ? 'fp_back_hour' : 'close_flow'));
  inspectedEdge = edge;
  inspectedTransfer = transfer;
  edgeCard.hidden = false;
  edgeSelect.value = String(edges.indexOf(edge));
  document.getElementById('sidebar').classList.add('inspecting-edge');
  fullHistory.navigation();
  renderEdgeDetails(transfer ? aggregateEdge(edge, [transfer]) : edge);
  if (focus) document.getElementById('edge-heading').focus();
}

function refreshEdgeInspector() {
  const short = addr => addr.length > 14 ? addr.slice(0, 6) + '…' + addr.slice(-5) : addr;
  edgeSelect.replaceChildren(new Option(t('inspect_flow'), ''));
  edges.forEach((edge, i) => edgeSelect.add(new Option(
    short(edge.from) + ' → ' + short(edge.to) + ' · ' + edge.chain + ' · ' + assetName(edge.asset, edge.asset_id), String(i))));
  edgeSelect.hidden = !edges.length;
  const old = inspectedEdge;
  const current = old && edges.find(e => e.from === old.from && e.to === old.to && e.chain === old.chain &&
    (e.asset_id || e.asset) === (old.asset_id || old.asset));
  if (current) {
    const withinFlow = !inspectedTransfer || !Array.isArray(current.transfers) ||
      current.transfers.some(row => transferSampleKey(row) === transferSampleKey(inspectedTransfer));
    openEdge(current, false, withinFlow ? inspectedTransfer : null);
  } else closeEdge();
}

edgeSelect.addEventListener('change', () => {
  const edge = edgeSelect.value !== '' && edges[Number(edgeSelect.value)];
  if (edge) openEdge(edge); else closeEdge();
});
function dismissEdge() {
  const origin = fingerprintGraphOrigin;
  closeEdge();
  if (origin?.first && currentTab === 'profile' && currentNodeId === origin.address) {
    firstActivityUI.returnToRow(origin);
    return;
  }
  if (origin && currentTab === 'profile' && currentNodeId === origin.address) {
    const row = Array.from(nodeInfoEl.querySelectorAll('.fp-hour-transactions > li')).find(item =>
      item.dataset.chain === origin.chain && item.dataset.txId === origin.tx);
    const target = origin.button.isConnected ? origin.button : row?.querySelector('summary,button') || nodeInfoEl.querySelector('.fp-hours');
    if (target) {
      target.focus({preventScroll:true});
      target.scrollIntoView({block:'nearest'});
      return;
    }
  }
  if (!edgeSelect.hidden) edgeSelect.focus();
}
document.getElementById('edge-close').onclick = dismissEdge;
document.addEventListener('keydown', event => {
  if (event.key === 'Escape' && inspectedEdge) {
    dismissEdge();
  }
});
document.addEventListener('chainhound:graph-view', refreshEdgeInspector);

// renderNodeInfo - node click always lands on the live info tab
function renderNodeInfo(n) {
  firstActivityUI.closeInspector();
  const keepHistory = currentTab === 'history' && currentNodeId === n.id;
  closeEdge();
  currentNodeId = n.id;
  showTab(keepHistory ? 'history' : 'info');
  saveState();
}

function nodeInfoHtml(n) {
  let html = '<div class="row"><b>' + t('assessment') + '</b><span>' + escapeHTML(quickClass(n)) + '</span></div>' +
    '<div class="row"><b>' + t('chain') + '</b><span>' + escapeHTML(graphEntities.desc(n).scopes.map(apiNetworkName).join(' · ') || apiNetworkName(n.chain)) + '</span></div>' +
    '<div class="row"><b>' + t('depth') + '</b><span>' + escapeHTML(n.depth) + '</span></div>';
  if (n.not_followed) {
    html += '<div class="row"><b style="white-space:nowrap;margin-right:14px">' + t('held_title') + '</b><span style="color:var(--amber);text-align:right;word-break:normal">' + escapeHTML(heldText(n.not_followed)) +
      (n.not_followed_why ? '<br><span style="color:#7a7a80">' + escapeHTML(n.not_followed_why) + '</span>' : '') + '</span></div>';
  }
  for (const [direction, endpoint] of [['inbound', 'to'], ['outbound', 'from']]) {
    const totals = new Map();
    const rows = direction === 'inbound' ? [...edges, ...visibleUnattributed] : edges;
    for (const row of rows) {
      if (row[endpoint] !== n.id) continue;
      const key = filterAssetKey(row);
      if (!totals.has(key)) totals.set(key, []);
      totals.get(key).push(row);
    }
    const entries = Array.from(totals.values(), group => {
      const total = sumTransferAmounts(group);
      const row = group[0];
      return escapeHTML((total.amount_exact || fmtAmt(total.amount)) + ' ' + assetName(row.asset, row.asset_id) + ' (' + row.chain + ')');
    });
    html += '<div class="row"><b>' + t(direction) + '</b><span>' + (entries.join('<br>') || t('none_window')) + '</span></div>';
  }
  const unknown = n.id === graphRoot ? unattributedCount : visibleUnattributed.filter(row => row.to === n.id).length;
  if (unknown > 0) {
    html += '<div class="row"><b>' + t('unattributed_inbound') + '</b><span>' + escapeHTML(unknown) + '</span></div>';
  }
  const network = graphEntities.network(n);
  const url = explorerURL(network, n.id);
  if (url) {
    html += '<div class="row"><b>' + t('explorer') + '</b><span><a href="' + escapeHTML(url) +
      '" target="_blank" rel="noopener noreferrer" style="color:#35d0ff">' +
      t(network === 'evm' ? 'ethereum_explorer' : 'open_explorer') + '</a></span></div>';
  }
  return html;
}

// quickClass - instant entity read from graph position and attribution
function quickClass(n) {
  const out = edges.some(e => e.from === n.id);
  const inn = edges.some(e => e.to === n.id);
  if (inn && !out) return t('cls_collector');
  if (out && !inn) return t('cls_spender');
  if (out && inn) return t('cls_active');
  return t('cls_unknown');
}

function showTab(tab) {
  if (tab !== 'profile') firstActivityUI.closeInspector();
  currentTab = tab;
  graphEntities.inspect(selected, tab);
  fullHistory.navigation();
  nodeTools.hidden = !selected;
  document.querySelectorAll('.tabs .tab').forEach(el => {
    const active = el.dataset.tab === tab;
    el.classList.toggle('on', active);
    el.setAttribute('aria-pressed', String(active));
  });
  refreshTabProgress();
  const pending = pendingAnalysis.get(analysisKey(currentNodeId, tab));
  if (pending && tab !== 'info') {
    nodeInfoEl.innerHTML = '<div class="addr">' + escapeHTML(currentNodeId) + '</div>';
    return;
  }
  if (tab === 'history') { fullHistory.open(selected?.id, graphFilters.chain, {progressHtml}); return; }
  if (tab === 'info') { renderInfoTab(); return; }
  if (tab === 'profile') { renderProfileTab(); return; }
  if (tab === 'risk') { renderRiskTab(); return; }
  if (tab === 'demix') { renderDemixTab(); return; }
  renderDossierTab();
}

// info tab - node details, its money links and live balance from the chain
function renderInfoTab() {
  if (!selected) {
    nodeInfoEl.innerHTML = '<div class="hint">' + t('click_node') + '</div>';
    return;
  }
  let html = nodeInfoHtml(selected);
  html += connectionsHtml(selected);
  const sc = tabCache[selected.id] ? tabCache[selected.id].scan : null;
  if (sc) html += scanRows(sc);
  nodeInfoEl.innerHTML = html;
  if (!sc && !analysisErrors.has(analysisKey(selected.id, 'info'))) runTabRead(selected.id, 'info');
}

// connectionsHtml - every flow touching this node: direction, counterparty, amounts
function connectionsHtml(n) {
  const rel = edges.filter(e => e.from === n.id || e.to === n.id);
  if (!rel.length) return '';
  let html = '<div style="margin-top:8px;color:#7a7a80;font-size:10px">' + t('connections') + '</div>';
  const idx = {};
  nodes.forEach(x => idx[x.id] = x);
  for (const e of rel) {
    const out = e.from === n.id;
    const cp = out ? e.to : e.from;
    const cpNode = idx[cp];
    const name = cpNode && graphEntities.factOnChain(cpNode, e.chain)?.name;
    const cpName = name ? name + ' · ' + cp : cp;
    html += '<div style="margin:5px 0;font-size:11px;line-height:1.5;word-break:break-all">' +
      '<span style="color:' + (out ? '#ff8c1a' : '#9dff35') + ';font-weight:700">' + (out ? '→' : '←') + '</span> ' +
      '<span style="color:#35d0ff">' + escapeHTML(fmtAmt(e.amount) + ' ' + assetName(e.asset, e.asset_id)) + '</span>' + usd(e.asset, e.amount, e.asset_id) + spamFlag(e.asset) +
      '<br><span style="color:#7a7a80">' + escapeHTML(e.chain) + ' / ' + escapeHTML(cpName) + '</span></div>';
  }
  return html;
}

function scanBalance(info) {
  if (info.balance_unavailable || !Number.isFinite(info.balance)) return t('balance_unknown');
  const amount = info.balance > 0 && info.balance < 0.000001 ? String(info.balance) : info.balance.toFixed(6);
  return amount + ' ' + escapeHTML(info.asset) + usd(info.asset, info.balance);
}
function scanRows(d) {
  let html = '';
  if (d.info) {
    html += '<div class="row"><b>' + t('balance') + '</b><span>' + scanBalance(d.info) + '</span></div>' +
      '<div class="row"><b>' + t('txs') + '</b><span>' + escapeHTML(d.info.tx_count_unavailable ? '?' : d.info.tx_count) + '</span></div>';
  }
  if (d.networks && d.networks.length) {
    let total = 0;
    let unpriced = false;
    for (const n of d.networks) {
      html += '<div class="row"><b>' + escapeHTML(n.chain) + '</b><span>' + scanBalance(n) + '</span></div>';
      if (n.balance_unavailable) { unpriced = true; continue; }
      const rate = prices[n.asset];
      if (Number.isFinite(rate) && rate > 0) total += rate * n.balance;
      else if (n.balance !== 0) unpriced = true;
    }
    if (total > 0) {
      html += '<div class="row"><b>' + t(unpriced ? 'worth_partial' : 'worth') + '</b><span title="' + escapeHTML(pricesAsOf) +
        '" style="color:#9dff35">' + (total < 0.01 ? '&lt;$0.01' : '$' + total.toLocaleString('en-US', { maximumFractionDigits: 2 })) + '</span></div>';
    }
  }
  html += analysisCoverageHtml(d.coverage);
  if (d.error) html += '<div class="hint">' + escapeHTML(t('request_failed', d.error)) + '</div>';
  return html;
}

// profile tab - rendered from raw data so language switches cleanly
function renderProfileTab() {
  const p = currentNodeId && tabCache[currentNodeId] ? tabCache[currentNodeId].profile : null;
  if (!currentNodeId) {
    nodeInfoEl.innerHTML = '<div class="hint">' + t('hint_profile') + '</div>';
    return;
  }
  tabCache[currentNodeId] ||= {};
  const previous = nodeInfoEl.querySelector('.fp-hours');
  const sameWallet = previous?.dataset.address === currentNodeId;
  const previousHour = sameWallet ? Number(previous.getAttribute('aria-valuenow')) : null;
  const restoreFocus = sameWallet && document.activeElement === previous;
  const summary = p ? profileHtml(p) : '<div class="hint">' + t('hint_profile') + '</div>';
  nodeInfoEl.innerHTML = '<div id="profile-summary">' + summary + '</div><details id="first-activity"></details>' + fingerprintHtml(currentNodeId);
  firstActivityUI.mount(nodeInfoEl.querySelector('#first-activity'), currentNodeId, tabCache[currentNodeId]);
  const chart = nodeInfoEl.querySelector('.fp-hours');
  if (chart) {
    bindFingerprintHours(chart, tabCache[currentNodeId], previousHour);
    if (restoreFocus) chart.focus({preventScroll: true});
  }
  if (p && !tabCache[currentNodeId].fingerprint && !analysisErrors.has(analysisKey(currentNodeId, 'fingerprint'))) {
    runTabRead(currentNodeId, 'fingerprint');
  }
}

// fingerprintHtml - behavioral signature bars and the compare box
function fingerprintHtml(addr) {
  const cache = addr && tabCache[addr] ? tabCache[addr] : {};
  const fp = cache.fingerprint;
  const valid = Array.isArray(fp?.hours) && Array.isArray(fp.dated_transactions);
  let html = '<div style="margin-top:12px;color:#7a7a80;font-size:10px">' + t('fp_title') + '</div>';
  if (valid || /^0x[0-9a-f]{40}$/i.test(addr) || fp?.error) {
    const hours = valid ? fp.hours : Array(24).fill(0);
    const max = Math.max(1, ...hours);
    html += fullHistory.fingerprintSourceHtml(!valid);
    html += '<div class="fp-hours" tabindex="0" role="slider" aria-valuemin="0" aria-valuemax="23" aria-label="' +
      escapeHTML(t('fp_hours')) + '" aria-describedby="fp-hour-help" aria-controls="fp-hour-sample" data-address="' + escapeHTML(addr) + '"><div class="fp-hour-track" aria-hidden="true">';
    for (let hour = 0; hour < 24; hour++) {
      const height = Math.max(2, Math.round(hours[hour] / max * 38));
      html += '<span class="fp-hour' + (valid && hour === fp.peak_hour_utc ? ' peak' : '') + '" style="--bar-height:' + height + 'px"></span>';
    }
    html += '</div><div class="fp-hour-axis" aria-hidden="true"><span>00</span><span>06</span><span>12</span><span>18</span><span>23 UTC</span></div></div>' +
      '<div class="fp-hour-detail"></div><p id="fp-hour-help" class="fp-hour-help">' + t('fp_hour_help') + '</p>' +
      '<section id="fp-hour-sample" class="fp-hour-sample" aria-labelledby="fp-hour-heading" hidden>' +
      '<header><h3 id="fp-hour-heading" aria-live="polite"></h3><button type="button" class="fp-hour-dismiss">' + t('close_flow') +
      '</button></header><ul class="fp-hour-transactions"></ul><p class="fp-hour-empty" hidden>' + t('fp_hour_empty') + '</p></section>';
  }
  if (valid) {
    const peak = Number.isInteger(fp.peak_hour_utc) ? String(fp.peak_hour_utc).padStart(2, '0') + ':00 UTC' : t('none_window');
    html += '<div class="fp-quick-caption" hidden>' + (lang === 'ru' ? 'Показатели быстрой выборки' : 'Quick sample metrics') + '</div>';
    html += '<div class="row"><b>' + t('entity') + '</b><span>' + escapeHTML(ent(fp.entity_class)) + '</span></div>' +
      '<div class="row"><b>' + t('fp_peak') + '</b><span>' + peak + '</span></div>' +
      '<div class="row"><b>' + t('fp_peers') + '</b><span>' + escapeHTML(fp.unique_peers) + '</span></div>' +
      '<div class="row"><b>' + t('fp_ratio') + '</b><span>' + fp.in_out_ratio.toFixed(2) + '</span></div>' +
      '<div class="row"><b>' + t('fp_burst') + '</b><span>' + escapeHTML(fp.max_per_day) + '</span></div>' +
      '<div class="row"><b>' + t('fp_days_active') + '</b><span>' + escapeHTML(fp.active_days) + '</span></div>';
  }
  html += '<div style="display:flex;gap:6px;margin-top:10px">' +
    '<input id="fp-cmp" style="flex:1;padding:6px 8px;font-size:11px" placeholder="' + t('fp_compare_ph') + '" spellcheck="false">' +
    '<button id="fp-compare" style="padding:6px 10px;font-size:10px;letter-spacing:1px">' + t('fp_compare') + '</button></div>';
  const cmp = cache.fpcmp;
  if (cmp && Number.isFinite(cmp.similarity)) {
    const c = cmp.similarity >= 72 ? '#ff2e2e' : cmp.similarity >= 45 ? '#ff8c1a' : '#9dff35';
    html += '<div style="margin-top:8px;font-size:12px"><span style="color:' + c + ';font-weight:800;font-size:22px">' +
      Math.round(cmp.similarity) + '%</span> <span style="color:' + c + '">' +
      escapeHTML(lang === 'ru' ? cmp.verdict_ru : cmp.verdict) + '</span></div>';
  } else if (cmp) {
    html += '<div class="hint">' + escapeHTML(lang === 'ru' ? cmp.verdict_ru : cmp.verdict) + '</div>';
  }
  return html;
}

function fingerprintHourRange(hour) {
  const hh = String(hour).padStart(2, '0');
  return hh + ':00-' + hh + ':59 UTC';
}

function renderFingerprintHourSample(panel, hour, transactions, address) {
  panel.hidden = hour == null;
  const list = panel.querySelector('.fp-hour-transactions');
  list.replaceChildren();
  list.scrollTop = 0;
  panel.querySelector('.fp-tx-more')?.remove();
  if (panel.hidden) return;
  const rows = transactions.filter(tx => new Date(tx.timestamp * 1000).getUTCHours() === hour)
    .sort((a, b) => b.timestamp - a.timestamp);
  panel.querySelector('h3').textContent = t('fp_hour_list', fingerprintHourRange(hour), rows.length);
  const empty = panel.querySelector('.fp-hour-empty');
  empty.hidden = rows.length > 0;
  empty.textContent = t('fp_hour_empty');
  const more = document.createElement('button');
  more.type = 'button';
  more.className = 'fp-tx-more';
  let shown = 0;
  function appendPage() {
    const page = document.createDocumentFragment();
    const end = Math.min(shown + 40, rows.length);
    while (shown < end) page.append(fingerprintTransactionRow(rows[shown++], address));
    list.append(page);
    if (shown === rows.length) more.remove();
    else more.textContent = t('fp_more_rows', rows.length - shown);
  }
  if (rows.length > 40) list.after(more);
  more.onclick = () => {
    const first = shown;
    appendPage();
    list.children[first]?.querySelector('button,summary,a')?.focus();
  };
  appendPage();
}

function bindFingerprintHours(chart, cache, previousHour) {
  let fp = cache.fingerprint?.hours ? cache.fingerprint : {hours: Array(24).fill(0), dated_transactions: []};
  let pinTicket = 0;
  const panel = document.getElementById('fp-hour-sample');
  const bars = chart.querySelector('.fp-hour-track').children;
  const detail = chart.nextElementSibling;
  let initialHour = fp.peak_hour_utc ?? 0;
  let selectedHour;
  function selectHour(hour) {
    hour = Math.max(0, Math.min(23, hour));
    if (hour === selectedHour) return;
    if (selectedHour != null) bars[selectedHour].classList.remove('active');
    selectedHour = hour;
    bars[hour].classList.add('active');
    const text = t('fp_hour_count', fingerprintHourRange(hour), fp.hours[hour]);
    detail.textContent = text;
    chart.setAttribute('aria-valuenow', String(hour));
    chart.setAttribute('aria-valuetext', text);
  }
  function selectAtPointer(event) {
    const bounds = chart.getBoundingClientRect();
    if (bounds.width) selectHour(Math.floor((event.clientX - bounds.left) * 24 / bounds.width));
  }
  function displayPinnedHour() {
    for (const [hour, bar] of Array.from(bars).entries()) {
      bar.classList.toggle('pinned', hour === cache.fingerprintHour);
    }
    const hour = cache.fingerprintHour, seq = ++pinTicket;
    if (hour == null || !fp.archive) {
      renderFingerprintHourSample(panel, hour, fp.dated_transactions || [], chart.dataset.address);
      return;
    }
    // Rows belong to this exact snapshot and hour. Discard reads for older selections.
    panel.hidden = false;
    panel.querySelector('h3').textContent = fingerprintHourRange(hour);
    panel.querySelector('.fp-hour-transactions').replaceChildren();
    panel.querySelector('.fp-tx-more')?.remove();
    const state = panel.querySelector('.fp-hour-empty');
    state.hidden = false;
    state.textContent = lang === 'ru' ? 'Читаем сохранённые транзакции…' : 'Reading saved transactions…';
    fullHistory.fingerprintHour(fp.archive, hour).then(rows => {
      if (!chart.isConnected || seq !== pinTicket) return;
      state.textContent = t('fp_hour_empty');
      renderFingerprintHourSample(panel, hour, rows, chart.dataset.address);
    }).catch(error => {
      if (chart.isConnected && seq === pinTicket) { state.hidden = false; state.textContent = error.message; }
    });
  }
  function pinHour(hour) {
    if (hour == null || hour === cache.fingerprintHour) delete cache.fingerprintHour;
    else cache.fingerprintHour = hour;
    displayPinnedHour();
    saveState();
  }
  function dismiss() {
    pinHour(null);
    chart.focus({preventScroll:true});
  }
  panel.querySelector('.fp-hour-dismiss').onclick = dismiss;
  panel.onkeydown = event => {
    if (event.key === 'Escape') { event.preventDefault(); dismiss(); }
  };

  let pressX = null, dragged = false;
  chart.addEventListener('pointermove', event => {
    if (pressX != null && Math.abs(event.clientX - pressX) > 6) dragged = true;
    selectAtPointer(event);
  });
  chart.addEventListener('pointerdown', event => {
    pressX = event.clientX;
    dragged = false;
    selectAtPointer(event);
  });
  chart.addEventListener('pointerup', () => { pressX = null; });
  chart.addEventListener('pointercancel', () => { pressX = null; dragged = true; });
  chart.addEventListener('click', event => {
    if (event.detail && dragged) return;
    if (event.detail) selectAtPointer(event);
    pinHour(selectedHour);
  });
  chart.addEventListener('pointerleave', event => {
    if (event.pointerType !== 'mouse') return;
    if (cache.fingerprintHour != null) selectHour(cache.fingerprintHour);
    else if (document.activeElement !== chart) selectHour(initialHour);
  });
  chart.addEventListener('keydown', event => {
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      if (!event.repeat) pinHour(selectedHour);
      return;
    }
    if (event.key === 'Escape' && !panel.hidden) { event.preventDefault(); dismiss(); return; }
    const values = {ArrowLeft: selectedHour - 1, ArrowRight: selectedHour + 1,
      ArrowDown: selectedHour - 1, ArrowUp: selectedHour + 1, Home: 0, End: 23};
    if (!Object.hasOwn(values, event.key)) return;
    event.preventDefault();
    selectHour(values[event.key]);
  });
  selectHour(previousHour ?? cache.fingerprintHour ?? initialHour);
  displayPinnedHour();
  fullHistory.bindFingerprintSource(chart, cache, source => {
    if (!source) { pinTicket++; return; }
    fp = source;
    const max = Math.max(1, ...fp.hours);
    chart.dataset.sourceId = fp.archive?.id || '';
    const caption = nodeInfoEl.querySelector('.fp-quick-caption');
    if (caption) caption.hidden = !fp.archive;
    for (let hour = 0; hour < bars.length; hour++) {
      bars[hour].classList.remove('active');
      bars[hour].classList.toggle('peak', hour === fp.peak_hour_utc);
      bars[hour].style.setProperty('--bar-height', Math.max(2, Math.round(fp.hours[hour] / max * 38)) + 'px');
    }
    initialHour = fp.peak_hour_utc ?? 0;
    selectedHour = null;
    selectHour(cache.fingerprintHour ?? previousHour ?? initialHour);
    displayPinnedHour();
  });
}

nodeInfoEl.addEventListener('click', e => {
  if (e.target.closest('#fp-compare')) fpCompare();
});

function fpCompare() {
  const other = document.getElementById('fp-cmp')?.value.trim();
  if (other && currentNodeId) runTabRead(currentNodeId, 'compare', other);
}

function profileHtml(p) {
  let html = '<div class="addr">' + escapeHTML(p.address) + '</div>';
  html += analysisCoverageHtml(p.coverage);
  if (p.error) html += '<div class="hint">' + escapeHTML(t('profile_failed', p.error)) + '</div>';
  if (p.ens) html += '<div class="label">ENS: ' + escapeHTML(p.ens) + '</div>';
  html += '<div class="row"><b>' + t('entity') + '</b><span>' + escapeHTML(ent(p.entity_type)) + '</span></div>';
  if (p.age_days) html += '<div class="row"><b>' + t('age') + '</b><span>' + escapeHTML(p.age_days) + ' ' + t('days') + '</span></div>';
  if (p.balance_error) {
    html += '<div class="row"><b>' + t('balance') + '</b><span>' + t('balance_unknown') + '</span></div>';
  } else if (p.balance !== undefined && p.asset) {
    html += '<div class="row"><b>' + t('balance') + '</b><span>' + scanBalance(p) + '</span></div>';
  }
  if (p.timezone_hint) html += '<div class="row"><b>' + t('region') + '</b><span>' + escapeHTML(regionOf(p)) + '</span></div>';
  if (p.first_funder) {
    html += '<div class="row"><b>' + t('funder') + '</b><span style="word-break:break-all">' + escapeHTML(p.first_funder) + '</span></div>';
  }
  if (p.first_funder_name) {
    html += '<div class="row"><b></b><span>' + escapeHTML(p.first_funder_name) + '</span></div>';
  }
  if (p.touchpoints && p.touchpoints.length) {
    html += '<div style="margin-top:8px;color:#7a7a80;font-size:10px">' + t('touchpoints') + '</div>';
    for (const tp of p.touchpoints) {
      html += '<div class="row"><b>' + escapeHTML(categoryLabel(tp.category)) + '</b><span>' + escapeHTML(tp.name) + '</span></div>';
    }
  }
  if (p.signals && p.signals.length) {
    html += '<div style="margin-top:8px;color:#7a7a80;font-size:10px">' + t('signals') + '</div>';
    for (const s of p.signals) {
      const c = s.confidence === 'high' ? '#ff2e2e' : s.confidence === 'medium' ? '#ff8c1a' : '#9dff35';
      html += '<div style="margin:6px 0;font-size:11px;line-height:1.5">' +
        '<span style="color:' + c + ';font-weight:700">[' + escapeHTML(confidenceLabel(s.confidence).toUpperCase()) + ']</span> ' +
        escapeHTML(lang === 'ru' && s.detail_ru ? s.detail_ru : s.detail) + '</div>';
    }
  }
  return html;
}

function categoryLabel(category) {
  if (lang !== 'ru') return category;
  return {exchange:'биржа', service:'сервис', contract:'контракт', mixer:'миксер',
    sanctioned:'санкционная метка', exploit:'связь с эксплойтом', bridge:'мост'}[category] || category;
}

function confidenceLabel(level) {
  return lang === 'ru' ? ({high:'высокая', medium:'средняя', low:'низкая'}[level] || level) : level;
}

// ent - entity type in the active language
function ent(entity) {
  if (lang !== 'ru') return entity || '?';
  return {
    'bot/service': 'бот/сервис', 'human': 'человек', 'unknown': 'неизвестно',
    'collector': 'получатель средств', 'distributor': 'распределитель средств', 'dormant': 'неактивный', 'mixed activity': 'смешанная активность',
    'distributed activity': 'распределённая активность', 'self activity': 'операции с собой'
  }[entity] || entity || '?';
}

// regionOf - region hint in the active language
function regionOf(b) {
  if (lang === 'ru' && b.timezone_hint_ru) return b.timezone_hint_ru;
  return b.timezone_hint;
}

// dossier tab - full report rendered from raw data
function renderDossierTab() {
  const d = currentNodeId && tabCache[currentNodeId] ? tabCache[currentNodeId].dossier : null;
  if (!d || typeof d !== 'object') {
    nodeInfoEl.innerHTML = '<div class="hint">' + t('hint_dossier') + '</div>';
    return;
  }
  nodeInfoEl.innerHTML = dossierHtml(d);
}

function mixerFindingText(finding) {
  if (lang !== 'ru') return finding;
  const flow = /^sample includes transfers (to|from) (.+) \(mixer label\)$/.exec(finding);
  if (flow) return (flow[1] === 'to' ? 'В выборке есть переводы на адрес ' : 'В выборке есть переводы с адреса ') + flow[2] + ' с меткой миксера.';
  const amounts = /^(\d+) transfers share the rounded amount (.+) in the sample$/.exec(finding);
  return amounts ? 'Переводов с одинаковой округлённой суммой ' + amounts[2] + ': ' + amounts[1] + '.' : finding;
}

function dossierHtml(d) {
  const b = d.base || {};
  let html = '<div class="addr">' + escapeHTML(b.address) + '</div>';
  html += analysisCoverageHtml(d.coverage);
  if (b.ens) html += '<div class="label">ENS: ' + escapeHTML(b.ens) + '</div>';
  if (b.entity_type) html += '<div class="row"><b>' + t('entity') + '</b><span>' + escapeHTML(ent(b.entity_type)) + '</span></div>';
  if (b.balance !== undefined && b.asset) {
    html += '<div class="row"><b>' + t('balance') + '</b><span>' + scanBalance(b) + '</span></div>';
  }
  if (b.timezone_hint) html += '<div class="row"><b>' + t('region') + '</b><span>' + escapeHTML(regionOf(b)) + '</span></div>';

  const flows = (title, list) => {
    if (!list || !list.length) return '';
    let h = '<div style="margin-top:8px;color:#7a7a80;font-size:10px">' + title + '</div>';
    for (const f of list) {
      const asset = assetName(f.asset, f.asset_id) + (f.chain ? ' (' + f.chain + ')' : '');
      h += '<div class="row"><b>' + f.total.toFixed(4) + ' ' + escapeHTML(asset) + usd(f.asset, f.total, f.asset_id) + spamFlag(f.asset) + '</b><span style="word-break:break-all">' +
        (f.label ? escapeHTML(f.label) + '<br>' : '') + escapeHTML(f.counterparty || t('unknown_counterparty')) + '</span></div>';
    }
    return h;
  };
  html += flows(t('origin'), d.top_sources);
  html += flows(t('destination'), d.top_dests);
  html += flows(t('unassigned_origin'), d.unattributed_in);
  html += flows(t('unassigned_destination'), d.unattributed_out);

  if (d.mixer_findings && d.mixer_findings.length) {
    html += '<div style="margin-top:8px;color:#ff8c1a;font-size:10px">' + t('laundering') + '</div>';
    for (const m of d.mixer_findings) {
      html += '<div style="margin:6px 0;font-size:11px;line-height:1.5;color:#ff8c1a">' + escapeHTML(mixerFindingText(m)) + '</div>';
    }
  }
  if (d.funding_chain && d.funding_chain.length) {
    html += '<div style="margin-top:8px;color:#ff2e2e;font-size:10px">' + t('fundchain') + '</div>';
    for (const h of d.funding_chain) {
      html += '<div style="margin:5px 0;font-size:11px;line-height:1.5;word-break:break-all">' + t('hop') + ' ' + escapeHTML(h.hop) + ': ' +
        escapeHTML(h.address) +
        (h.label ? ' <span style="color:#ff2e2e;font-weight:700">' + escapeHTML(h.label) + '</span>' : '') + '</div>';
    }
  }
  if (d.social_pivots && d.social_pivots.length) {
    html += '<div style="margin-top:8px;color:#7a7a80;font-size:10px">' + t('pivots') + '</div>' +
      '<div style="font-size:10px;color:#555;margin-bottom:4px">' + t('pivots_hint') + '</div>';
    for (const pv of d.social_pivots) {
      const url = safeExternalURL(pv.url);
      if (url) html += '<div style="margin:4px 0;font-size:11px"><a href="' + escapeHTML(url) + '" target="_blank" rel="noopener noreferrer" style="color:#35d0ff">' + escapeHTML(pv.name) + '</a></div>';
    }
  }
  if (!html.includes('class="row"')) {
    html += '<div style="font-size:11px;color:#555;margin-top:8px">' + t('no_data') + '</div>';
  }
  return html;
}

// risk tab - illicit exposure score with category breakdown
function renderRiskTab() {
  const r = currentNodeId && tabCache[currentNodeId] ? tabCache[currentNodeId].risk : null;
  if (!r || typeof r !== 'object') {
    nodeInfoEl.innerHTML = '<div class="hint">' + t('hint_risk') + '</div>';
    return;
  }
  nodeInfoEl.innerHTML = riskHtml(r);
}

// heldText - why a trace or a risk walk did not look past an address
const HELD_KEYS = {'shared-service': 'held_service', 'read-timeout': 'held_timeout', 'time-budget': 'held_budget'};
function heldText(reason) { return t(HELD_KEYS[reason] || reason); }

function riskColor(score) {
  if (score >= 80) return '#ff2e2e';
  if (score >= 50) return '#ff5533';
  if (score >= 25) return '#ff8c1a';
  if (score >= 5) return '#d7d75c';
  return '#9dff35';
}

function riskHtml(r) {
  const level = lang === 'ru' && r.level_ru ? r.level_ru : r.level;
  const incomplete = r.level === 'INCOMPLETE' || r.verdict === 'INCOMPLETE' || coverageStatus(r.coverage).incomplete;
  const labelBased = r.basis === 'local-label';
  const noScore = !Number.isFinite(r.score) || (incomplete && (r.score === 0 || r.coverage?.succeeded === 0));
  const c = incomplete ? '#ff8c1a' : noScore ? '#9d9da7' : riskColor(r.score);
  const score = noScore ? '-' : r.score;
  let html = '<div class="addr">' + escapeHTML(r.address) + '</div>';
  html += '<div style="display:flex;align-items:baseline;gap:12px;margin:10px 0">' +
    '<span style="font-size:38px;font-weight:800;color:' + c + ';text-shadow:0 0 14px ' + c + '55">' + escapeHTML(score) + '</span>' +
    '<span style="font-size:12px;color:' + c + ';font-weight:700">[ ' + escapeHTML(level) + ' ]</span></div>';
  html += analysisCoverageHtml(r.coverage, 'incomplete_risk', incomplete);
  if (labelBased) html += '<div class="hint" style="color:var(--amber)">' + t('risk_local_label') + '</div>';
  html += '<div class="row"><b>' + t('sources_scanned') + '</b><span>' + escapeHTML(r.sources_scanned) + '</span></div>';
  if (r.categories && Object.keys(r.categories).length) {
    html += '<div style="margin-top:10px;color:#7a7a80;font-size:10px">' + t('exposure_cats') + '</div>';
    for (const cat in r.categories) {
      const w = r.categories[cat];
      const pct = Math.min(100, Math.round(w * 100));
      html += '<div style="margin:6px 0"><div style="display:flex;justify-content:space-between;font-size:11px">' +
        '<span style="color:#d8d8d8">' + escapeHTML(categoryLabel(cat)) + '</span><span style="color:#7a7a80">' + w.toFixed(2) + '</span></div>' +
        '<div style="height:4px;background:#1a1a1e;margin-top:3px"><div style="height:4px;width:' + pct + '%;background:' +
        (COLORS[cat] || '#ff2e2e') + '"></div></div></div>';
    }
  }
  if (r.exposures && r.exposures.length) {
    html += '<div style="margin-top:10px;color:#7a7a80;font-size:10px">' + t('exposures') + '</div>';
    for (const e of r.exposures) {
      const dir = e.direction === 'out' ? '→' : '←';
      const relation = labelBased ? t('local_label') + ' -' : t('hop') + ' ' + escapeHTML(e.hop) + ' ' + dir;
      html += '<div class="finding high" style="margin-top:6px"><span class="sev">' + relation + ' ' + escapeHTML(categoryLabel(e.category)) +
        '</span><br><span class="fdetail">' + escapeHTML(e.address) + '<br>' +
        '<span style="color:#ff8c1a">' + escapeHTML(e.label) + '</span>' +
        (e.amount ? ' - ' + fmtAmt(e.amount) + ' ' + escapeHTML(e.asset) : '') + '</span></div>';
    }
  }
  if (r.not_followed && r.not_followed.length) {
    html += '<div style="margin-top:10px;color:#7a7a80;font-size:10px">' + t('risk_not_examined') + '</div>';
    for (const reason of Object.keys(HELD_KEYS)) {
      const held = r.not_followed.filter(h => h.reason === reason);
      if (!held.length) continue;
      html += '<div class="finding ' + (reason === 'shared-service' ? 'low' : 'medium') + '" style="margin-top:6px"><span class="sev">' +
        escapeHTML(heldText(reason)) + ' · ' + held.length + '</span>';
      for (const h of held) {
        html += '<div class="fdetail" style="margin-top:6px">' + escapeHTML(h.address) +
          (h.why ? '<br><span style="color:#9a9aa2;word-break:normal">' + escapeHTML(h.why) + '</span>' : '') + '</div>';
      }
      html += '</div>';
    }
  }
  return html;
}

// demix tab - tornado cash linkage between deposits and withdrawals
function renderDemixTab() {
  if (selected && !/^0x[\da-f]{40}$/i.test(selected.id)) {
    nodeInfoEl.innerHTML = '<div class="hint">' + t('demix_scope') + '</div>';
    return;
  }
  const d = currentNodeId && tabCache[currentNodeId] ? tabCache[currentNodeId].demix : null;
  if (!d || typeof d !== 'object') {
    nodeInfoEl.innerHTML = '<div class="hint">' + t('hint_demix') + '</div>';
    return;
  }
  nodeInfoEl.innerHTML = demixHtml(d);
  if (d.subject_is_pool && d.pool) {
    window.ChainhoundDemixPool.mount(nodeInfoEl.querySelector('[data-demix-pool]'), {
      address: d.address, block: d.pool.block, lang
    });
  }
  const retry = document.createElement('button');
  retry.type = 'button';
  retry.textContent = t(d.complete ? 'demix_refresh' : 'demix_retry');
  retry.onclick = () => showAnalysis(selected, 'demix');
  nodeInfoEl.append(retry);
}

function mixerWarningText(warning) {
  if (lang !== 'ru') return warning;
  return warning.replace(/^Withdrawal history: /, 'История выводов: ')
    .replace(/^Deposit history: /, 'История депозитов: ')
    .replace(/^Withdrawal (\S+) has no usable timestamp\.$/, 'Для вывода $1 время неизвестно.')
    .replace(/^Candidates for withdrawal (\S+): /, 'Кандидаты для вывода $1: ');
}

function demixHtml(d) {
  let html = '<div class="addr">' + escapeHTML(d.address) + '</div>';
  if (d.subject_is_pool && d.pool) {
    const p = d.pool;
    html += '<h3>' + escapeHTML(p.name) + '</h3>';
    for (const [label, value] of [['demix_denomination', p.denomination_eth + ' ETH'],
      ['demix_balance', p.balance_eth + ' ETH'], ['demix_deposit_count', p.deposit_count],
      ['demix_snapshot', p.block]]) {
      html += '<div class="row"><b>' + t(label) + '</b><span>' + escapeHTML(value) + '</span></div>';
    }
    html += '<p class="hint">' + escapeHTML(lang === 'ru' ? d.note_ru : d.note) + '</p>';
    return html + '<div data-demix-pool></div>';
  }
  const wlist = d.withdrawals || [], dlist = d.deposits || [];
  if (d.complete === false || d.warnings?.length) {
    html += '<p class="hint" style="color:var(--amber)">' + t('demix_partial') + '</p>';
    if (d.warnings?.length) {
      html += '<details><summary>' + t('demix_diagnostics') + '</summary><ul>';
      for (const warning of d.warnings) html += '<li>' + escapeHTML(mixerWarningText(warning)) + '</li>';
      html += '</ul></details>';
    }
  }
  if (!wlist.length && !dlist.length) {
    if (d.complete === true) html += '<p class="hint">' + t('no_mixer_flows') + '</p>';
    return html;
  }
  if (wlist.length) html += '<p class="hint">' + escapeHTML(lang === 'ru' ? d.note_ru : d.note) + '</p>';
  for (const [title, flows] of [['own_deposits', dlist], ['withdrawals', wlist]]) {
    if (!flows.length) continue;
    html += '<section class="demix-flows"><h3>' + t(title) + ' (' + flows.length + ')</h3>';
    for (const row of flows) {
      const url = txExplorerURL('ethereum', row.tx_id);
      const date = new Date(row.timestamp * 1000);
      const time = row.timestamp > 0 && Number.isFinite(date.valueOf())
        ? date.toISOString().slice(0, 19).replace('T', ' ') + ' UTC' : t('time_unknown');
      html += '<article class="demix-flow"><strong>' + escapeHTML(row.amount_exact || fmtAmt(row.amount)) +
        ' ETH</strong><span>' + escapeHTML(row.pool_name) + '</span><time>' + time + '</time>';
      if (url) html += '<a href="' + escapeHTML(url) + '" target="_blank" rel="noopener noreferrer">' + t('demix_tx') + ' ↗</a>';
      if (title === 'withdrawals') {
        html += '<small>' + t('anon_set') + ': ' + escapeHTML(row.anonymity_set) + '</small>';
        if (row.candidates_incomplete) html += '<small>' + t('incomplete_candidates') + '</small>';
        if (row.candidates?.length) {
          html += '<details><summary>' + t('candidates') + '</summary><small>' +
            t('demix_ranked', row.candidates.length, Number(row.anonymity_set)) + '</small><ol>';
          for (const candidate of row.candidates) {
            const weight = Number.isFinite(candidate.timing_weight) ? candidate.timing_weight.toFixed(3) : '-';
            html += '<li><code>' + escapeHTML(candidate.address) + '</code><br><small>' +
              t('timing_weight') + ' ' + weight + ' · ' + Number(candidate.delta_hours).toFixed(1) +
              (lang === 'ru' ? ' ч до вывода' : ' h before withdrawal') + '</small></li>';
          }
          html += '</ol></details>';
        }
      }
      html += '</article>';
    }
    html += '</section>';
  }
  return html;
}

document.querySelectorAll('.tabs .tab').forEach(el => {
  el.onclick = () => {
    const tab = el.dataset.tab;
    if (tab !== 'info' && tab !== 'history' && selected && !tabCache[selected.id]?.[tab]) showAnalysis(selected, tab);
    else showTab(tab);
    if (tab === 'history') saveState();
  };
});

document.getElementById('expand-selected').onclick = () => { if (selected) expandNode(selected); };
document.getElementById('copy-selected').onclick = () => { if (selected) copyAddress(selected.id); };

// panel resize - grab the left edge and pull
const sidebar = document.getElementById('sidebar');
const resizeHandle = document.getElementById('panel-resize');
let resizing = false;
resizeHandle.addEventListener('mousedown', e => {
  resizing = true;
  resizeHandle.classList.add('on');
  e.preventDefault();
});
addEventListener('mousemove', e => {
  if (!resizing) return;
  const w = window.innerWidth - e.clientX;
  sidebar.style.width = Math.max(240, Math.min(window.innerWidth * 0.65, w)) + 'px';
  resize();
});
addEventListener('mouseup', () => {
  resizing = false;
  resizeHandle.classList.remove('on');
});

// csv export - the whole trace as a spreadsheet
document.getElementById('export-csv').onclick = () => {
  if (!nodes.length && !edges.length) {
    showFilteredStatus('nothing_export');
    return;
  }
  const q = v => {
    const text = String(v);
    const prefix = /^[\t\r\n ]*[=+\-@]/.test(text) ? "'" : '';
    return '"' + prefix + text.replace(/"/g, '""') + '"';
  };
  let csv = 'type,from,to,amount,asset,chain,count,label,category,asset_id,tx_id,event_id,timestamp_utc\n';
  for (const e of edges) {
    const amount = /^\d+(\.\d+)?$/.test(e.amount_exact) ? e.amount_exact : e.amount;
    csv += ['edge', q(e.from), q(e.to), amount, q(e.asset), q(e.chain), e.count, '', '', q(e.asset_id || ''), '', '', ''].join(',') + '\n';
  }
  for (const row of visibleUnattributed) {
    const utc = row.timestamp > 0 ? new Date(row.timestamp * 1000).toISOString() : '';
    csv += ['unattributed', '', q(row.to), q(row.amount_exact || row.amount), q(row.asset), q(row.chain), 1,
      '', '', q(row.asset_id || ''), q(row.tx_id || ''), q(row.event_id || ''), q(utc)].join(',') + '\n';
  }
  for (const n of nodes) {
    csv += ['node', q(n.id), '', '', '', q(graphEntities.network(n)), '', q(graphEntities.desc(n).caption || ''), q(graphEntities.desc(n).kind), '', '', '', ''].join(',') + '\n';
  }
  const blob = new Blob([csv], { type: 'text/csv' });
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = 'chainhound-export.csv';
  a.click();
  URL.revokeObjectURL(a.href);
  showStatus('exported');
};

// clear - wipe the whole workspace
document.getElementById('clear-all').onclick = () => {
  connection = null;
  connectionForm.reset();
  renderConnection();
  advanceWorkspace();
  traceRequest?.abort();
  traceRequest = null;
  loading = false;
  document.getElementById('go').disabled = false;
  hideMenu();
  menuNode = null;
  nodes = [];
  edges = [];
  allNodes = nodes;
  allEdges = edges;
  graphRoot = '';
  allUnattributed = [];
  legacyUnattributed = 0;
  graphFilters = {chain: '', asset: '', from: '', to: ''};
  syncFilterControls();
  projectGraph();
  document.dispatchEvent(new Event('chainhound:graph-view'));
  selected = null;
  currentNodeId = null;
  genCounter = 0;
  traceCoverage = null;
  Object.keys(tabCache).forEach(k => delete tabCache[k]);
  dropState();
  renderFindings([]);
  renderCoverage();
  renderGenLegend();
  showTab('info');
  showStatus('cleared');
};

// renderGenLegend - one color chip per expansion wave present on canvas
function renderGenLegend() {
  const el = document.getElementById('gen-legend');
  if (!el) return;
  const gens = [...new Set(nodes.map(n => n.gen || 0))].sort((a, b) => a - b);
  el.innerHTML = gens.map(g =>
    '<span><i style="background:' + GEN_COLORS[g % GEN_COLORS.length] + '"></i><em>' +
    (g === 0 ? t('lg_origin') : t('lg_gen', g)) + '</em></span>'
  ).join('');
}

function renderFindings(list) {
  lastFindings = list;
  if (!list || !list.length) {
    findingsEl.innerHTML = coverageStatus(traceCoverage).incomplete ? '' : '<div class="finding low">' + t(nodes.length ? 'no_patterns' : 'no_trace') + '</div>';
    return;
  }
  const SEV_RU = { high: 'ВЫСОКИЙ', medium: 'СРЕДНИЙ', low: 'НИЗКИЙ' };
  const TYPE_RU = {
    'mixer-exposure': 'адрес миксера',
    'sanctioned-exposure': 'адрес с санкционной меткой',
    'exploit-exposure': 'адрес, связанный с эксплойтом',
    'archived-label': 'метка требует повторной проверки',
    'peel-chain': 'цепочка дробления переводов',
    'equal-amounts': 'одинаковые суммы',
    'common-funder': 'общий источник средств',
    'consolidation': 'консолидация',
    'exchange-exit': 'выход на биржу'
  };
  const scoped = list.filter(f => !f.chain || !graphFilters.chain || f.chain === graphFilters.chain);
  if (!scoped.length) {
    findingsEl.innerHTML = '<div class="hint">' + t('no_patterns') + '</div>';
    return;
  }
  const heading = filtersActive() ? '<div class="hint">' + t('findings_scope') + '</div>' : '';
  findingsEl.innerHTML = heading + scoped.map(f => {
    const sev = lang === 'ru' ? (SEV_RU[f.severity] || f.severity) : f.severity;
    const type = lang === 'ru' ? (TYPE_RU[f.type] || f.type) : String(f.type).replace(/-/g, ' ');
    const detail = lang === 'ru' && f.detail_ru ? f.detail_ru : f.detail;
    const severity = ['high', 'medium', 'low'].includes(f.severity) ? f.severity : '';
    return '<div class="finding ' + severity + '"><span class="sev">' + escapeHTML(sev) +
      ' - ' + escapeHTML(type) + '</span><span class="fdetail">' + escapeHTML(detail) + '</span></div>';
  }).join('');
}

// context menu - right click actions on nodes and canvas
const ctxmenu = document.getElementById('ctxmenu');
let menuNode = null;

const EXPLORERS = {
  bitcoin: 'https://mempool.space/address/',
  solana: 'https://solscan.io/account/',
  tron: 'https://tronscan.org/#/address/',
  ethereum: 'https://etherscan.io/address/',
  bsc: 'https://bscscan.com/address/',
  polygon: 'https://polygonscan.com/address/',
  arbitrum: 'https://arbiscan.io/address/',
  optimism: 'https://optimistic.etherscan.io/address/',
  base: 'https://basescan.org/address/',
  ton: 'https://tonviewer.com/',
  xrp: 'https://livenet.xrpl.org/accounts/',
  litecoin: 'https://blockchair.com/litecoin/address/',
  dogecoin: 'https://blockchair.com/dogecoin/address/',
  'bitcoin-cash': 'https://blockchair.com/bitcoin-cash/address/',
  evm: 'https://etherscan.io/address/'
};
function explorerURL(chain, addr) {
  return Object.hasOwn(EXPLORERS, chain) ? EXPLORERS[chain] + encodeURIComponent(addr) : '';
}

function nodeAt(mx, my) {
  let nearest = null, best = Infinity;
  for (const n of nodes) {
    const [sx, sy] = wts(n.x, n.y);
    const distance = Math.hypot(sx - mx, sy - my);
    if (distance <= graphEntities.nodeRadius(n) + 6 && distance < best) {
      nearest = n; best = distance;
    }
  }
  return nearest;
}

function showMenu(x, y, html) {
  ctxmenu.innerHTML = html;
  ctxmenu.style.display = 'block';
  const wrap = document.getElementById('canvas-wrap');
  const mw = ctxmenu.offsetWidth, mh = ctxmenu.offsetHeight;
  ctxmenu.style.left = Math.max(0, Math.min(x, wrap.clientWidth - mw - 8)) + 'px';
  ctxmenu.style.top = Math.max(0, Math.min(y, wrap.clientHeight - mh - 8)) + 'px';
}
function hideMenu() { ctxmenu.style.display = 'none'; }

canvas.addEventListener('contextmenu', e => {
  e.preventDefault();
  const rect = canvas.getBoundingClientRect();
  const mx = e.clientX - rect.left, my = e.clientY - rect.top;
  menuNode = nodeAt(mx, my);
  if (menuNode) {
    const short = menuNode.id.slice(0, 10) + '...' + menuNode.id.slice(-6);
    showMenu(mx, my,
      '<div class="head">' + escapeHTML(short) + (graphEntities.desc(menuNode).name ? '<br>' + escapeHTML(graphEntities.desc(menuNode).caption) : '') + '</div>' +
      '<div class="item" data-act="expand">' + t('m_expand') + ' <span class="key">' + t('k_deeper') + '</span></div>' +
      '<div class="item" data-act="profile">' + t('m_profile') + ' <span class="key">' + t('k_who') + '</span></div>' +
      '<div class="item" data-act="deanon">' + t('m_deanon') + ' <span class="key">' + t('k_deanon') + '</span></div>' +
      '<div class="item" data-act="risk">' + t('m_risk') + ' <span class="key">' + t('k_risk') + '</span></div>' +
      '<div class="item" data-act="demix">' + t('m_demix') + ' <span class="key">' + t('k_demix') + '</span></div>' +
      '<div class="item" data-act="root">' + t('m_root') + ' <span class="key">' + t('k_root') + '</span></div>' +
      '<div class="sep"></div>' +
      '<div class="item" data-act="copy">' + t('m_copy') + ' <span class="key">' + t('k_copy') + '</span></div>' +
      '<div class="item" data-act="explorer">' + t(graphEntities.network(menuNode) === 'evm' ? 'ethereum_explorer' : 'm_explorer') + ' <span class="key">' + t('k_explorer') + '</span></div>' +
      '<div class="sep"></div>' +
      '<div class="item" data-act="mark-red">' + t('m_mark_red') + ' <span class="key">' + t('k_red') + '</span></div>' +
      '<div class="item" data-act="mark-yellow">' + t('m_mark_yellow') + ' <span class="key">' + t('k_yellow') + '</span></div>' +
      '<div class="item" data-act="unmark">' + t('m_unmark') + ' <span class="key">' + t('k_clear') + '</span></div>'
    );
  } else {
    showMenu(mx, my,
      '<div class="head">' + t('canvas_head') + '</div>' +
      '<div class="item" data-act="fit">' + t('fit') + ' <span class="key">' + t('k_fit') + '</span></div>' +
      '<div class="item" data-act="reset">' + t('reset') + ' <span class="key">' + t('k_reset') + '</span></div>'
    );
  }
});
addEventListener('click', e => {
  if (!ctxmenu.contains(e.target)) hideMenu();
});

async function copyAddress(address) {
  const version = workspaceVersion;
  try {
    await navigator.clipboard.writeText(address);
    if (version === workspaceVersion) showStatus('copied', address.slice(0, 14) + '...');
  } catch (error) {
    if (version === workspaceVersion) showStatus('copied_failed');
  }
}

ctxmenu.addEventListener('click', async e => {
  const item = e.target.closest('.item');
  if (!item) return;
  const act = item.dataset.act;
  hideMenu();
  if (act === 'fit') { fitView(); return; }
  if (act === 'reset') { view.scale = 1; fitView(); return; }
  if (!menuNode) return;
  if (act === 'copy') {
    await copyAddress(menuNode.id);
    return;
  }
  if (act === 'mark-red' || act === 'mark-yellow') {
    menuNode.marked = act === 'mark-red' ? '#ff2e2e' : '#ffd32e';
    showStatus('marked', menuNode.id.slice(0, 14) + '...');
    saveState();
  }
  if (act === 'unmark') {
    menuNode.marked = null;
    showStatus('unmarked', menuNode.id.slice(0, 14) + '...');
    saveState();
  }
  if (act === 'explorer') {
    const url = explorerURL(graphEntities.network(menuNode), menuNode.id);
    if (url) window.open(url, '_blank', 'noopener,noreferrer');
    else showStatus('no_explorer');
  }
  if (act === 'root') {
    document.getElementById('addr').value = menuNode.id;
    runTrace();
  }
  if (act === 'expand') {
    await expandNode(menuNode);
  }
  if (act === 'profile') {
    await showAnalysis(menuNode, 'profile');
  }
  if (act === 'deanon') {
    await showAnalysis(menuNode, 'dossier');
  }
  if (act === 'risk') {
    await showAnalysis(menuNode, 'risk');
  }
  if (act === 'demix') {
    await showAnalysis(menuNode, 'demix');
  }
});

async function readAnalysisStream(url, signal, onProgress) {
  const response = await fetch(url, {signal, headers: {Accept: 'application/x-ndjson'}, cache: 'no-store'});
  if (!response.ok || !response.headers.get('Content-Type')?.includes('application/x-ndjson')) {
    const data = await response.json();
    if (!response.ok || data.error) throw new Error(data.error || 'HTTP ' + response.status);
    return data;
  }
  const followup = Number(response.headers.get('X-Chainhound-Fingerprint-Units'));
  const reader = response.body.getReader(), decoder = new TextDecoder();
  let buffered = '', report;
  try {
    while (true) {
      const {done, value} = await reader.read();
      buffered += decoder.decode(value, {stream: !done});
      const lines = buffered.split('\n');
      buffered = lines.pop();
      if (done && buffered.trim()) lines.push(buffered);
      for (const line of lines) {
        if (!line.trim()) continue;
        const event = JSON.parse(line);
        if (event.error) throw new Error(event.error);
        if (event.progress) {
          if (Number.isSafeInteger(followup) && followup > 0) event.progress.followup_total = followup;
          onProgress(event.progress);
        }
        if (event.report) report = event.report;
      }
      if (done) break;
    }
  } finally {
    reader.releaseLock();
  }
  if (!report) throw new Error(lang === 'ru' ? 'Соединение прервалось до получения результата' : 'Connection closed before the report arrived');
  return report;
}

function advanceWorkspace() {
  workspaceVersion++;
  for (const request of pendingAnalysis.values()) request.controller?.abort();
  pendingAnalysis.clear();
  analysisErrors.clear();
}

async function showAnalysis(node, tab) {
  if (traceRequest) return;
  closeEdge();
  selected = node;
  currentNodeId = node.id;
  if (tab === 'demix' && !/^0x[\da-f]{40}$/i.test(node.id)) {
    showTab(tab);
    return;
  }
  const reading = runTabRead(node.id, tab);
  showTab(tab);
  await reading;
}

// expandNode - pull one more hop from this node into the live graph
const pendingExpansions = new Set();
async function expandNode(node) {
  if (connection || traceRequest || pendingExpansions.has(node)) return;
  const version = workspaceVersion;
  pendingExpansions.add(node);
  selected = node;
  renderNodeInfo(node);
  showStatus('expanding', node.id.slice(0, 14));
  try {
    const params = new URLSearchParams({address: node.id, depth: '1', max: '25', lang});
    const networks = new Set();
    if (node.chain && node.chain !== 'evm') networks.add(node.chain);
    for (const row of [...allEdges, ...allUnattributed]) {
      if ((row.from === node.id || row.to === node.id) && row.chain) networks.add(row.chain);
    }
    const chain = graphFilters.chain || (networks.size === 1 ? networks.values().next().value : '');
    if (chain) params.set('chain', chain);
    const data = await fetchJSON('/api/trace?' + params);
    if (version !== workspaceVersion) return;
    if (data.error) throw new Error(data.error);
    const coverage = data.graph.coverage;
    if (coverage) traceCoverage = mergeTraceCoverage(traceCoverage, coverage);
    mergeGraph(data.graph, node);
    const findings = new Map();
    for (const f of [...(lastFindings || []), ...(data.findings || [])]) {
      findings.set(JSON.stringify([f.type, f.severity, f.detail]), f);
    }
    renderFindings(Array.from(findings.values()));
    renderCoverage();
    if (selected === node && currentTab === 'info') renderInfoTab();
    saveState();
    showTraceStatus('expanded', node.id.slice(0, 10));
  } catch (error) {
    if (version === workspaceVersion) showStatus('expand_failed', error.message);
  } finally {
    pendingExpansions.delete(node);
  }
}

function coversEdgeSnapshot(incoming, existing) {
  const oldIDs = existing.tx_ids || [], newIDs = incoming.tx_ids || [];
  if (oldIDs.length !== existing.count || newIDs.length !== incoming.count || !oldIDs.length) return false;
  const available = new Map();
  for (const id of newIDs) available.set(id, (available.get(id) || 0) + 1);
  for (const id of oldIDs) {
    const count = available.get(id) || 0;
    if (!count) return false;
    available.set(id, count - 1);
  }
  return true;
}

function connectionMovementEdge(row) {
  return edges.find(edge => edge.from === row.from && edge.to === row.to && edge.chain === row.chain &&
    edge.transfers?.some(event => transferSampleKey(event) === transferSampleKey(row)));
}

function showHistoryTransfer(row, siblings = [row]) {
  const anchor = selected;
  if (!anchor || !row.from || !row.to) return false;
  if (connection) {
    const edge = connectionMovementEdge(row);
    if (!edge) return false;
    openEdge(edge, true, row);
    return true;
  }
  const {job, ...transfer} = row;
  const {from, to, amount, asset, chain, asset_id} = transfer;
  const matching = siblings.filter(event => event.from === from && event.to === to && event.chain === chain &&
    (event.asset_id || event.asset) === (asset_id || asset));
  const edge = aggregateEdge({from, to, amount, asset, chain, asset_id}, matching);
  const endpoints = {
    [from]: {chain, depth:1, inbound:0, outbound:amount},
    [to]: {chain, depth:1, inbound:amount, outbound:0}
  };
  const before = JSON.stringify(graphFilters);
  if (graphFilters.chain && graphFilters.chain !== chain) graphFilters.chain = chain;
  if (graphFilters.asset && graphFilters.asset !== filterAssetKey(transfer)) graphFilters.asset = filterAssetKey(transfer);
  const day = transfer.timestamp > 0 ? new Date(transfer.timestamp * 1000).toISOString().slice(0, 10) : '';
  if (graphFilters.from && (!day || day < graphFilters.from)) graphFilters.from = day;
  if (graphFilters.to && (!day || day > graphFilters.to)) graphFilters.to = day;
  mergeGraph({nodes:endpoints, edges:[edge]}, anchor);
  const flow = edges.find(e => e.from === from && e.to === to && e.chain === chain && (e.asset_id || e.asset) === (asset_id || asset));
  if (!flow) return false;
  fitView(nodes.filter(n => n.id === from || n.id === to));
  openEdge(flow, true, transfer);
  renderCoverage();
  const adjusted = before !== JSON.stringify(graphFilters);
  showStatusMessage(() => t('history_shown', apiNetworkName(chain)) + (adjusted ? ' · ' + t('history_filter_adjusted') : ''));
  canvas.scrollIntoView({block:'nearest', inline:'nearest'});
  saveState();
  return true;
}

// mergeGraph - fuse a one-hop subgraph into the current canvas state
function mergeGraph(g, around) {
  if (!g || !g.nodes) return;
  nodes = allNodes;
  edges = allEdges;
  const have = new Map(nodes.map(n => [n.id, n]));
  const newGeneration = genCounter + 1;
  const previousNodeCount = nodes.length;
  for (const id in g.nodes) {
    const n = g.nodes[id];
    if (have.has(id)) {
      const existing = have.get(id);
      if (n.attributions) existing.attributions = {...existing.attributions, ...n.attributions};
      if (existing === around) [existing.not_followed, existing.not_followed_why] = [n.not_followed, n.not_followed_why];
      continue;
    }
    const node = {
      id: id, label: n.label, category: n.category, attributions: n.attributions,
      not_followed: n.not_followed, not_followed_why: n.not_followed_why,
      depth: around.depth + n.depth, outbound: n.outbound, inbound: n.inbound, chain: n.chain,
      gen: newGeneration, lx: undefined, x: around.x, y: around.y,
      r: 5 + Math.min(7, Math.log10(1 + n.inbound + n.outbound) * 2)
    };
    nodes.push(node);
    have.set(node.id, node);
  }
  // Overlapping aggregates may contain the same transactions. Never add their totals.
  const edgeKey = e => JSON.stringify([e.from, e.to, e.chain, e.asset_id || e.asset]);
  const haveEdge = new Map(edges.map((e, i) => [edgeKey(e), i]));
  for (const e of (g.edges || [])) {
    const key = edgeKey(e);
    const index = haveEdge.get(key);
    if (index === undefined) {
      haveEdge.set(key, edges.length);
      edges.push(e);
    } else if (Array.isArray(e.transfers) && Array.isArray(edges[index].transfers)) {
      edges[index] = aggregateEdge(e, mergeTransferSamples(edges[index].transfers, e.transfers));
    } else if (coversEdgeSnapshot(e, edges[index])) {
      edges[index] = e;
    } else if (Array.isArray(e.transfers) && !Array.isArray(edges[index].transfers)) {
      // Retain known events without counting them twice in an older aggregate.
      edges[index].known_transfers = mergeTransferSamples(edges[index].known_transfers || [], e.transfers);
    }
  }
  if (nodes.length > previousNodeCount) {
    genCounter = newGeneration;
    assignLayers();
    relayout();
  }
  allUnattributed = mergeTransferSamples(allUnattributed, g.unattributed || []);
  syncFilterControls();
  projectGraph();
  renderGenLegend();
  document.dispatchEvent(new Event('chainhound:graph-view'));
}
// restore last session only after every variable exists
if (caseView) {
  openSavedMovement(caseParams);
} else {
  loadState();
  fullHistory.restoreRunning();
}
