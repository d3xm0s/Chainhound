// A histogram row represents one transaction. Graph and case actions target one movement.
function fingerprintTransactionRow(tx, address) {
  const row = document.createElement('li');
  row.dataset.chain = tx.chain;
  row.dataset.txId = tx.tx_id;

  const meta = document.createElement('div');
  meta.className = 'fp-tx-meta';
  const stamp = document.createElement('time');
  stamp.dateTime = new Date(tx.timestamp * 1000).toISOString();
  stamp.textContent = stamp.dateTime.slice(0, 19).replace('T', ' ') + ' UTC';
  const network = document.createElement('span');
  network.className = 'fp-tx-chain';
  network.textContent = apiNetworkName(tx.chain);
  meta.append(stamp, network);
  row.append(meta);

  const url = txExplorerURL(tx.chain, tx.tx_id);
  const hash = document.createElement(url ? 'a' : 'span');
  hash.className = 'fp-tx-hash';
  hash.textContent = tx.tx_id;
  if (url) {
    hash.href = url;
    hash.target = '_blank';
    hash.rel = 'noopener noreferrer';
  }

  if (tx.transfers?.length === 1 && tx.transfers[0].from && tx.transfers[0].to) {
    const transfer = tx.transfers[0];
    const line = document.createElement('div');
    line.className = 'fp-tx-line';
    line.append(fingerprintAmount(transfer, address), fingerprintGraphButton(transfer));
    row.append(line, hash);
    return row;
  }

  const details = document.createElement('details');
  details.className = 'fp-tx-expand';
  const summary = document.createElement('summary');
  summary.textContent = tx.archive ? t('fp_load_movements') : t('fp_move_count', tx.transfers?.length || 0);
  const movements = document.createElement('div');
  movements.className = 'fp-tx-movements';
  details.append(summary, movements);
  row.append(details, hash);
  let loading = false;
  details.ontoggle = async () => {
    if (!details.open || loading || movements.dataset.ready) return;
    loading = true;
    movements.setAttribute('aria-busy', 'true');
    movements.textContent = t('fp_loading_moves');
    try {
      const events = tx.archive ? await fullHistory.fingerprintTransfers(tx.archive, tx.chain, tx.tx_id) : tx.transfers;
      if (!details.isConnected) return;
      movements.replaceChildren();
      if (!events?.length) movements.textContent = t('fp_no_moves');
      for (const transfer of numberedMovements(events || [])) {
        const card = document.createElement('article');
        card.className = 'fp-tx-movement';
        card.append(fingerprintAmount(transfer, address));
        const route = document.createElement('dl');
        route.className = 'edge-route';
        for (const [label, value] of [['flow_from', transfer.from], ['flow_to', transfer.to]]) {
          const term = document.createElement('dt'), data = document.createElement('dd');
          term.textContent = t(label);
          data.textContent = value || t('fp_unknown_endpoint');
          route.append(term, data);
        }
        card.append(route);
        const id = transfer.event_id || (transfer.occurrence > 1 ? t('fp_occurrence', transfer.occurrence) : '');
        if (id) {
          const text = document.createElement('small');
          text.className = 'event-meta';
          text.textContent = id;
          card.append(text);
        }
        const actions = document.createElement('div');
        actions.className = 'fp-tx-actions';
        if (transfer.from && transfer.to) actions.append(fingerprintGraphButton(transfer, events));
        if (typeof window.chainhoundCaseButton === 'function') actions.append(window.chainhoundCaseButton(transfer, lang));
        card.append(actions);
        movements.append(card);
      }
      movements.dataset.ready = '1';
    } catch (error) {
      movements.textContent = error.message || t('fp_moves_retry');
    } finally {
      movements.removeAttribute('aria-busy');
      loading = false;
    }
  };
  return row;
}

// Unindexed, otherwise identical movements retain their observed order in the sample.
function numberedMovements(events) {
  const occurrences = new Map();
  return events.map(event => {
    if (event.event_id) return event;
    const key = transferSampleKey(event);
    const occurrence = (occurrences.get(key) || 0) + 1;
    occurrences.set(key, occurrence);
    return {...event, occurrence};
  });
}

function fingerprintAmount(transfer, address) {
  const line = document.createElement('span');
  line.className = 'fp-tx-amount';
  const direction = transfer.from === transfer.to ? 'self' : transfer.from === address ? 'out' : 'in';
  const label = document.createElement('small');
  label.dataset.direction = direction;
  label.textContent = t('fp_dir_' + direction);
  line.append(label, document.createTextNode((transfer.amount_exact || String(transfer.amount)) + ' ' + transfer.asset));
  return line;
}

function fingerprintGraphButton(transfer, siblings = [transfer]) {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'fp-to-graph';
  button.textContent = t('fp_to_graph');
  button.setAttribute('aria-controls', 'edge-card');
  if (connection && !connectionMovementEdge(transfer)) {
    button.disabled = true;
    button.textContent = t('fp_outside_path');
    return button;
  }
  button.onclick = () => {
    if (showHistoryTransfer(transfer, siblings)) {
      fingerprintGraphOrigin = {button, address: currentNodeId, chain: transfer.chain, tx: transfer.tx_id};
      document.getElementById('edge-close').textContent = t('fp_back_hour');
    }
  };
  return button;
}

async function openSavedMovement(params) {
  const caseID = params.get('case'), id = params.get('movement');
  showStatus('fp_loading_moves');
  try {
    if (!/^[a-z0-9-]+$/.test(caseID) || !/^[0-9a-f]{32}$/.test(id)) return showStatus('fp_missing_saved');
    const record = await fetchJSON('/api/v1/cases/' + encodeURIComponent(caseID));
    const tx = record.case?.movements?.find(item => item.id === id);
    if (!tx?.from || !tx.to) return showStatus('fp_missing_saved');
    const points = {};
    for (const [i, address] of [tx.from, tx.to].entries()) {
      points[address] ??= {address, chain:tx.chain, depth:i, inbound:0, outbound:0};
    }
    points[tx.from].outbound += tx.amount;
    points[tx.to].inbound += tx.amount;
    buildGraph({root:tx.from, nodes:points, edges:[aggregateEdge(tx, [tx])]});
    openEdge(edges[0], true, tx);
    showStatusMessage(() => t('fp_saved_move') + ' · ' + apiNetworkName(tx.chain));
  } catch (error) {
    showStatus('request_failed', error.message);
  }
}
