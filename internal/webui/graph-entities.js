// The canvas, directory and inspector share the same symbols and evidence.
const graphEntities = (() => {
  const kinds = {
    wallet:   {en:'Wallet - address',ru:'Кошелёк - адрес',color:'#bcc8d9',bg:'#1b222d',shape:'tile',path:'M4 8V6.5Q4 5 5.5 5L16 3.5V7 M4 7H18Q20 7 20 9V17Q20 19 18 19H6Q4 19 4 17Z M20 10.5H15Q12 13 15 15.5H20 M16.2 13h.2'},
    exchange: {en:'Exchange',ru:'Биржа',color:'#55d7ef',bg:'#0c2933',shape:'hex',path:'M4 8H18 M14 4l4 4-4 4 M20 16H6 M10 12l-4 4 4 4'},
    bot:      {en:'Bot',ru:'Бот',color:'#bc9df8',bg:'#271d38',shape:'tile',path:'M12 3v4 M10 3h4 M6 8h12q1 0 1 1v8q0 1-1 1H6q-1 0-1-1V9q0-1 1-1Z M2.5 11v4 M21.5 11v4 M8.5 11.5v2 M15.5 11.5v2 M10 16h4'},
    person:   {en:'Person',ru:'Человек',color:'#ecc087',bg:'#30261d',shape:'round',path:'M15.6 8.2a3.6 3.6 0 1 1-7.2 0 3.6 3.6 0 1 1 7.2 0 M4.7 19q.8-5.2 7.3-5.2t7.3 5.2'},
    attacker: {en:'Attacker',ru:'Злоумышленник',color:'#ff8386',bg:'#361c25',shape:'shield',path:'M12 4l7 8-2 5-5 3-5-3-2-5Z M6 12q6-3 12 0 M8.3 13.6l2.2 1 M15.7 13.6l-2.2 1'},
    contract: {en:'Contract',ru:'Контракт',color:'#8faefb',bg:'#1c253c',shape:'tile',path:'M6 3.8h8l4 4V20H6Z M14 4v5h4 M10 11l-2 3 2 3 M14 11l2 3-2 3'},
    mixer: {en:'Mixer',ru:'Миксер',color:'#ffc472',bg:'#35291c',shape:'hex',
    path:'M3 7h3c4 0 6 10 11 10h4 M18 14l3 3-3 3 M3 17h3c1.8 0 3.1-1.6 4.3-3.5 M13.6 9.5C15 7.5 16.1 7 18 7h3 M18 4l3 3-3 3'},
    service:  {en:'Service',ru:'Сервис',color:'#7edbc2',bg:'#15302b',shape:'hex',path:'M8.5 9.5l7-3 M8.5 12.5l7 4 M8.5 11a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0 M20 5.5a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0 M20 18a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0'}
  };
  const plates = {
    tile:'M6 1H18Q23 1 23 6V18Q23 23 18 23H6Q1 23 1 18V6Q1 1 6 1Z',
    hex:'M12 .6L22.3 6.2V17.8L12 23.4L1.7 17.8V6.2Z',
    round:'M23 12a11 11 0 1 1-22 0 11 11 0 1 1 22 0',
    shield:'M12 .7l10 3.6v7.1q0 6.6-10 12-10-5.4-10-12V4.3Z'
  };
  const tilePaths = Object.fromEntries(Object.entries(plates).map(([k,p]) => [k,new Path2D(p)]));
  // chain badges - brand colors of every supported network, shown on the node corner
  const CHAIN_BADGE = {
    ethereum: ['ETH', '#627eea'], bsc: ['BNB', '#f0b90b'], polygon: ['POL', '#8247e5'],
    arbitrum: ['ARB', '#28a0f0'], optimism: ['OP', '#ff0420'], base: ['BASE', '#0052ff'],
    bitcoin: ['BTC', '#f7931a'], solana: ['SOL', '#9945ff'], tron: ['TRX', '#e01c24'],
    ton: ['TON', '#0098ea'], xrp: ['XRP', '#5c6874'], litecoin: ['LTC', '#345d9d'],
    dogecoin: ['DOGE', '#c2a633'], 'bitcoin-cash': ['BCH', '#0ac18e']
  };
  for (const item of Object.values(kinds)) item.stroke = new Path2D(item.path);
  const riskBadge = 'M19.2 .3l4.5 7.4h-9Z';
  const badgePath = new Path2D(riskBadge);
  const catalog = JSON.parse(document.getElementById('graph-attributions').textContent);
  const copy = (en,ru) => lang === 'ru' ? ru : en;
  const localName = kind => kinds[kind][lang];
  const fallback = {kind:'wallet', icon:'wallet', name:'', scopes:[], records:[], mixed:false};
  const descriptors = new WeakMap();
  let hovered = null, labelCache = null;
  const id = name => document.getElementById(name);
  const desc = n => descriptors.get(n) || fallback;
  const color = n => kinds[desc(n).icon].color;
  const network = n => graphFilters.chain || (desc(n).scopes.length === 1 ? desc(n).scopes[0] : n.chain);
  const riskLabels = {mixer: ['Mixer','Миксер'], sanctioned:['Sanctions listing','Санкционный список']};
  const nodeRadius = n => Math.min(23, Math.max(nodes.length > 30 && view.scale < .42 ? 8 : 12, (11 + n.r * .43) * Math.sqrt(view.scale)));

  const iconFor = (kind, risk) => risk === 'mixer' ? 'mixer' : kind;
  function symbol(icon, risk) {
    const k = kinds[icon];
    const badge = risk === 'sanctioned'
      ? '<path d="' + riskBadge + '" fill="#ff858a" stroke="#101319" stroke-width="1"/>'
      : '';
    return '<svg aria-hidden="true" viewBox="0 0 24 24" width="24" height="24" fill="none"><path d="' + plates[k.shape] +
      '" fill="' + k.bg + '" stroke="' + k.color + '" stroke-width=".9"/><path d="' + k.path + '" transform="translate(3 3) scale(.75)" stroke="' +
      k.color + '" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/>' + badge + '</svg>';
  }

  function factOnChain(n, chain) {
    const row = catalog[chain]?.[n.id] || n.attributions?.[chain];
    return row && Object.hasOwn(kinds,row.kind) && row.name && safeExternalURL(row.source_url) ? row : null;
  }
  function observedNetworks(graphNodes, graphEdges, unattributed) {
    const networks = new Map(graphNodes.map(n => [n.id, new Set()]));
    for (const e of [...graphEdges, ...unattributed]) {
      if (e.chain && e.chain !== 'evm') {
        networks.get(e.from)?.add(e.chain);
        networks.get(e.to)?.add(e.chain);
      }
    }
    for (const n of graphNodes) {
      const seen = networks.get(n.id);
      if (!seen.size && n.chain && n.chain !== 'evm') seen.add(n.chain);
    }
    return networks;
  }

  // Older sessions grouped several different findings under "mixer-exposure".
  function restoreFindings(findings, graphNodes, graphEdges, unattributed, root) {
    if (!findings.some(f => !f.chain && ['mixer-exposure','exchange-exit'].includes(f.type))) return findings;
    const networks = observedNetworks(graphNodes, graphEdges, unattributed);
    const byAddress = new Map(graphNodes.map(n => [n.id,n]));
    return findings.flatMap(f => {
      if (f.chain || !['mixer-exposure','exchange-exit'].includes(f.type)) return [f];
      const detail = f.detail || '';
      const address = detail.startsWith('root address ') ? root : detail.split(/\s+/).find(word => byAddress.has(word));
      const n = byAddress.get(address);
      const revised = [];
      for (const chain of networks.get(address) || []) {
        const fact = factOnChain(n, chain);
        if (!fact) continue;
        const isExit = f.type === 'exchange-exit';
        if (isExit ? fact.kind !== 'exchange' : !fact.risk_category) continue;
        if (isExit && (!graphEdges.some(e => e.to === address && e.chain === chain) || graphEdges.some(e => e.from === address && e.chain === chain))) continue;
        const text = address + ' · ' + apiNetworkName(chain) + ' · ' + fact.name;
        revised.push({...f, address, chain, type:isExit ? f.type : fact.risk_category + '-exposure', detail:text, detail_ru:text});
      }
      return revised.length ? revised : [{severity:'low',type:'archived-label',
        detail:'Trace again to verify a label from the saved graph.',
        detail_ru:'Повторите трассировку для проверки старой метки.'}];
    });
  }
  function refresh() {
    const networks = observedNetworks(nodes, edges, visibleUnattributed);
    for (const n of nodes) {
      const seen = networks.get(n.id);
      const scopes = graphFilters.chain ? [graphFilters.chain] : [...seen].sort();
      const records = [];
      for (const chain of scopes) {
        const record = factOnChain(n,chain);
        if (record) {
          records.push({...record, chain});
        }
      }
      const first = records[0];
      const mixed = records.some(row => row.kind !== first.kind || row.name !== first.name);
      const kind = first && !mixed ? first.kind : 'wallet';
      const name = mixed ? copy('Multiple labels','Разные метки') : first?.name || '';
      const tag = scopes.length > 1 && !mixed && records.length > 0 && records.length < scopes.length ?
        ' · ' + records.map(row => apiNetworkName(row.chain)).join(', ') : '';
      const risk = !mixed && first && Object.hasOwn(riskLabels, first.risk_category) &&
        records.every(row => row.risk_category === first.risk_category) ? first.risk_category : '';
      descriptors.set(n, {kind, icon:iconFor(kind,risk), name, caption:name + tag, mixed, scopes, records, risk});
    }
    hovered = null;
    labelCache = null;
    id('entity-toggle').hidden = !nodes.length;
    id('entity-toggle').textContent = copy('Nodes','Узлы') + ' · ' + nodes.length;
    id('canvas-wrap').classList.toggle('has-entities', nodes.length > 0);
    paintLegend();
    if (id('entity-directory').open) renderDirectory();
    inspect(selected,currentTab);
  }

  function drawNode(n, sx, sy, radius, onFlow) {
    const d = desc(n), k = kinds[d.icon];
    ctx.save();
    ctx.translate(sx,sy);
    if (onFlow || n === selected && !inspectedEdge || n === hovered) {
      ctx.strokeStyle = onFlow ? '#73dfff' : n === selected ? '#f0f3fa' : k.color;
      ctx.lineWidth = n === hovered ? 1 : 1.7;
      ctx.beginPath(); ctx.arc(0,0,radius + 3,0,2*Math.PI); ctx.stroke();
    }
    if (n.depth === 0 || n.gen || n.marked) {
      ctx.strokeStyle = n.marked || GEN_COLORS[(n.gen || 0) % GEN_COLORS.length];
      ctx.lineWidth = n.marked ? 2.5 : 1.2;
      ctx.beginPath();
      ctx.arc(0,0,radius + 6, n.marked ? 0 : -Math.PI*.8, n.marked ? 2*Math.PI : -Math.PI*.2);
      ctx.stroke();
    }
    ctx.scale(radius/12,radius/12); ctx.translate(-12,-12);
    ctx.fillStyle = k.bg; ctx.fill(tilePaths[k.shape]);
    ctx.strokeStyle = k.color; ctx.lineWidth = 1.1; ctx.stroke(tilePaths[k.shape]);
    ctx.save(); ctx.translate(3,3); ctx.scale(.75,.75);
    ctx.lineCap = 'round'; ctx.lineJoin = 'round'; ctx.lineWidth = 1.9;
    ctx.stroke(k.stroke);
    ctx.restore();
    if (d.risk === 'sanctioned') {
      ctx.fillStyle = '#ff858a'; ctx.strokeStyle = '#101319'; ctx.lineWidth = 1;
      ctx.fill(badgePath); ctx.stroke(badgePath);
    }
    ctx.restore();
    // chain badge - which network this wallet lives on
    const meta = CHAIN_BADGE[n.chain];
    if (meta) {
      const [code, color] = meta;
      const br = Math.max(5.5, radius * 0.42);
      const bx = sx + radius * 0.78, by = sy - radius * 0.78;
      ctx.fillStyle = color;
      ctx.strokeStyle = '#0b0d10';
      ctx.lineWidth = 1;
      ctx.beginPath();
      ctx.arc(bx, by, br, 0, 2 * Math.PI);
      ctx.fill();
      ctx.stroke();
      ctx.fillStyle = '#fff';
      ctx.font = 'bold ' + Math.max(4.5, br * 0.62) + 'px "JetBrains Mono", monospace';
      ctx.textAlign = 'center';
      ctx.textBaseline = 'middle';
      ctx.fillText(code, bx, by);
      ctx.textAlign = 'left';
      ctx.textBaseline = 'alphabetic';
    }
  }

  function labelPositions() {
    const key = [view.x,view.y,view.scale,canvas.clientWidth,canvas.clientHeight,selected,inspectedEdge,hovered,dragNode?.x,dragNode?.y];
    if (labelCache && key.every((v,i) => labelCache.key[i] === v)) return labelCache.rows;
    const rows = [], obstacles = new Map();
    // Only check nearby labels when positioning a dense graph.
    function cells(box,fn) {
      for (let x=Math.floor(box.x/96); x<=Math.floor((box.x+box.w)/96); x++) {
        for (let y=Math.floor(box.y/64); y<=Math.floor((box.y+box.h)/64); y++) {
          if (fn(x + ',' + y)) return true;
        }
      }
      return false;
    }
    function reserve(box) {
      cells(box,k => {
        if (!obstacles.has(k)) obstacles.set(k,[]);
        obstacles.get(k).push(box);
      });
    }
    function hits(box) {
      return cells(box,k => obstacles.get(k)?.some(b => box.x < b.x+b.w && box.x+box.w > b.x && box.y < b.y+b.h && box.y+box.h > b.y));
    }
    const candidates = [];
    for (const n of nodes) {
      const [x,y] = wts(n.x,n.y), r = nodeRadius(n);
      if (x < -r || x > canvas.clientWidth+r || y < -r || y > canvas.clientHeight+r) continue;
      const onFlow = inspectedEdge && (n.id === inspectedEdge.from || n.id === inspectedEdge.to);
      if (inspectedEdge && !onFlow) continue;
      reserve({x:x-r-2,y:y-r-2,w:2*r+4,h:2*r+4});
      const priority = n === hovered ? 5 : n === selected || onFlow ? 4 : n.depth === 0 ? 3 : desc(n).name ? 2 : 1;
      candidates.push({n,x,y,r,priority});
    }
    candidates.sort((a,b) => b.priority - a.priority);
    for (const {n,x,y,r,priority} of candidates) {
      const d = desc(n), mid = Math.ceil(n.id.length/2), top = n.id.slice(0,mid), bottom = n.id.slice(mid);
      ctx.font = '10px monospace';
      let width = Math.max(ctx.measureText(top).width,ctx.measureText(bottom).width);
      if (d.name) {
        ctx.font = '600 11px monospace'; width = Math.max(width,ctx.measureText(d.caption).width);
      }
      const w = Math.min(canvas.clientWidth-8,width+10), h = d.name ? 43 : 30;
      if (w < 1) continue;
      const anchors = [[x-w/2,y+r+6],[x-w/2,y-r-h-6],[x+r+7,y-h/2],[x-r-w-7,y-h/2]];
      const boxes = anchors.map(([left,top]) => ({x:Math.max(3,Math.min(left,canvas.clientWidth-w-3)), y:top,w,h}));
      const valid = boxes.filter(b => b.y >= 0 && b.y+h < canvas.clientHeight);
      const box = valid.find(b => !hits(b)) || (priority >= 2 ? valid[0] : null);
      if (!box) continue;
      reserve(box); rows.push({box,d,top,bottom,priority});
    }
    labelCache = {key,rows};
    return rows;
  }
  function drawLabels() {
    ctx.save();
    ctx.textAlign = 'center';
    const rows = labelPositions();
    for (let i=rows.length-1;i>=0;i--) {
      const {box,d,top,bottom,priority} = rows[i];
      const center = box.x + box.w/2;
      ctx.fillStyle = priority > 1 ? '#0d1118ef' : '#090b10d7';
      ctx.fillRect(box.x,box.y,box.w,box.h);
      let baseline = box.y+12;
      if (d.name) {
        ctx.font = '600 11px monospace'; ctx.fillStyle = kinds[d.icon].color;
        ctx.fillText(d.caption,center,baseline,box.w-6); baseline += 13;
      }
      ctx.font = '10px monospace'; ctx.fillStyle = priority > 2 ? '#e1e6ee' : '#aeb8c8';
      ctx.fillText(top,center,baseline,box.w-6); ctx.fillText(bottom,center,baseline+12,box.w-6);
    }
    ctx.restore();
  }

  const exampleAddresses = [
    '0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc',
    '0x098b716b8aaf21512996dc57eb0615e2383e2f96'
  ];
  function exampleCard(address) {
    const fact = catalog.ethereum?.[address];
    if (!fact) return '';
    const risk = fact.risk_category;
    const icon = iconFor(fact.kind, risk);
    return '<article class="entity-example" data-symbol="' + icon + '"><div class="entity-head">' +
      symbol(icon, risk) + '<div><strong>' + escapeHTML(fact.name) + '</strong><p>' + escapeHTML(roleName(fact.kind, icon)) +
      '</p></div></div><div class="entity-address">' + address + '</div><div class="example-links">' +
      '<a href="/?address=' + address + '&amp;chain=ethereum">' + copy('Open graph','Открыть граф') + '</a>' +
      '<a href="' + escapeHTML(safeExternalURL(fact.source_url)) + '" target="_blank" rel="noopener noreferrer">' +
      escapeHTML(fact.source) + ' ↗</a></div></article>';
  }
  function roleName(kind, icon) {
    return icon === kind ? localName(kind) : localName(icon) + ' · ' + localName(kind);
  }
  let legendLang;
  function paintLegend() {
    if (legendLang === lang) return;
    legendLang = lang;
    id('entity-example-title').textContent = copy('Ethereum examples','Примеры узлов в Ethereum');
    id('entity-example-list').innerHTML = exampleAddresses.map(exampleCard).join('');
    const legend = id('entity-legend');
    legend.innerHTML = Object.keys(kinds).map(kind => '<span>' + symbol(kind) + '<span>' + escapeHTML(localName(kind)) + '</span></span>').join('');
  }
  let lastInspected = null;
  function inspect(n, tab) {
    const panel = id('entity-inspector');
    panel.hidden = !n || tab !== 'info';
    if (panel.hidden) return;
    const d = desc(n);
    if (lastInspected?.node === n && lastInspected.desc === d && lastInspected.lang === lang) return;
    const keepOpen = lastInspected?.node === n && panel.querySelector('details')?.open;
    lastInspected = {node:n, desc:d, lang};
    const networks = d.scopes.map(apiNetworkName).join(' · ');
    const title = d.caption || localName(d.kind);
    const subtitle = [d.name ? roleName(d.kind,d.icon) : copy('Owner unconfirmed','Владелец не установлен'),networks].filter(Boolean).join(' · ');
    const evidence = d.records.map(row => '<li><span>' + escapeHTML(apiNetworkName(row.chain) + ' · ' + row.name) +
      '</span><a rel="noopener noreferrer" target="_blank" href="' + escapeHTML(safeExternalURL(row.source_url)) + '">' + escapeHTML(row.source) + ' ↗</a></li>').join('');
    panel.innerHTML = '<div class="entity-head">' + symbol(d.icon,d.risk) + '<div><h2 id="entity-heading" tabindex="-1">' + escapeHTML(title) +
      '</h2><p>' + escapeHTML(subtitle) + '</p></div></div><div class="entity-address">' + escapeHTML(n.id) + '</div>' +
      (d.risk === 'sanctioned' ? '<div class="entity-risk">▲ ' + escapeHTML(copy(...riskLabels[d.risk])) + '</div>' : '') +
      (evidence ? '<details class="entity-sources"' + (keepOpen ? ' open' : '') + '><summary>' + copy('Label sources','Источники метки') + '</summary><ul>' + evidence + '</ul></details>' : '');
    panel.dataset.kind = d.kind;
    panel.dataset.symbol = d.icon;
  }
  function renderDirectory() {
    const dialog = id('entity-directory'), list = id('entity-results'), select = id('entity-type');
    const current = select.value;
    const option = (value,name) => new Option(name,value);
    select.replaceChildren(option('',copy('All types','Все типы')),...Object.keys(kinds).map(k => option(k,localName(k))));
    select.value = current;
    id('entity-search').placeholder = copy('Address or name','Адрес или имя');
    id('entity-search').setAttribute('aria-label',id('entity-search').placeholder);
    select.setAttribute('aria-label',copy('Node type','Тип узла'));
    const query = id('entity-search').value.trim().toLowerCase();
    const matches = nodes.filter(n => {
      const d = desc(n);
      const typeMatches = !select.value || d.kind === select.value || d.icon === select.value;
      const searchFields = [n.id, d.name, localName(d.kind), localName(d.icon), ...d.records.map(r => r.name)];
      return typeMatches && (!query || searchFields.some(s => s.toLowerCase().includes(query)));
    }).sort((a,b) => Number(!!desc(b).name)-Number(!!desc(a).name) || a.depth-b.depth || a.id.localeCompare(b.id));
    id('entity-count').textContent = matches.length + ' / ' + nodes.length;
    list.replaceChildren();
    const more = id('entity-more');
    let shown = 0;
    function append() {
      const limit = Math.min(shown+40,matches.length);
      for (;shown<limit;shown++) {
        const n = matches[shown], d = desc(n);
        const btn = document.createElement('button'); btn.type = 'button'; btn.className = 'entity-row'; btn.dataset.kind = d.kind;
        btn.dataset.symbol = d.icon;
        btn.innerHTML = symbol(d.icon,d.risk) + '<span><strong>' + escapeHTML(d.caption || localName(d.kind)) +
          '</strong><span>' + escapeHTML(n.id) + '</span></span>';
        btn.onclick = () => {
          dialog.close();
          if (!nodes.includes(n)) return;
          selected = n; fitView([n]); renderNodeInfo(n);
          if (currentTab !== 'info') { showTab('info'); saveState(); }
          id('entity-inspector').querySelector('h2')?.focus({preventScroll:true});
        };
        const li = document.createElement('li'); li.append(btn); list.append(li);
      }
      more.hidden = shown >= matches.length;
      more.textContent = copy('Show more','Показать ещё');
    }
    more.onclick = append;
    if (!matches.length) {
      const li = document.createElement('li'); li.className = 'entity-empty'; li.textContent = copy('No matching nodes','Узлов с такими параметрами нет'); list.append(li);
    }
    append();
  }
  const dialog = id('entity-directory');
  id('entity-toggle').onclick = () => {
    id('entity-search').value = ''; id('entity-type').value = ''; renderDirectory(); dialog.showModal(); id('entity-search').focus();
  };
  id('entity-close').onclick = () => dialog.close();
  id('entity-search').oninput = renderDirectory;
  id('entity-type').onchange = renderDirectory;
  function hover(n) { if (n !== hovered) { hovered = n; canvas.style.cursor = n ? 'pointer' : ''; } }
  return {desc,color,network,factOnChain,restoreFindings,refresh,inspect,nodeRadius,drawNode,drawLabels,hover};
})();
